package kube

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

type JobDefaults struct{ Namespace, ServiceAccount string }

const (
	imageHelm    = "alpine/helm:3.19.0"
	imageKubectl = "alpine/kubectl:1.34.2"
	imageBuild   = "moby/buildkit:v0.25.0-rootless"
	imageScript  = "alpine:3.22"
)

// A namespace goes into API paths and kubectl/helm arguments; a DNS-1123 label cannot hold "..", "/" or a leading dash.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

const rolloutGrace = time.Minute

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{store.ErrInvalid}, a...)...)
}

type params map[string]any

func (p params) str(key string) (string, error) {
	switch v := p[key].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	}
	return "", invalid("parameter %q must be a scalar", key)
}

func (p params) req(keys ...string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		v, err := p.str(k)
		if err != nil {
			return nil, err
		}
		if v == "" {
			return nil, invalid("parameter %q is required", k)
		}
		out[k] = v
	}
	return out, nil
}

func (p params) list(key string) ([]string, error) {
	switch v := p[key].(type) {
	case nil:
		return nil, nil
	case string:
		return []string{v}, nil
	case []any:
		out := make([]string, len(v))
		for i, e := range v {
			s, ok := e.(string)
			if !ok {
				return nil, invalid("parameter %q must contain strings", key)
			}
			out[i] = s
		}
		return out, nil
	}
	return nil, invalid("parameter %q must be a string or a list", key)
}

func (p params) env() (map[string]string, error) {
	m, ok := p["env"].(map[string]any)
	if p["env"] != nil && !ok {
		return nil, invalid("parameter \"env\" must be a map")
	}
	out := map[string]string{}
	for k, e := range m {
		s, err := params{k: e}.str(k)
		if err != nil {
			return nil, err
		}
		out[k] = s
	}
	return out, nil
}

func checkTimeout(d time.Duration) (time.Duration, error) {
	if d < time.Second {
		return 0, invalid("parameter \"timeout\" must be at least 1s")
	}
	return d, nil
}

func (p params) reqArg(keys ...string) (map[string]string, error) {
	out, err := p.req(keys...)
	for k, v := range out {
		if strings.HasPrefix(v, "-") {
			return nil, invalid("parameter %q must not start with '-'", k)
		}
	}
	return out, err
}

func (p params) timeout() (time.Duration, error) {
	switch v := p["timeout"].(type) {
	case nil:
		return 0, nil
	case float64:
		return checkTimeout(time.Duration(v * float64(time.Second)))
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return checkTimeout(time.Duration(n) * time.Second)
		}
		if d, err := time.ParseDuration(v); err == nil {
			return checkTimeout(d)
		}
	}
	return 0, invalid("parameter \"timeout\" must be seconds or a duration")
}

func Spec(blockType string, raw map[string]any, runID, nodeID string, d JobDefaults) (JobSpec, error) {
	p := params(raw)
	j := JobSpec{
		Name:           JobName(runID, nodeID),
		Namespace:      d.Namespace,
		ServiceAccount: d.ServiceAccount,
		Env:            map[string]string{},
		Labels:         map[string]string{managedBy: "bullship", runLabel: runID},
	}
	ns, err := p.str("namespace")
	if err != nil {
		return j, err
	}
	if ns != "" {
		j.Namespace = ns
	}
	if j.Timeout, err = p.timeout(); err != nil {
		return j, err
	}
	if j.Namespace == "" {
		return j, invalid("namespace is required")
	}
	// A plan leaves ${steps...} references unresolved; the run validates the final value.
	if !strings.Contains(j.Namespace, "${") && !dnsLabel.MatchString(j.Namespace) {
		return j, invalid("namespace %q is not a valid DNS label", j.Namespace)
	}
	switch blockType {
	case "container":
		err = specContainer(p, &j)
	case "helm":
		err = specHelm(p, &j)
	case "kubectl":
		err = specKubectl(p, &j)
	case "rollout_status":
		err = specRollout(p, &j)
	case "build":
		err = specBuild(p, &j)
	case "script":
		err = specScript(p, &j)
	default:
		err = invalid("unknown container block %q", blockType)
	}
	return j, err
}

func specContainer(p params, j *JobSpec) (err error) {
	r, err := p.req("image")
	if err != nil {
		return err
	}
	j.Image = r["image"]
	if j.Command, err = p.list("command"); err != nil {
		return err
	}
	if j.Args, err = p.list("args"); err != nil {
		return err
	}
	if j.Env, err = p.env(); err != nil {
		return err
	}
	j.SecretEnv, err = p.str("secret_env")
	return err
}

func specHelm(p params, j *JobSpec) error {
	r, err := p.reqArg("release", "chart")
	if err != nil {
		return err
	}
	version, err := p.str("version")
	if err != nil {
		return err
	}
	values, err := p.str("values")
	if err != nil {
		return err
	}
	j.Image = imageHelm
	helm := []string{"upgrade", "--install", "--wait", r["release"], r["chart"], "-n", j.Namespace}
	if version != "" {
		helm = append(helm, "--version", version)
	}
	if values == "" {
		j.Command, j.Args = []string{"helm"}, helm
		return nil
	}
	j.Env["VALUES"] = values
	j.Command = []string{"sh"}
	j.Args = append([]string{"-c", `printf %s "$VALUES" > /tmp/values.yaml && exec "$@" -f /tmp/values.yaml`, "sh", "helm"}, helm...)
	return nil
}

func specKubectl(p params, j *JobSpec) error {
	r, err := p.req("manifest")
	if err != nil {
		return err
	}
	j.Image = imageKubectl
	j.Env["MANIFEST"], j.Env["NS"] = r["manifest"], j.Namespace
	j.Command = []string{"sh", "-c"}
	j.Args = []string{`printf %s "$MANIFEST" | kubectl apply -n "$NS" -f -`}
	return nil
}

func specRollout(p params, j *JobSpec) error {
	r, err := p.reqArg("kind", "name")
	if err != nil {
		return err
	}
	j.Image = imageKubectl
	j.Command = []string{"kubectl"}
	j.Args = []string{"rollout", "status", r["kind"] + "/" + r["name"], "-n", j.Namespace}
	if j.Timeout > 0 {
		j.Args = append(j.Args, fmt.Sprintf("--timeout=%ds", int64(j.Timeout/time.Second)))
		j.Timeout += rolloutGrace
	}
	return nil
}

func specBuild(p params, j *JobSpec) error {
	r, err := p.req("context", "image")
	if err != nil {
		return err
	}
	if strings.ContainsAny(r["image"], ", \t\n") {
		return invalid("parameter \"image\" must not contain a comma or whitespace")
	}
	dockerfile, err := p.str("dockerfile")
	if err != nil {
		return err
	}
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	if j.DockerConfigSecret, err = p.str("secret"); err != nil {
		return err
	}
	j.Env["DOCKER_CONFIG"] = "/tmp/.docker"
	j.Env["BUILDKITD_FLAGS"] = "--oci-worker-no-process-sandbox"
	j.Image = imageBuild
	j.Command = []string{"buildctl-daemonless.sh"}
	j.Args = []string{
		"build", "--frontend", "dockerfile.v0",
		"--opt", "context=" + r["context"],
		"--opt", "filename=" + dockerfile,
		"--output", "type=image,name=" + r["image"] + ",push=true",
	}
	return nil
}

func specScript(p params, j *JobSpec) error {
	r, err := p.req("script")
	if err != nil {
		return err
	}
	image, err := p.str("image")
	if err != nil {
		return err
	}
	if image == "" {
		image = imageScript
	}
	j.Image = image
	j.Command = []string{"sh", "-c"}
	j.Args = []string{strings.TrimSpace(r["script"])}
	return nil
}
