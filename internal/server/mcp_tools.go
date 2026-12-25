package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/store"
)

const mcpMaxResult = 256 << 10

type mcpArg struct {
	name     string
	kind     string
	required bool
	key      bool
	schema   map[string]any
}

type mcpTool struct {
	name        string
	description string
	narrow      string
	readOnly    bool
	destructive bool
	args        []mcpArg
	run         func(c mcpCaller, args map[string]json.RawMessage) (string, bool)
}

type mcpCaller struct {
	app   *App
	api   http.Handler
	outer *http.Request
}

type mcpRecorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (w *mcpRecorder) Header() http.Header { return w.header }

func (w *mcpRecorder) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
}

func (w *mcpRecorder) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(b)
}

func (c mcpCaller) do(method, target string, body []byte) (int, []byte, error) {
	start := time.Now()
	who := &caller{}
	ctx := context.WithValue(c.outer.Context(), callerKey{}, who)
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Host, req.RemoteAddr, req.TLS = c.outer.Host, c.outer.RemoteAddr, c.outer.TLS
	for _, name := range []string{"Authorization", "User-Agent", "X-Forwarded-For"} {
		if values := c.outer.Header.Values(name); len(values) != 0 {
			req.Header[name] = slices.Clone(values)
		}
	}
	rec := &mcpRecorder{header: http.Header{}}
	c.api.ServeHTTP(rec, req)
	if rec.code == 0 {
		rec.code = http.StatusOK
	}
	logRequest(req, who, rec.code, start, slog.String("via", "mcp"))
	return rec.code, rec.body.Bytes(), nil
}

func (c mcpCaller) call(method, target string, body any) (string, bool) {
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
	}
	code, out, err := c.do(method, target, raw)
	if err != nil {
		slog.Error("mcp", "err", err)
		return "internal error", true
	}
	return strings.TrimSpace(string(out)), code < 200 || code > 299
}

func (c mcpCaller) flags(project string) ([]json.RawMessage, string, bool) {
	target := "/api/flags"
	if project != "" {
		target += "?" + url.Values{"project": {project}}.Encode()
	}
	text, failed := c.call(http.MethodGet, target, nil)
	if failed {
		return nil, text, true
	}
	var flags []json.RawMessage
	if err := json.Unmarshal([]byte(text), &flags); err != nil {
		slog.Error("mcp", "err", err)
		return nil, "internal error", true
	}
	return flags, "", false
}

func (c mcpCaller) flag(key string) (json.RawMessage, string, bool) {
	flags, text, failed := c.flags("")
	if failed {
		return nil, text, true
	}
	for _, raw := range flags {
		var f struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(raw, &f) == nil && f.Key == key {
			return raw, "", false
		}
	}
	return nil, "", false
}

func mcpArgString(args map[string]json.RawMessage, name string) string {
	s, _ := mcpString(args[name])
	return s
}

func mcpPath(format string, args map[string]json.RawMessage, names ...string) string {
	parts := make([]any, len(names))
	for i, name := range names {
		parts[i] = url.PathEscape(mcpArgString(args, name))
	}
	return fmt.Sprintf(format, parts...)
}

func mcpGet(format string, names ...string) func(mcpCaller, map[string]json.RawMessage) (string, bool) {
	return func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
		return c.call(http.MethodGet, mcpPath(format, args, names...), nil)
	}
}

func mcpStrict(raw json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func mcpCheckArgs(tool *mcpTool, args map[string]json.RawMessage) error {
	var unknown []string
	for name := range args {
		if !slices.ContainsFunc(tool.args, func(a mcpArg) bool { return a.name == name }) {
			unknown = append(unknown, fmt.Sprintf("%q", name))
		}
	}
	if len(unknown) != 0 {
		slices.Sort(unknown)
		return fmt.Errorf("unknown argument %s", strings.Join(unknown, ", "))
	}
	for _, a := range tool.args {
		raw, ok := args[a.name]
		if !ok {
			if a.required {
				return fmt.Errorf("missing argument %q", a.name)
			}
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("argument %q: %v", a.name, err)
		}
		valid := true
		switch a.kind {
		case "string":
			_, valid = v.(string)
		case "boolean":
			_, valid = v.(bool)
		case "object":
			_, valid = v.(map[string]any)
		case "array":
			_, valid = v.([]any)
		}
		if !valid {
			return fmt.Errorf("argument %q must be of type %s", a.name, a.kind)
		}
		if s, _ := v.(string); a.key && (!store.ValidKey(s) || s == "." || s == "..") {
			return fmt.Errorf("argument %q: %v: key %q", a.name, store.ErrInvalid, s)
		}
		if allowed, ok := a.schema["enum"].([]string); ok {
			if s, _ := v.(string); !slices.Contains(allowed, s) {
				return fmt.Errorf("argument %q must be one of %s", a.name, strings.Join(allowed, ", "))
			}
		}
	}
	return nil
}

func (t *mcpTool) describe() map[string]any {
	properties, required := map[string]any{}, []string{}
	for _, a := range t.args {
		p := map[string]any{}
		if a.kind != "any" {
			p["type"] = a.kind
		}
		if a.key {
			p["pattern"], p["maxLength"] = "^[a-z0-9._-]+$", 64
		}
		for k, v := range a.schema {
			p[k] = v
		}
		properties[a.name] = p
		if a.required {
			required = append(required, a.name)
		}
	}
	annotations := map[string]any{"readOnlyHint": t.readOnly, "openWorldHint": false}
	if !t.readOnly {
		annotations["destructiveHint"] = t.destructive
	}
	return map[string]any{
		"name":        t.name,
		"description": t.description,
		"inputSchema": map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false},
		"annotations": annotations,
	}
}

func (a *App) mcpListTools(w http.ResponseWriter, id json.RawMessage, params map[string]json.RawMessage, modern bool) {
	if _, ok := params["cursor"]; ok {
		mcpFail(w, http.StatusOK, id, mcpInvalidParams, "Invalid cursor")
		return
	}
	tools := make([]map[string]any, len(mcpTools))
	for i := range mcpTools {
		tools[i] = mcpTools[i].describe()
	}
	result := map[string]any{"tools": tools}
	if modern {
		result["ttlMs"], result["cacheScope"] = mcpTTLMs, "private"
		result = mcpModernResult(result)
	}
	mcpWrite(w, http.StatusOK, mcpMessage{ID: id, Result: result})
}

func (a *App) mcpCallTool(w http.ResponseWriter, r *http.Request, api http.Handler, id json.RawMessage, params map[string]json.RawMessage, modern bool) {
	name, ok := mcpString(params["name"])
	if !ok {
		mcpFail(w, http.StatusOK, id, mcpInvalidParams, "Invalid params: name must be a string")
		return
	}
	i := slices.IndexFunc(mcpTools, func(t mcpTool) bool { return t.name == name })
	if i < 0 {
		mcpFail(w, http.StatusOK, id, mcpInvalidParams, "Unknown tool: %s", name)
		return
	}
	tool := &mcpTools[i]
	args := map[string]json.RawMessage{}
	if raw, ok := params["arguments"]; ok {
		if err := json.Unmarshal(raw, &args); err != nil || args == nil {
			mcpFail(w, http.StatusOK, id, mcpInvalidParams, "Invalid params: arguments must be an object")
			return
		}
	}
	var text string
	failed := true
	if err := mcpCheckArgs(tool, args); err != nil {
		text = "invalid arguments: " + err.Error()
	} else {
		text, failed = tool.run(mcpCaller{app: a, api: api, outer: r}, args)
	}
	if len(text) > mcpMaxResult {
		text, failed = fmt.Sprintf("the result is %d bytes, more than the limit of %d. %s", len(text), mcpMaxResult, tool.narrow), true
	}
	result := map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": failed}
	if modern {
		result = mcpModernResult(result)
	}
	mcpWrite(w, http.StatusOK, mcpMessage{ID: id, Result: result})
}

var (
	mcpFlagKey = mcpArg{name: "key", kind: "string", required: true, key: true, schema: map[string]any{"description": "Flag key"}}
	mcpEnvKey  = mcpArg{name: "env", kind: "string", required: true, key: true, schema: map[string]any{"description": "Environment key, see list_environments"}}
	mcpExpKey  = mcpArg{name: "key", kind: "string", required: true, key: true, schema: map[string]any{"description": "Experiment key"}}
)

const mcpRuleHelp = "A rule has conditions (all must match: attr, op, value; op is eq, neq, in, contains, gt, lt, semver_eq, semver_gt, semver_lt, semver_gte, semver_lte or regex), " +
	"optional segments (segment keys), and either value, or variants (value and weight, weights sum to 1000). " +
	"An optional rollout has percent (0 to 100) and stickiness (attribute, default userId). The first matching rule wins."

var mcpTools = []mcpTool{
	{
		name:        "list_flags",
		description: "List flags: key, project, description and whether each environment has the flag enabled. Use get_flag for defaults and rules.",
		narrow:      "Narrow the request with the project or search argument.",
		readOnly:    true,
		args: []mcpArg{
			{name: "project", kind: "string", key: true, schema: map[string]any{"description": "Only flags of this project"}},
			{name: "search", kind: "string", schema: map[string]any{"description": "Only flags with this text in the key or description, ignoring case", "maxLength": 256}},
		},
		run: mcpListFlags,
	},
	{
		name:        "get_flag",
		description: "Get one flag with its state (enabled, default, rules, version) in every environment.",
		narrow:      "This flag is too large to return; open it in the Bullship UI.",
		readOnly:    true,
		args:        []mcpArg{mcpFlagKey},
		run: func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
			key := mcpArgString(args, "key")
			flag, text, failed := c.flag(key)
			switch {
			case failed:
				return text, true
			case flag == nil:
				return fmt.Sprintf("%v: flag %s", store.ErrNotFound, key), true
			}
			return string(flag), false
		},
	},
	{
		name:        "create_flag",
		description: "Create a flag. It starts disabled in every environment. Fails if a flag with this key exists.",
		args: []mcpArg{
			mcpFlagKey,
			{name: "description", kind: "string", schema: map[string]any{"description": "What the flag controls"}},
			{name: "project", kind: "string", key: true, schema: map[string]any{"description": "Project key, default \"default\""}},
			{name: "owner", kind: "string", schema: map[string]any{"description": "Person or team to ask about the flag", "maxLength": 200}},
			{name: "purpose", kind: "string", schema: map[string]any{"description": "Why the flag exists", "enum": []string{"release", "experiment", "operational", "permission"}}},
			{name: "remove_by", kind: "string", schema: map[string]any{"description": "Date when the flag should be gone, as YYYY-MM-DD"}},
		},
		run: func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
			key := mcpArgString(args, "key")
			flag, text, failed := c.flag(key)
			switch {
			case failed:
				return text, true
			case flag != nil:
				return fmt.Sprintf("%v: flag %s exists already", store.ErrConflict, key), true
			}
			body := maps.Clone(args)
			delete(body, "key")
			return c.call(http.MethodPut, mcpPath("/api/flags/%s", args, "key"), body)
		},
	},
	{
		name: "set_flag_state",
		description: "Set the complete state of a flag in one environment. This replaces enabled, default and all rules: " +
			"a rule that you leave out is removed. Read the flag with get_flag first. In a protected environment this fails " +
			"and you must use create_change_request. " + mcpRuleHelp,
		destructive: true,
		args: []mcpArg{
			mcpEnvKey,
			mcpFlagKey,
			{name: "enabled", kind: "boolean", required: true},
			{name: "default", kind: "any", required: true, schema: map[string]any{"description": "Value when no rule matches, any JSON value"}},
			{name: "rules", kind: "array", required: true, schema: map[string]any{"description": "All rules of the flag; [] removes every rule", "items": map[string]any{"type": "object"}}},
		},
		run: func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
			var rules []eval.Rule
			if err := mcpStrict(args["rules"], &rules); err != nil {
				return "invalid arguments: rules: " + err.Error(), true
			}
			body := map[string]json.RawMessage{"enabled": args["enabled"], "default": args["default"], "rules": args["rules"]}
			return c.call(http.MethodPut, mcpPath("/api/environments/%s/flags/%s", args, "env", "key"), body)
		},
	},
	{
		name:        "delete_flag",
		description: "Delete a flag in every environment. This cannot be undone.",
		destructive: true,
		args:        []mcpArg{mcpFlagKey},
		run: func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
			return c.call(http.MethodDelete, mcpPath("/api/flags/%s", args, "key"), nil)
		},
	},
	{
		name:        "explain_flag",
		description: "Evaluate a flag for a context and explain, rule by rule, why it has that value. It does not count as an evaluation.",
		narrow:      "Send a smaller context.",
		readOnly:    true,
		args: []mcpArg{
			mcpEnvKey,
			mcpFlagKey,
			{name: "context", kind: "object", schema: map[string]any{"description": "Attributes of the user, for example {\"userId\":\"1\",\"country\":\"PL\"}"}},
		},
		run: func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
			body := args["context"]
			if body == nil {
				body = json.RawMessage("{}")
			}
			return c.call(http.MethodPost, mcpPath("/api/environments/%s/explain/%s", args, "env", "key"), body)
		},
	},
	{
		name:        "list_stale_flags",
		description: "List flags that look unused, that always return one value or whose removal date has passed.",
		narrow:      "The list is too long; use the Bullship UI.",
		readOnly:    true,
		run:         mcpGet("/api/insights/stale"),
	},
	{
		name:        "get_code_references",
		description: "List the places in scanned source repositories that use a flag key.",
		narrow:      "The list is too long; use the Bullship UI.",
		readOnly:    true,
		args:        []mcpArg{mcpFlagKey},
		run:         mcpGet("/api/flags/%s/code-references", "key"),
	},
	{
		name:        "list_environments",
		description: "List the environments.",
		narrow:      "The list is too long; use the Bullship UI.",
		readOnly:    true,
		run:         mcpGet("/api/environments"),
	},
	{
		name: "create_change_request",
		description: "Propose flag changes for a protected environment. People approve it before it is applied. " +
			"Each change has op set_state (with payload: enabled, default, rules, which replaces the whole state) or clear_state, " +
			"and flag. Read each flag with get_flag first. " + mcpRuleHelp,
		args: []mcpArg{
			{name: "project", kind: "string", required: true, key: true, schema: map[string]any{"description": "Project of the flags"}},
			mcpEnvKey,
			{name: "title", kind: "string", required: true},
			{name: "changes", kind: "array", required: true, schema: map[string]any{"minItems": 1, "maxItems": 100, "items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"op":      map[string]any{"type": "string", "enum": []string{"set_state", "clear_state"}},
					"flag":    map[string]any{"type": "string"},
					"payload": map[string]any{"type": "object"},
				},
				"required": []string{"op", "flag"},
			}}},
			{name: "state", kind: "string", schema: map[string]any{"enum": []string{"draft", "in_review"}, "description": "in_review asks for approval at once; default draft"}},
		},
		run: func(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
			var changes []store.Change
			if err := mcpStrict(args["changes"], &changes); err != nil {
				return "invalid arguments: changes: " + err.Error(), true
			}
			return c.call(http.MethodPost, "/api/change-requests", args)
		},
	},
	{
		name:        "list_experiments",
		description: "List experiments.",
		narrow:      "The list is too long; use get_experiment_results for one experiment.",
		readOnly:    true,
		run:         mcpGet("/api/experiments"),
	},
	{
		name:        "get_experiment_results",
		description: "Get the results of an experiment: status, sample ratio and every metric per variant.",
		narrow:      "The result is too large; use the Bullship UI.",
		readOnly:    true,
		args:        []mcpArg{mcpExpKey},
		run:         mcpGet("/api/experiments/%s/results", "key"),
	},
}

func mcpListFlags(c mcpCaller, args map[string]json.RawMessage) (string, bool) {
	flags, text, failed := c.flags(mcpArgString(args, "project"))
	if failed {
		return text, true
	}
	type short struct {
		Key          string          `json:"key"`
		Project      string          `json:"project"`
		Description  string          `json:"description"`
		Environments map[string]bool `json:"environments"`
	}
	search := strings.ToLower(mcpArgString(args, "search"))
	out := []short{}
	for _, raw := range flags {
		var f store.FlagView
		if err := json.Unmarshal(raw, &f); err != nil {
			slog.Error("mcp", "err", err)
			return "internal error", true
		}
		if !strings.Contains(strings.ToLower(f.Key), search) && !strings.Contains(strings.ToLower(f.Description), search) {
			continue
		}
		s := short{Key: f.Key, Project: f.Project, Description: f.Description, Environments: map[string]bool{}}
		for env, state := range f.Environments {
			s.Environments[env] = state.Enabled
		}
		out = append(out, s)
	}
	b, err := json.Marshal(out)
	if err != nil {
		slog.Error("mcp", "err", err)
		return "internal error", true
	}
	return string(b), false
}
