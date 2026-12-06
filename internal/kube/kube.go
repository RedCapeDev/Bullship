package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

const (
	saDir           = "/var/run/secrets/kubernetes.io/serviceaccount"
	defaultDeadline = 1800 * time.Second
	managedBy       = "app.kubernetes.io/managed-by"
	runLabel        = "bullship.dev/run"
)

type JobSpec struct {
	Name, Namespace, Image string
	Command, Args          []string
	Env                    map[string]string
	SecretEnv              string
	DockerConfigSecret     string
	Timeout                time.Duration
	ServiceAccount         string
	Labels                 map[string]string
}

type JobStatus struct {
	Done, Failed bool
	Message      string
}

type Jobs interface {
	Create(ctx context.Context, j JobSpec) error
	Status(ctx context.Context, ns, name string) (JobStatus, error)
	Logs(ctx context.Context, ns, name string) (string, error)
	Delete(ctx context.Context, ns, name string) error
}

type Kube struct {
	api       string
	tokenFile string
	client    *http.Client
}

func NewKube(apiURL, tokenFile, caFile string) (*Kube, error) {
	if apiURL == "" || tokenFile == "" {
		return nil, fmt.Errorf("kube: api url and token file are required")
	}
	u, err := url.Parse(apiURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("kube: invalid api url %q", apiURL)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return nil, fmt.Errorf("kube: refusing plain http api url for non-loopback host")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("kube: read ca: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("kube: no certificates in %s", caFile)
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		client.Transport = tr
	}
	return &Kube{api: strings.TrimRight(apiURL, "/"), tokenFile: tokenFile, client: client}, nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func InCluster() (*Kube, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, fmt.Errorf("kube: not running in a cluster")
	}
	return NewKube("https://"+net.JoinHostPort(host, port), saDir+"/token", saDir+"/ca.crt")
}

var nonDNS = regexp.MustCompile(`[^a-z0-9-]`)

func JobName(runID, nodeID string) string {
	short := runID
	if len(short) > 8 {
		short = short[:8]
	}
	node := nonDNS.ReplaceAllString(strings.ToLower(nodeID), "-")
	n := "bs-" + nonDNS.ReplaceAllString(strings.ToLower(short), "-") + "-" + node
	if node == nodeID && len(n) <= 63 && !strings.HasSuffix(n, "-") {
		return n
	}
	h := fnv.New32a()
	h.Write([]byte(nodeID))
	suffix := fmt.Sprintf("-%08x", h.Sum32())
	if len(n) > 63-len(suffix) {
		n = n[:63-len(suffix)]
	}
	return strings.TrimRight(n, "-") + suffix
}

func ParseOutputs(log string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(log, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "::output ")
		if !ok {
			continue
		}
		if k, v, ok := strings.Cut(rest, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

func (k *Kube) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.api+path, rd)
	if err != nil {
		return 0, nil, err
	}
	tok, err := os.ReadFile(k.tokenFile)
	if err != nil {
		return 0, nil, fmt.Errorf("kube: read token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return resp.StatusCode, b, err
}

func apiError(op string, code int, b []byte) error {
	return fmt.Errorf("kube: %s: status %d: %s", op, code, strings.TrimSpace(string(b[:min(len(b), 300)])))
}

func jobsPath(ns string) string {
	return "/apis/batch/v1/namespaces/" + url.PathEscape(ns) + "/jobs"
}

func (k *Kube) Create(ctx context.Context, j JobSpec) error {
	code, b, err := k.do(ctx, http.MethodPost, jobsPath(j.Namespace), manifest(j))
	if err != nil {
		return err
	}
	if code == http.StatusConflict || code/100 == 2 {
		return nil
	}
	return apiError("create job", code, b)
}

func (k *Kube) Status(ctx context.Context, ns, name string) (JobStatus, error) {
	code, b, err := k.do(ctx, http.MethodGet, jobsPath(ns)+"/"+url.PathEscape(name), nil)
	if err != nil {
		return JobStatus{}, err
	}
	if code == http.StatusNotFound {
		return JobStatus{}, fmt.Errorf("%w: job %s/%s", store.ErrNotFound, ns, name)
	}
	if code != http.StatusOK {
		return JobStatus{}, apiError("get job", code, b)
	}
	var job struct {
		Status struct {
			Conditions []struct{ Type, Status, Message string }
		}
	}
	if err := json.Unmarshal(b, &job); err != nil {
		return JobStatus{}, err
	}
	for _, c := range job.Status.Conditions {
		if c.Status != "True" {
			continue
		}
		switch c.Type {
		case "Complete":
			return JobStatus{Done: true}, nil
		case "Failed":
			return JobStatus{Done: true, Failed: true, Message: c.Message}, nil
		}
	}
	return JobStatus{}, nil
}

func (k *Kube) Logs(ctx context.Context, ns, name string) (string, error) {
	podsPath := "/api/v1/namespaces/" + url.PathEscape(ns) + "/pods"
	code, b, err := k.do(ctx, http.MethodGet, podsPath+"?labelSelector="+url.QueryEscape("job-name="+name), nil)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", apiError("list pods", code, b)
	}
	var pods struct {
		Items []struct{ Metadata struct{ Name string } }
	}
	if err := json.Unmarshal(b, &pods); err != nil {
		return "", err
	}
	if len(pods.Items) == 0 {
		return "", nil
	}
	code, b, err = k.do(ctx, http.MethodGet, podsPath+"/"+url.PathEscape(pods.Items[0].Metadata.Name)+"/log", nil)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", apiError("pod log", code, b)
	}
	return string(b), nil
}

func (k *Kube) Pods(ctx context.Context, ns string) ([]byte, error) {
	code, b, err := k.do(ctx, http.MethodGet, "/api/v1/namespaces/"+url.PathEscape(ns)+"/pods", nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, apiError("list pods", code, b)
	}
	return b, nil
}

func (k *Kube) Delete(ctx context.Context, ns, name string) error {
	code, b, err := k.do(ctx, http.MethodDelete, jobsPath(ns)+"/"+url.PathEscape(name), map[string]string{"propagationPolicy": "Background"})
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || code/100 == 2 {
		return nil
	}
	return apiError("delete job", code, b)
}

func manifest(j JobSpec) map[string]any {
	deadline := j.Timeout
	if deadline <= 0 {
		deadline = defaultDeadline
	}
	container := map[string]any{
		"name":  "step",
		"image": j.Image,
		"env":   envList(j.Env),
		"securityContext": map[string]any{
			"allowPrivilegeEscalation": false,
			"capabilities":             map[string]any{"drop": []string{"ALL"}},
		},
	}
	if len(j.Command) > 0 {
		container["command"] = j.Command
	}
	if len(j.Args) > 0 {
		container["args"] = j.Args
	}
	if j.SecretEnv != "" {
		container["envFrom"] = []any{map[string]any{"secretRef": map[string]any{"name": j.SecretEnv}}}
	}
	if j.DockerConfigSecret != "" {
		container["volumeMounts"] = []any{map[string]any{"name": "docker-config", "mountPath": "/tmp/.docker", "readOnly": true}}
	}
	pod := map[string]any{
		"restartPolicy": "Never",
		"securityContext": map[string]any{
			"runAsNonRoot":   true,
			"runAsUser":      65532,
			"runAsGroup":     65532,
			"fsGroup":        65532,
			"seccompProfile": map[string]any{"type": "RuntimeDefault"},
		},
		"containers": []any{container},
	}
	if j.DockerConfigSecret != "" {
		pod["volumes"] = []any{map[string]any{"name": "docker-config", "secret": map[string]any{
			"secretName": j.DockerConfigSecret,
			"items":      []any{map[string]any{"key": ".dockerconfigjson", "path": "config.json"}},
		}}}
	}
	if j.ServiceAccount != "" {
		pod["serviceAccountName"] = j.ServiceAccount
	}
	return map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata":   map[string]any{"name": j.Name, "namespace": j.Namespace, "labels": j.Labels},
		"spec": map[string]any{
			"backoffLimit":            0,
			"ttlSecondsAfterFinished": 3600,
			"activeDeadlineSeconds":   int64(deadline / time.Second),
			"template": map[string]any{
				"metadata": map[string]any{"labels": j.Labels},
				"spec":     pod,
			},
		},
	}
}

func envList(env map[string]string) []any {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]any, 0, len(keys)+1)
	out = append(out, map[string]string{"name": "HOME", "value": "/tmp"})
	for _, k := range keys {
		out = append(out, map[string]string{"name": k, "value": env[k]})
	}
	return out
}
