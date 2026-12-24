package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bullship-industries/bullship/internal/audit"
	"github.com/bullship-industries/bullship/internal/config"
	"github.com/bullship-industries/bullship/internal/store"
)

// KeyType is the kind of API key.
type KeyType string

const (
	KeyAdmin  KeyType = "admin"
	KeyServer KeyType = "server"
	KeyClient KeyType = "client"
)

// APIKey is the durable record of an API key. The full token is shown once at creation.
type APIKey struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Type             KeyType    `json:"type"`
	Env              string     `json:"env"`
	Projects         []string   `json:"projects"`
	Prefix           string     `json:"prefix"`
	CreatedAt        time.Time  `json:"created_at"`
	LastUsedAt       *time.Time `json:"last_used_at"`
	RevokedAt        *time.Time `json:"revoked_at"`
	Static           bool       `json:"static"` // from BULLSHIP_KEYS: no database row, cannot be revoked here
	ServiceAccountID int64      `json:"service_account_id"`
}

type keyEntry struct {
	APIKey
	hash     string
	lastUsed atomic.Int64
	dirty    atomic.Bool
}

// Auth holds the in-memory API-key map and the optional BULLSHIP_ADMIN_TOKEN hash.
type Auth struct {
	db         *sql.DB
	authz      *Authz
	mu         sync.RWMutex
	byID       map[string]*keyEntry
	byHash     map[string]*keyEntry
	adminHash  [32]byte
	adminToken string
	ticker     *time.Ticker
	stop       chan struct{}
	done       chan struct{}
}

// New loads the API keys from db. adminToken is BULLSHIP_ADMIN_TOKEN and can be
// empty when the database holds an active admin key.
func New(db *sql.DB, adminToken string, authzs ...*Authz) (*Auth, error) {
	a := &Auth{
		db:         db,
		byID:       map[string]*keyEntry{},
		byHash:     map[string]*keyEntry{},
		adminToken: adminToken,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	if len(authzs) > 0 {
		a.authz = authzs[0]
	}
	if adminToken != "" {
		a.adminHash = sha256.Sum256([]byte(adminToken))
	}
	rows, err := db.Query(`SELECT id, name, type, env, projects, prefix, hash, created_at, last_used_at, revoked_at, service_account_id FROM api_keys`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k APIKey
		var projects, hash string
		var created int64
		var lastUsed, revoked sql.NullInt64
		if err := rows.Scan(&k.ID, &k.Name, &k.Type, &k.Env, &projects, &k.Prefix, &hash, &created, &lastUsed, &revoked, &k.ServiceAccountID); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(projects), &k.Projects); err != nil {
			return nil, err
		}
		k.CreatedAt = time.Unix(created, 0)
		if lastUsed.Valid {
			t := time.Unix(lastUsed.Int64, 0)
			k.LastUsedAt = &t
		}
		if revoked.Valid {
			t := time.Unix(revoked.Int64, 0)
			k.RevokedAt = &t
		}
		e := &keyEntry{APIKey: k, hash: hash}
		if lastUsed.Valid {
			e.lastUsed.Store(lastUsed.Int64)
		}
		a.byID[k.ID] = e
		if k.RevokedAt == nil {
			a.byHash[hash] = e
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// No generated token: it would have to be printed, and pod logs are not a secret store.
	if adminToken == "" && !a.hasActiveAdmin() {
		return nil, errors.New("no admin credential: set BULLSHIP_ADMIN_TOKEN_FILE or BULLSHIP_ADMIN_TOKEN (generate one with: openssl rand -hex 32)")
	}

	a.ticker = time.NewTicker(60 * time.Second)
	go a.flushLoop()
	return a, nil
}

// LoadStatic adds the keys that spec (BULLSHIP_KEYS) lists, one key per line:
//
//	<name> <server|client> <environment> <token file> [<project>,<project>...]
//
// Blank lines and lines that start with # are skipped. Each token comes from a file,
// so it can be mounted from a Secret and never shows in the pod spec. The application
// can read its token from the same Secret, so an install needs no step in the UI.
// Static keys have no database row. They cannot be revoked through the API, and the
// server reads them only at start.
// ponytail: server and client keys only; the admin token covers admin access.
func (a *Auth) LoadStatic(spec string) error {
	now := time.Now()
	for i, line := range strings.Split(spec, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		bad := func(format string, v ...any) error {
			return fmt.Errorf("BULLSHIP_KEYS line %d: %s", i+1, fmt.Sprintf(format, v...))
		}
		if len(f) != 4 && len(f) != 5 {
			return bad("want <name> <server|client> <environment> <token file> [<project>,<project>...]")
		}
		name, typ, env, file := f[0], KeyType(f[1]), f[2], f[3]
		if !store.ValidKey(name) {
			return bad("name %q: use a-z, 0-9, '.', '_' and '-'", name)
		}
		if typ != KeyServer && typ != KeyClient {
			return bad("type %q: must be server or client", typ)
		}
		if !store.ValidKey(env) {
			return bad("environment %q", env)
		}
		projects := []string{"*"}
		if len(f) == 5 {
			projects = strings.Split(f[4], ",")
			for _, p := range projects {
				if p != "*" && !store.ValidKey(p) {
					return bad("project %q", p)
				}
			}
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return bad("%v", err)
		}
		token := strings.TrimSpace(string(raw))
		if len(token) < config.MinToken {
			return bad("the token in %s is shorter than %d characters; generate one with: openssl rand -hex 32", file, config.MinToken)
		}
		sum := sha256.Sum256([]byte(token))
		if a.adminToken != "" && sum == a.adminHash {
			return bad("the token in %s is the admin token", file)
		}
		hash := hex.EncodeToString(sum[:])

		// A missing environment is a warning, not an error: the server must start, so
		// that someone can create the environment in the UI.
		var n int
		if err := a.db.QueryRow(`SELECT count(*) FROM environments WHERE key=?`, env).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			slog.Warn("static key for an environment that does not exist; its requests fail until someone creates it", "key", name, "env", env)
		}

		id := "static:" + name
		e := &keyEntry{APIKey: APIKey{ID: id, Name: name, Type: typ, Env: env, Projects: projects, Prefix: token[:4], CreatedAt: now, Static: true}, hash: hash}
		a.mu.Lock()
		_, dupName := a.byID[id]
		_, dupToken := a.byHash[hash]
		if !dupName && !dupToken {
			a.byID[id], a.byHash[hash] = e, e
		}
		a.mu.Unlock()
		if dupName {
			return bad("the name %s is used twice", name)
		}
		if dupToken {
			return bad("the token in %s is already used by another key", file)
		}
	}
	return nil
}

func (a *Auth) hasActiveAdmin() bool {
	for _, e := range a.byHash {
		if e.Type == KeyAdmin {
			return true
		}
	}
	return false
}

func (a *Auth) flushLoop() {
	defer close(a.done)
	for {
		select {
		case <-a.ticker.C:
			a.flushLogged()
		case <-a.stop:
			a.flushLogged()
			return
		}
	}
}

func (a *Auth) flushLogged() {
	if err := a.FlushUsed(context.Background()); err != nil {
		slog.Warn("last_used_at flush failed; it is retried on the next tick", "err", err)
	}
}

// FlushUsed writes dirty last_used_at values to SQLite.
func (a *Auth) FlushUsed(ctx context.Context) (err error) {
	a.mu.RLock()
	pending := make([]*keyEntry, 0, len(a.byID))
	for _, e := range a.byID {
		if e.dirty.Swap(false) {
			pending = append(pending, e)
		}
	}
	a.mu.RUnlock()
	if len(pending) == 0 {
		return nil
	}
	defer func() {
		if err != nil {
			for _, e := range pending {
				e.dirty.Store(true)
			}
		}
	}()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE api_keys SET last_used_at=? WHERE id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	used := make([]int64, len(pending))
	for i, e := range pending {
		used[i] = e.lastUsed.Load()
		if e.Static {
			continue // no database row; the time is kept in memory only
		}
		if _, err := stmt.ExecContext(ctx, used[i], e.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.mu.Lock() // Keys() copies LastUsedAt under this lock
	for i, e := range pending {
		t := time.Unix(used[i], 0)
		e.LastUsedAt = &t
	}
	a.mu.Unlock()
	return nil
}

// Close stops the flush loop and flushes pending usage times.
func (a *Auth) Close() error {
	if a.ticker != nil {
		a.ticker.Stop()
		close(a.stop)
		<-a.done
	}
	return nil
}

// CreateKey creates a new API key and returns its record plus the full token.
func (a *Auth) CreateKey(ctx context.Context, name string, t KeyType, env string, projects []string, serviceAccountIDs ...int64) (APIKey, string, error) {
	var zero APIKey
	serviceAccountID := int64(0)
	if len(serviceAccountIDs) > 0 {
		serviceAccountID = serviceAccountIDs[0]
	}
	if serviceAccountID != 0 {
		if a.authz == nil {
			return zero, "", fmt.Errorf("%w: identity unavailable", store.ErrInvalid)
		}
		if err := a.authz.mayCreateServiceAccountKey(ctx, serviceAccountID); err != nil {
			return zero, "", err
		}
		t = KeyAdmin
		env = ""
		projects = []string{"*"}
	}
	if len(name) == 0 || len(name) > 100 {
		return zero, "", fmt.Errorf("%w: name must be 1-100 characters", store.ErrInvalid)
	}
	switch t {
	case KeyAdmin, KeyServer, KeyClient:
	default:
		return zero, "", fmt.Errorf("%w: type must be admin, server or client", store.ErrInvalid)
	}
	if t == KeyAdmin {
		if env != "" {
			return zero, "", fmt.Errorf("%w: admin key cannot be environment-bound", store.ErrInvalid)
		}
		projects = []string{"*"}
	} else {
		if env == "" {
			return zero, "", fmt.Errorf("%w: server/client key requires env", store.ErrInvalid)
		}
		if !store.ValidKey(env) {
			return zero, "", fmt.Errorf("%w: env key %q", store.ErrInvalid, env)
		}
		var n int
		if err := a.db.QueryRowContext(ctx, `SELECT count(*) FROM environments WHERE key=?`, env).Scan(&n); err != nil {
			return zero, "", err
		}
		if n == 0 {
			return zero, "", fmt.Errorf("%w: environment %s", store.ErrInvalid, env)
		}
	}
	if len(projects) == 0 {
		projects = []string{"*"}
	}
	for _, p := range projects {
		if p == "*" {
			continue
		}
		if !store.ValidKey(p) {
			return zero, "", fmt.Errorf("%w: project key %q", store.ErrInvalid, p)
		}
	}
	if serviceAccountID == 0 && a.authz != nil {
		if err := a.authz.mayCreateKey(ctx, t, projects); err != nil {
			return zero, "", err
		}
	}

	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return zero, "", err
	}
	id := hex.EncodeToString(idBytes)

	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return zero, "", err
	}
	token := "bs_" + string(t) + "_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(random))
	prefix := token[:len("bs_")+len(string(t))+1+4]

	hash := sha256.Sum256([]byte(token))
	hashStr := hex.EncodeToString(hash[:])
	now := time.Now()
	k := APIKey{
		ID:               id,
		Name:             name,
		Type:             t,
		Env:              env,
		Projects:         projects,
		Prefix:           prefix,
		CreatedAt:        now,
		ServiceAccountID: serviceAccountID,
	}
	projectsJSON, err := json.Marshal(projects)
	if err != nil {
		return zero, "", err
	}

	data, err := json.Marshal(k)
	if err != nil {
		return zero, "", err
	}
	err = audit.WithTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO api_keys(id,name,type,env,projects,prefix,hash,created_at,service_account_id) VALUES(?,?,?,?,?,?,?,?,?)`,
			id, name, string(t), env, string(projectsJSON), prefix, hashStr, now.Unix(), serviceAccountID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "apikey.created", Env: env, Target: name, Data: data})
	})
	if err != nil {
		return zero, "", err
	}

	e := &keyEntry{APIKey: k, hash: hashStr}
	a.mu.Lock()
	a.byID[id] = e
	a.byHash[hashStr] = e
	a.mu.Unlock()
	return k, token, nil
}

// RevokeKey marks a key as revoked. Idempotent when already revoked; store.ErrNotFound for unknown id.
func (a *Auth) RevokeKey(ctx context.Context, id string) error {
	a.mu.RLock()
	e, ok := a.byID[id]
	a.mu.RUnlock()
	if ok && e.Static { // Static never changes after the key is added
		return fmt.Errorf("%w: %s is a static key; remove it from BULLSHIP_KEYS (staticKeys in the chart) and restart", store.ErrInvalid, e.Name)
	}
	now := time.Now()
	var changed bool
	if err := audit.WithTx(ctx, a.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE api_keys SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, now.Unix(), id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		changed = n != 0
		if !changed {
			return nil
		}
		if !ok {
			return fmt.Errorf("%w: key %s", store.ErrNotFound, id)
		}
		before, err := json.Marshal(e.APIKey)
		if err != nil {
			return err
		}
		revoked := e.APIKey
		revoked.RevokedAt = &now
		data, err := json.Marshal(revoked)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "apikey.revoked", Env: e.Env, Target: e.Name, Before: before, Data: data})
	}); err != nil {
		return err
	}
	a.mu.Lock()
	e, ok = a.byID[id]
	if ok && e.RevokedAt == nil {
		t := now
		e.RevokedAt = &t
		delete(a.byHash, e.hash)
	}
	a.mu.Unlock()
	if !changed && !ok {
		return fmt.Errorf("%w: key %s", store.ErrNotFound, id)
	}
	return nil
}

// RevokeEnv revokes every database key that is bound to env. Static keys stay:
// they have no row to revoke, and the start log warns about a static key whose
// environment does not exist.
func (a *Auth) RevokeServiceAccountKeys(ctx context.Context, id int64) error {
	now := time.Now().Unix()
	if _, err := a.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at=? WHERE service_account_id=? AND revoked_at IS NULL`, now, id); err != nil {
		return err
	}
	a.mu.Lock()
	for _, e := range a.byHash {
		if e.ServiceAccountID == id && e.RevokedAt == nil {
			t := time.Unix(now, 0)
			e.RevokedAt = &t
		}
	}
	for hash, e := range a.byHash {
		if e.ServiceAccountID == id {
			delete(a.byHash, hash)
		}
	}
	a.mu.Unlock()
	return nil
}

func (a *Auth) RevokeEnv(ctx context.Context, env string) error {
	now := time.Now().Unix()
	if _, err := a.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at=? WHERE env=? AND revoked_at IS NULL`, now, env); err != nil {
		return err
	}
	t := time.Unix(now, 0)
	a.mu.Lock()
	for _, e := range a.byID {
		if e.Env == env && !e.Static && e.RevokedAt == nil {
			e.RevokedAt = &t
			delete(a.byHash, e.hash)
		}
	}
	a.mu.Unlock()
	return nil
}

// Keys returns every API key, revoked included, newest first.
func (a *Auth) Keys() []APIKey {
	a.mu.RLock()
	out := make([]APIKey, 0, len(a.byID))
	for _, e := range a.byID {
		out = append(out, e.APIKey)
	}
	a.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
