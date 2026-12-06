package pipeline

type Kind int

const (
	InProcess Kind = iota
	Container
)

type BlockSpec struct {
	Type     string
	Kind     Kind
	Group    string
	Required []string
}

var Blocks = func() map[string]BlockSpec {
	m := map[string]BlockSpec{}
	for _, b := range []BlockSpec{
		{"start", InProcess, "Flow", nil},
		{"approval", InProcess, "Flow", nil},
		{"wait", InProcess, "Flow", []string{"seconds"}},
		{"subflow", InProcess, "Flow", []string{"pipeline", "version"}},
		{"window", InProcess, "Gates", []string{"days", "from", "to"}},
		{"metric_gate", InProcess, "Gates", []string{"url", "query", "op", "value"}},
		{"flag", InProcess, "Flags", []string{"env", "flag", "enabled"}},
		{"flag_gate", InProcess, "Flags", []string{"env", "flag", "enabled"}},
		{"http", InProcess, "Notify", []string{"url"}},
		{"promote", InProcess, "Release", []string{"env", "version"}},
		{"rollback", InProcess, "Release", []string{"env"}},
		{"container", Container, "Kubernetes", []string{"image"}},
		{"helm", Container, "Kubernetes", []string{"release", "chart", "namespace"}},
		{"kubectl", Container, "Kubernetes", []string{"manifest"}},
		{"rollout_status", Container, "Kubernetes", []string{"kind", "name"}},
		{"build", Container, "Build", []string{"context", "image"}},
		{"script", Container, "Build", []string{"script"}},
	} {
		m[b.Type] = b
	}
	return m
}()
