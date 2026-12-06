package kube

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestJobNameIsDNS1123(t *testing.T) {
	re := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	for _, node := range []string{"Deploy_API", strings.Repeat("a-", 50)} {
		n := JobName("0123456789abcdef", node)
		if !re.MatchString(n) || len(n) > 63 {
			t.Fatalf("bad name %q", n)
		}
	}
	if got := JobName("0123456789abcdef", "deploy"); got != "bs-01234567-deploy" {
		t.Fatalf("got %q", got)
	}
	seen := map[string]string{}
	long := strings.Repeat("x", 60)
	for _, node := range []string{"a.b", "a_b", "a-b", "Deploy", "deploy", long + "1", long + "2"} {
		n := JobName("0123456789abcdef", node)
		if !re.MatchString(n) || len(n) > 63 {
			t.Fatalf("bad name %q", n)
		}
		if prev, dup := seen[n]; dup {
			t.Fatalf("%q and %q collide on %q", prev, node, n)
		}
		seen[n] = node
	}
}

func TestParseOutputs(t *testing.T) {
	got := ParseOutputs("hi\n::output digest=sha256:x\n::output a=b=c\nnoise ::output z=1\n")
	if len(got) != 2 || got["digest"] != "sha256:x" || got["a"] != "b=c" {
		t.Fatalf("got %v", got)
	}
}

func TestKubeCreateJob(t *testing.T) {
	var body map[string]any
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/apis/batch/v1/namespaces/prod/jobs" {
			t.Errorf("bad request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	k, err := NewKube(srv.URL, writeFile(t, "tok\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	j := JobSpec{Name: "bs-x", Namespace: "prod", Image: "alpine", SecretEnv: "creds", Labels: map[string]string{"app.kubernetes.io/managed-by": "bullship", "bullship.dev/run": "r1"}, Timeout: time.Minute, ServiceAccount: "deployer", Env: map[string]string{"A": "b"}}
	if err := k.Create(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	spec := body["spec"].(map[string]any)
	if spec["backoffLimit"].(float64) != 0 || spec["ttlSecondsAfterFinished"].(float64) != 3600 || spec["activeDeadlineSeconds"].(float64) != 60 {
		t.Fatalf("spec %v", spec)
	}
	pod := spec["template"].(map[string]any)["spec"].(map[string]any)
	sc := pod["securityContext"].(map[string]any)
	if sc["runAsNonRoot"] != true || pod["restartPolicy"] != "Never" || pod["serviceAccountName"] != "deployer" {
		t.Fatalf("pod %v", pod)
	}
	c := pod["containers"].([]any)[0].(map[string]any)
	csc := c["securityContext"].(map[string]any)
	if csc["allowPrivilegeEscalation"] != false || csc["capabilities"].(map[string]any)["drop"].([]any)[0] != "ALL" {
		t.Fatalf("container %v", c)
	}
	if sc["runAsUser"].(float64) != 65532 || sc["runAsGroup"].(float64) != 65532 || sc["fsGroup"].(float64) != 65532 ||
		sc["seccompProfile"].(map[string]any)["type"] != "RuntimeDefault" {
		t.Fatalf("pod security %v", sc)
	}
	if c["env"].([]any)[0].(map[string]any)["name"] != "HOME" {
		t.Fatalf("env %v", c["env"])
	}
	labels := body["metadata"].(map[string]any)["labels"].(map[string]any)
	if labels["app.kubernetes.io/managed-by"] != "bullship" || labels["bullship.dev/run"] != "r1" {
		t.Fatalf("labels %v", labels)
	}
	if len(c["envFrom"].([]any)) != 1 {
		t.Fatalf("envFrom %v", c["envFrom"])
	}
	status = http.StatusConflict
	if err := k.Create(context.Background(), j); err != nil {
		t.Fatalf("409 must be nil: %v", err)
	}
	status = http.StatusForbidden
	if err := k.Create(context.Background(), j); err == nil {
		t.Fatal("403 must error")
	}
}

func TestKubeCreateJobDefaultDeadline(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		w.WriteHeader(201)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	if err := k.Create(context.Background(), JobSpec{Name: "n", Namespace: "d", Image: "i"}); err != nil {
		t.Fatal(err)
	}
	if body["spec"].(map[string]any)["activeDeadlineSeconds"].(float64) != 1800 {
		t.Fatalf("%v", body["spec"])
	}
}

func TestKubeStatus(t *testing.T) {
	cond := `[]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/batch/v1/namespaces/prod/jobs/bs-x" {
			t.Errorf("path %s", r.URL.Path)
		}
		io.WriteString(w, `{"status":{"conditions":`+cond+`}}`)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	ctx := context.Background()
	if s, err := k.Status(ctx, "prod", "bs-x"); err != nil || s.Done {
		t.Fatalf("running: %v %v", s, err)
	}
	cond = `[{"type":"Complete","status":"True"}]`
	if s, _ := k.Status(ctx, "prod", "bs-x"); !s.Done || s.Failed {
		t.Fatalf("complete: %v", s)
	}
	cond = `[{"type":"Failed","status":"True","message":"deadline"}]`
	if s, _ := k.Status(ctx, "prod", "bs-x"); !s.Done || !s.Failed || s.Message != "deadline" {
		t.Fatalf("failed: %v", s)
	}
}

func TestKubeLogs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/prod/pods":
			if r.URL.Query().Get("labelSelector") != "job-name=bs-x" {
				t.Errorf("selector %q", r.URL.Query().Get("labelSelector"))
			}
			io.WriteString(w, `{"items":[{"metadata":{"name":"bs-x-abc"}}]}`)
		case "/api/v1/namespaces/prod/pods/bs-x-abc/log":
			io.WriteString(w, "line1\n")
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	got, err := k.Logs(context.Background(), "prod", "bs-x")
	if err != nil || got != "line1\n" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestKubeLogsNoPod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"items":[]}`)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	if got, err := k.Logs(context.Background(), "prod", "bs-x"); err != nil || got != "" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestKubeDelete(t *testing.T) {
	var body map[string]any
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/apis/batch/v1/namespaces/prod/jobs/bs-x" {
			t.Errorf("bad %s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	if err := k.Delete(context.Background(), "prod", "bs-x"); err != nil {
		t.Fatal(err)
	}
	if body["propagationPolicy"] != "Background" {
		t.Fatalf("%v", body)
	}
	status = 404
	if err := k.Delete(context.Background(), "prod", "bs-x"); err != nil {
		t.Fatalf("404 must be nil: %v", err)
	}
}

func TestKubeTokenReread(t *testing.T) {
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	tok := writeFile(t, "one")
	k, _ := NewKube(srv.URL, tok, "")
	k.Status(context.Background(), "n", "j")
	os.WriteFile(tok, []byte("two"), 0o600)
	k.Status(context.Background(), "n", "j")
	if seen != "Bearer two" {
		t.Fatalf("seen %q", seen)
	}
}

func TestKubeTLSWithCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	pemBytes := string(pemOf(srv))
	ca := writeFile(t, pemBytes)
	k, err := NewKube(srv.URL, writeFile(t, "t"), ca)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Status(context.Background(), "n", "j"); err != nil {
		t.Fatal(err)
	}
	plain, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	if _, err := plain.Status(context.Background(), "n", "j"); err == nil {
		t.Fatal("untrusted cert must fail")
	}
}

func TestNewKubeValidation(t *testing.T) {
	if _, err := NewKube("", "x", ""); err == nil {
		t.Fatal("empty api")
	}
	if _, err := NewKube("http://example.com", "x", ""); err == nil {
		t.Fatal("plain http to non-loopback")
	}
	for _, u := range []string{"http://127.0.0.1:1", "http://localhost:1", "http://[::1]:1"} {
		if _, err := NewKube(u, "x", ""); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
	}
	if _, err := NewKube("https://x", "", ""); err == nil {
		t.Fatal("empty token file")
	}
	if _, err := NewKube("https://x", "x", "/nonexistent"); err == nil {
		t.Fatal("missing ca")
	}
}

func TestInClusterWithoutEnv(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	if _, err := InCluster(); err == nil {
		t.Fatal("expected error")
	}
}

func pemOf(s *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
}

func TestCreateBuildSecretVolume(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		w.WriteHeader(201)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	if err := k.Create(context.Background(), JobSpec{Name: "n", Namespace: "d", Image: "i", DockerConfigSecret: "reg"}); err != nil {
		t.Fatal(err)
	}
	pod := body["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	v := pod["volumes"].([]any)[0].(map[string]any)["secret"].(map[string]any)
	item := v["items"].([]any)[0].(map[string]any)
	if v["secretName"] != "reg" || item["key"] != ".dockerconfigjson" || item["path"] != "config.json" {
		t.Fatalf("volume %v", v)
	}
	m := pod["containers"].([]any)[0].(map[string]any)["volumeMounts"].([]any)[0].(map[string]any)
	if m["mountPath"] != "/tmp/.docker" {
		t.Fatalf("mount %v", m)
	}
}

func TestKubeStatusNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	if _, err := k.Status(context.Background(), "prod", "bs-x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestKubePods(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/namespaces/prod/pods" {
			t.Errorf("bad request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		io.WriteString(w, `{"items":[]}`)
	}))
	defer srv.Close()
	k, _ := NewKube(srv.URL, writeFile(t, "t"), "")
	b, err := k.Pods(context.Background(), "prod")
	if err != nil || string(b) != `{"items":[]}` {
		t.Fatalf("%q %v", b, err)
	}
	status = http.StatusForbidden
	if _, err := k.Pods(context.Background(), "prod"); err == nil {
		t.Fatal("403 must error")
	}
}
