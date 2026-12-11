package kube

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

var defs = JobDefaults{Namespace: "steps", ServiceAccount: "deployer"}

func TestSpecHelm(t *testing.T) {
	j, err := Spec("helm", map[string]any{"release": "api", "chart": "oci://x", "version": "1.2.3", "namespace": "prod"}, "0123456789", "deploy", defs)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"upgrade", "--install", "--wait", "api", "oci://x", "--version", "1.2.3", "-n", "prod"} {
		if !slices.Contains(j.Args, a) {
			t.Errorf("missing %q in %v", a, j.Args)
		}
	}
	if j.Command[0] != "helm" || j.Image != "alpine/helm:3.19.0" || j.Namespace != "prod" || j.ServiceAccount != "deployer" {
		t.Fatalf("%+v", j)
	}
	if j.Labels["bullship.dev/run"] != "0123456789" || j.Labels["app.kubernetes.io/managed-by"] != "bullship" {
		t.Fatalf("labels %v", j.Labels)
	}
}

func TestSpecHelmValues(t *testing.T) {
	j, err := Spec("helm", map[string]any{"release": "api", "chart": "c", "values": "a: 1\n"}, "r", "n", defs)
	if err != nil {
		t.Fatal(err)
	}
	if j.Command[0] != "sh" || j.Env["VALUES"] != "a: 1\n" || j.Namespace != "steps" {
		t.Fatalf("%+v", j)
	}
	if !strings.Contains(strings.Join(j.Args, " "), "/tmp/values.yaml") || !strings.Contains(strings.Join(j.Args, " "), "helm upgrade") {
		t.Fatalf("%v", j.Args)
	}
}

func TestSpecKubectl(t *testing.T) {
	j, err := Spec("kubectl", map[string]any{"manifest": "kind: X"}, "r", "n", defs)
	if err != nil {
		t.Fatal(err)
	}
	if j.Image != "alpine/kubectl:1.34.2" || j.Env["MANIFEST"] != "kind: X" || j.Env["NS"] != "steps" {
		t.Fatalf("%+v", j)
	}
	if !strings.Contains(strings.Join(j.Args, " "), `kubectl apply -n "$NS" -f -`) {
		t.Fatalf("%v", j.Args)
	}
}

func TestSpecRolloutStatus(t *testing.T) {
	j, err := Spec("rollout_status", map[string]any{"kind": "deployment", "name": "api", "namespace": "prod", "timeout": float64(120)}, "r", "n", defs)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"rollout", "status", "deployment/api", "-n", "prod", "--timeout=120s"}
	if !slices.Equal(j.Args, want) || j.Command[0] != "kubectl" {
		t.Fatalf("%v %v", j.Command, j.Args)
	}
	if j.Timeout <= 120*time.Second {
		t.Fatalf("job timeout %v", j.Timeout)
	}
}

func TestSpecBuild(t *testing.T) {
	j, err := Spec("build", map[string]any{"context": "git://x/y.git", "image": "reg/app:1", "secret": "regcreds"}, "r", "n", defs)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(j.Args, " ")
	for _, s := range []string{"context=git://x/y.git", "filename=Dockerfile", "type=image,name=reg/app:1,push=true", "dockerfile.v0"} {
		if !strings.Contains(all, s) {
			t.Errorf("missing %q in %q", s, all)
		}
	}
	if j.Command[0] != "buildctl-daemonless.sh" || j.Image != "moby/buildkit:v0.25.0-rootless" || j.DockerConfigSecret != "regcreds" || j.SecretEnv != "" || j.Env["DOCKER_CONFIG"] != "/tmp/.docker" || j.Env["BUILDKITD_FLAGS"] != "--oci-worker-no-process-sandbox" {
		t.Fatalf("%+v", j)
	}
}

func TestSpecScript(t *testing.T) {
	j, err := Spec("script", map[string]any{"script": "echo hi"}, "r", "n", defs)
	if err != nil {
		t.Fatal(err)
	}
	if j.Image != "alpine:3.22" || !slices.Equal(j.Command, []string{"sh", "-c"}) || !slices.Equal(j.Args, []string{"echo hi"}) {
		t.Fatalf("%+v", j)
	}
	j, _ = Spec("script", map[string]any{"script": "x", "image": "busybox"}, "r", "n", defs)
	if j.Image != "busybox" {
		t.Fatal(j.Image)
	}
}

func TestSpecContainer(t *testing.T) {
	j, err := Spec("container", map[string]any{
		"image": "img", "command": []any{"a", "b"}, "args": "single arg", "env": map[string]any{"K": "v"},
		"namespace": "ns", "secret_env": "sec", "timeout": "5m",
	}, "r", "n", defs)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(j.Command, []string{"a", "b"}) || !slices.Equal(j.Args, []string{"single arg"}) ||
		j.Env["K"] != "v" || j.Namespace != "ns" || j.SecretEnv != "sec" || j.Timeout != 5*time.Minute {
		t.Fatalf("%+v", j)
	}
}

func TestSpecErrors(t *testing.T) {
	cases := []struct {
		typ string
		p   map[string]any
	}{
		{"container", map[string]any{}},
		{"helm", map[string]any{"release": "a"}},
		{"kubectl", map[string]any{}},
		{"rollout_status", map[string]any{"kind": "deployment"}},
		{"build", map[string]any{"context": "c"}},
		{"script", map[string]any{}},
		{"nope", map[string]any{}},
		{"container", map[string]any{"image": "i", "command": []any{1.0}}},
		{"container", map[string]any{"image": "i", "timeout": "soon"}},
		{"container", map[string]any{"image": "i", "timeout": 0.5}},
		{"container", map[string]any{"image": "i", "timeout": "0"}},
		{"helm", map[string]any{"release": "--post-renderer=x", "chart": "c"}},
		{"helm", map[string]any{"release": "r", "chart": "-c"}},
		{"rollout_status", map[string]any{"kind": "-x", "name": "a"}},
		{"rollout_status", map[string]any{"kind": "deployment", "name": "--all"}},
		{"build", map[string]any{"context": "c", "image": "r/i:1,registry.insecure=true"}},
	}
	for _, c := range cases {
		if _, err := Spec(c.typ, c.p, "r", "n", defs); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s %v: err %v", c.typ, c.p, err)
		}
	}
}

func TestSpecEmptyNamespace(t *testing.T) {
	if _, err := Spec("script", map[string]any{"script": "x"}, "r", "n", JobDefaults{}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("err %v", err)
	}
}

// A namespace reaches API paths and helm/kubectl arguments: only a DNS label may pass.
func TestSpecRejectsBadNamespace(t *testing.T) {
	for _, ns := range []string{"..", "a/b", "-n", "--kubeconfig=x", "A", "a b", "a?x", strings.Repeat("a", 64)} {
		_, err := Spec("kubectl", map[string]any{"manifest": "kind: X", "namespace": ns}, "r", "n", defs)
		if !errors.Is(err, store.ErrInvalid) {
			t.Errorf("namespace %q: err = %v", ns, err)
		}
	}
	if _, err := Spec("kubectl", map[string]any{"manifest": "kind: X", "namespace": "prod-1"}, "r", "n", defs); err != nil {
		t.Fatal(err)
	}
}
