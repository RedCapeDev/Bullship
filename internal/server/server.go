// Package server is the HTTP layer: the routes, the streams, the probes and the
// metrics. Serve runs it.
package server

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/kube"
	"github.com/redcapedev/bullship/internal/monitor"
	"github.com/redcapedev/bullship/internal/pipeline"
	"github.com/redcapedev/bullship/internal/scheduler"
	"github.com/redcapedev/bullship/internal/store"
	"github.com/redcapedev/bullship/web"
)

// App is one running server: the open database and the state loaded from it.
type App struct {
	cfg    config.Config
	db     *sql.DB
	lock   *os.File
	store  *store.Store
	auth   *auth.Auth
	authz  *auth.Authz
	pipes  *pipeline.Repo
	engine *pipeline.Engine
	sched  *scheduler.Scheduler
	now    func() time.Time
	kube   *kube.Kube
	prom   *monitor.Prom
	ops    ops
	csrf   http.CrossOriginProtection

	counters *Counters
	clients  *ClientTracker

	metrics metricState

	hooks    *webhookDispatcher
	sigMu    sync.Mutex
	sigHooks []func(context.Context, string, map[string]any)
}

// New takes the database lock, applies a staged restore, and loads the data.
// Close the App to release the database.
func New(cfg config.Config) (*App, error) {
	lock, err := database.Lock(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	// Under the lock and before the open: a staged restore replaces the file.
	if err := database.ApplyRestore(cfg.DBPath); err != nil {
		lock.Close()
		return nil, err
	}
	db, err := database.Open(cfg.DBPath)
	if err != nil {
		lock.Close()
		return nil, err
	}
	st, err := store.New(db)
	if err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	st.Broker.Max = cfg.MaxStreams
	authz, err := auth.NewAuthz(db)
	if err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	if len(authz.Users()) == 0 && cfg.AdminEmail != "" && cfg.AdminPassword != "" {
		if _, err := authz.CreateUser(context.Background(), cfg.AdminEmail, "Administrator", cfg.AdminPassword, "admin"); err != nil {
			db.Close()
			lock.Close()
			return nil, err
		}
	} else if len(authz.Users()) == 0 {
		slog.Info("first-admin setup URL", "path", "/api/auth/setup", "setup_token", authz.SetupToken())
	}
	au, err := auth.New(db, cfg.AdminToken, authz)
	if err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	if err := au.LoadStatic(cfg.StaticKeys); err != nil {
		au.Close()
		db.Close()
		lock.Close()
		return nil, err
	}
	now := time.Now
	pipes := pipeline.NewRepo(db, now)
	a := &App{cfg: cfg, db: db, lock: lock, store: st, auth: au, authz: authz, pipes: pipes, kube: kubeClient(cfg), now: now, counters: &Counters{}}
	a.clients = newClientTracker(func() time.Time { return a.now() })
	if cfg.PrometheusURL != "" {
		a.prom = monitor.NewProm(cfg.PrometheusURL)
	}
	var jobs kube.Jobs
	if a.kube != nil {
		jobs = a.kube
	}
	a.engine = pipeline.NewEngine(pipes, st, jobs, now)
	a.engine.SetJobDefaults(kube.JobDefaults{Namespace: cfg.StepNamespace, ServiceAccount: cfg.StepServiceAccount})
	a.ops.started = time.Now()
	a.sched = scheduler.New(db, func() time.Time { return a.now() })
	a.sched.Every("audit.purge", 24*time.Hour, a.purgeAudit)
	a.sched.Every("logs.purge", 24*time.Hour, pipes.PurgeLogs)
	a.sched.Every("insights.flush", insightsFlushEvery, func(ctx context.Context) error { return a.flushInsights(ctx, a.now()) })
	a.sched.Every("insights.rollup", insightsRollupEvery, func(ctx context.Context) error { return rollupCounts(ctx, a.db, a.now()) })
	st.InitCR(a.sched, func() time.Time { return a.now() })
	a.sched.Handle("release.advance", a.releaseAdvanceJob)
	a.OnSignal(a.releaseSafeguard)
	a.OnChangeRequest(a.releaseCRDone)
	a.OnChangeRequest(a.shipRequestDone)
	a.sched.Every("experiments.purge", experimentPurgeEvery, a.store.PurgeExperiments)
	a.ops.trackWork(append(a.sched.Names(), workActionSet, workWebhook)...)
	a.sched.OnRun(func(name string, err error) { a.ops.countWork(name, err == nil) })
	a.sched.Start(context.Background())
	a.startMetricChecks()
	a.hooks = a.startWebhooks()
	return a, nil
}

func (a *App) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return a.store.WithTx(ctx, fn)
}

// Handler is the HTTP API and the embedded UI.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	a.identityRoutes(mux)
	a.rbacRoutes(mux)
	a.flagRoutes(mux)
	a.envRoutes(mux)
	a.projectRoutes(mux)
	a.segmentRoutes(mux)
	a.apiKeyRoutes(mux)
	a.auditRoutes(mux)
	a.changeRequestRoutes(mux)
	a.pipelineRoutes(mux)
	a.monitorRoutes(mux)
	a.insightsRoutes(mux)
	a.registerSignalRoutes(mux)
	a.releaseTemplateRoutes(mux)
	a.experimentRoutes(mux)
	a.ofrepRoutes(mux)
	a.codeRefRoutes(mux)
	a.webhookRoutes(mux)
	sdk := a.require(auth.KeyServer, auth.KeyClient)
	server := a.require(auth.KeyServer)
	mux.Handle("GET /api/environments/{env}/stream", sdk(a.trackClient(a.streamHandler(streamHeartbeat))))
	mux.Handle("GET /api/environments/{env}/config/stream", server(a.trackClient(a.configStreamHandler(streamHeartbeat))))
	mux.Handle("/mcp", a.mcpHandler(mux))
	dist, _ := fs.Sub(web.Dist, "dist")
	mux.Handle("/", http.FileServerFS(dist))
	// Probes sit outside observe: kubelet calls would drown the request counters and the log.
	root := http.NewServeMux()
	a.probeRoutes(root)
	root.Handle("/", securityHeaders(a.observe(corsMiddleware(a.cfg.CORSOrigins, mux))))
	return root
}

func (a *App) apiKeyRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/api-keys", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermAPIKeyManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, a.auth.Keys(), nil)
	})))
	mux.Handle("POST /api/api-keys", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermAPIKeyManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var body struct {
			Name     string       `json:"name"`
			Type     auth.KeyType `json:"type"`
			Env      string       `json:"env"`
			Projects []string     `json:"projects"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		k, token, err := a.auth.CreateKey(r.Context(), body.Name, body.Type, body.Env, body.Projects)
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, struct {
			Key   auth.APIKey `json:"key"`
			Token string      `json:"token"`
		}{k, token}, nil)
	})))
	mux.Handle("DELETE /api/api-keys/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermAPIKeyManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		err := a.auth.RevokeKey(r.Context(), r.PathValue("id"))
		if err == nil {
			// A stream is authenticated only when it opens. End them all, so the
			// revoked key cannot keep one; the others reconnect.
			a.store.Broker.Kick()
		}
		reply(w, map[string]bool{"ok": true}, err)
	})))
}

func kubeClient(cfg config.Config) *kube.Kube {
	var k *kube.Kube
	var err error
	switch {
	case cfg.KubeAPI != "":
		k, err = kube.NewKube(cfg.KubeAPI, cfg.KubeTokenFile, "")
	case os.Getenv("KUBERNETES_SERVICE_HOST") != "":
		k, err = kube.InCluster()
	default:
		return nil
	}
	if err != nil {
		slog.Warn("kubernetes unavailable; container steps fail and the monitor shows no pods", "err", err)
		return nil
	}
	return k
}

// Close stops the background work and closes the database.
func (a *App) Close() error {
	a.stopMetricChecks()
	if a.hooks != nil {
		a.hooks.stop()
	}
	if a.engine != nil {
		a.engine.Stop()
	}
	if a.sched != nil {
		a.sched.Stop()
	}
	if a.counters != nil {
		if err := flushCounts(context.Background(), a.db, a.counters, a.now()); err != nil {
			slog.Error("close", "err", err)
		}
	}
	if a.auth != nil {
		a.auth.Close()
	}
	err := a.db.Close() // the last connection closing checkpoints the WAL
	a.lock.Close()
	return err
}
