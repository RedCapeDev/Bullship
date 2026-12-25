package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

const modernMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`

func mcpPost(t *testing.T, srv *httptest.Server, token, body string, header map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(body))
	mustNil(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	mustNil(t, err)
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	mustNil(t, err)
	return res.StatusCode, string(out)
}

func legacyHeaders() map[string]string {
	return map[string]string{"MCP-Protocol-Version": "2025-11-25"}
}

func modernHeaders(method, name string) map[string]string {
	h := map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": method}
	if name != "" {
		h["Mcp-Name"] = name
	}
	return h
}

func sameJSON(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	mustNil(t, json.Unmarshal([]byte(want), &w))
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

type mcpResult struct {
	text   string
	failed bool
}

func callTool(t *testing.T, srv *httptest.Server, token, name, args string) mcpResult {
	t.Helper()
	code, body := mcpPost(t, srv, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`, legacyHeaders())
	if code != 200 {
		t.Fatalf("%s: %d %s", name, code, body)
	}
	var out struct {
		Result *struct {
			Content []struct{ Type, Text string }
			IsError bool
		}
	}
	mustNil(t, json.Unmarshal([]byte(body), &out))
	if out.Result == nil || len(out.Result.Content) != 1 || out.Result.Content[0].Type != "text" {
		t.Fatalf("%s: %s", name, body)
	}
	return mcpResult{out.Result.Content[0].Text, out.Result.IsError}
}

func okTool(t *testing.T, srv *httptest.Server, token, name, args string) string {
	t.Helper()
	r := callTool(t, srv, token, name, args)
	if r.failed {
		t.Fatalf("%s %s: %s", name, args, r.text)
	}
	return r.text
}

func failTool(t *testing.T, srv *httptest.Server, token, name, args, contains string) {
	t.Helper()
	r := callTool(t, srv, token, name, args)
	if !r.failed || !strings.Contains(r.text, contains) {
		t.Fatalf("%s %s: failed=%v %s, want an error with %q", name, args, r.failed, r.text, contains)
	}
}

func namedServiceAccountKey(t *testing.T, srv *httptest.Server, name, role string) string {
	t.Helper()
	var account struct{ ID int64 }
	mustNil(t, json.Unmarshal([]byte(want(t, srv, 200, "POST", "/api/service-accounts", `{"name":"`+name+`","root_role":"`+role+`"}`)), &account))
	var key struct{ Token string }
	mustNil(t, json.Unmarshal([]byte(want(t, srv, 200, "POST", "/api/service-accounts/"+strconvFormat(account.ID)+"/keys", `{"name":"`+name+`-key"}`)), &key))
	return key.Token
}

func TestMCPLegacyProtocol(t *testing.T) {
	_, srv := newTestApp(t)
	version := `{"name":"bullship","version":"` + Version + `"}`
	instructions, err := json.Marshal(mcpInstructions)
	mustNil(t, err)

	for asked, answered := range map[string]string{"2025-11-25": "2025-11-25", "2025-06-18": "2025-06-18", "2024-11-05": "2025-11-25"} {
		code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+asked+`","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`, nil)
		if code != 200 {
			t.Fatalf("initialize: %d %s", code, body)
		}
		sameJSON(t, body, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"`+answered+`","capabilities":{"tools":{}},"serverInfo":`+version+`,"instructions":`+string(instructions)+`}}`)
	}
	for _, header := range []map[string]string{legacyHeaders(), {"MCP-Protocol-Version": "2025-06-18"}} {
		code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, header)
		if code != 202 || body != "" {
			t.Fatalf("notification: %d %q", code, body)
		}
		code, body = mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":"p","method":"ping"}`, header)
		if code != 200 {
			t.Fatalf("ping: %d %s", code, body)
		}
		sameJSON(t, body, `{"jsonrpc":"2.0","id":"p","result":{}}`)
	}
	code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_environments"}}`, legacyHeaders())
	envs := strings.TrimSpace(want(t, srv, 200, "GET", "/api/environments", ""))
	text, err := json.Marshal(envs)
	mustNil(t, err)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	sameJSON(t, body, `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":`+string(text)+`}],"isError":false}}`)

	code, body = mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`, legacyHeaders())
	var list struct {
		Result map[string]json.RawMessage
	}
	mustNil(t, json.Unmarshal([]byte(body), &list))
	if code != 200 || len(list.Result) != 1 {
		t.Fatalf("%d %s", code, body)
	}
	var tools []struct {
		Name        string
		Description string
		InputSchema map[string]any
		Annotations map[string]bool
	}
	mustNil(t, json.Unmarshal(list.Result["tools"], &tools))
	names := []string{}
	for _, tool := range tools {
		names = append(names, tool.Name)
		read := strings.HasPrefix(tool.Name, "list_") || strings.HasPrefix(tool.Name, "get_") || tool.Name == "explain_flag"
		if tool.Annotations["readOnlyHint"] != read || tool.Description == "" || tool.InputSchema["type"] != "object" || tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s: %+v", tool.Name, tool)
		}
		if tool.Name == "delete_flag" && !tool.Annotations["destructiveHint"] {
			t.Errorf("delete_flag is not destructive")
		}
	}
	wanted := "list_flags get_flag create_flag set_flag_state delete_flag explain_flag list_stale_flags get_code_references list_environments create_change_request list_experiments get_experiment_results"
	if strings.Join(names, " ") != wanted {
		t.Fatalf("tools: %v", names)
	}

	for _, c := range []struct {
		body   string
		status int
		want   string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, 200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"Method not found: resources/list"}}`},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope"}}`, 200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"Unknown tool: nope"}}`},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_flag","arguments":[1]}}`, 200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"Invalid params: arguments must be an object"}}`},
		{`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, 400, `{"jsonrpc":"2.0","error":{"code":-32600,"message":"JSON-RPC batches are not supported; send one message for each request"}}`},
		{`{`, 400, `{"jsonrpc":"2.0","error":{"code":-32700,"message":"Parse error"}}`},
		{`{"jsonrpc":"2.0","id":null,"method":"ping"}`, 400, `{"jsonrpc":"2.0","error":{"code":-32600,"message":"The id must be a string or a number"}}`},
		{`{"jsonrpc":"1.0","id":1,"method":"ping"}`, 400, `{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"Invalid request"}}`},
	} {
		code, body := mcpPost(t, srv, testAdminToken, c.body, legacyHeaders())
		if code != c.status {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
		sameJSON(t, body, c.want)
	}
	if code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":9,"result":{}}`, legacyHeaders()); code != 202 || body != "" {
		t.Errorf("client response: %d %q", code, body)
	}
	code, body = mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"MCP-Protocol-Version": "2024-11-05"})
	if code != 400 {
		t.Fatalf("old version: %d %s", code, body)
	}
	sameJSON(t, body, `{"jsonrpc":"2.0","id":1,"error":{"code":-32022,"message":"Unsupported protocol version","data":{"supported":["2026-07-28","2025-11-25","2025-06-18"],"requested":"2024-11-05"}}}`)
	if code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil); code != 400 || !strings.Contains(body, "-32020") {
		t.Fatalf("no version header: %d %s", code, body)
	}
	huge := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", mcpMaxBody) + `"}}`
	if code, body := mcpPost(t, srv, testAdminToken, huge, legacyHeaders()); code != 413 {
		t.Fatalf("large body: %d %s", code, body)
	}
}

func TestMCPModernProtocol(t *testing.T) {
	_, srv := newTestApp(t)
	info := `"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"bullship","version":"` + Version + `"}}`
	instructions, err := json.Marshal(mcpInstructions)
	mustNil(t, err)

	code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":"d","method":"server/discover","params":{`+modernMeta+`}}`, modernHeaders("server/discover", ""))
	if code != 200 {
		t.Fatalf("discover: %d %s", code, body)
	}
	sameJSON(t, body, `{"jsonrpc":"2.0","id":"d","result":{"resultType":"complete","supportedVersions":["2026-07-28","2025-11-25","2025-06-18"],"capabilities":{"tools":{}},"instructions":`+string(instructions)+`,"ttlMs":300000,"cacheScope":"private",`+info+`}}`)

	code, body = mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{`+modernMeta+`}}`, modernHeaders("tools/list", ""))
	var list struct{ Result map[string]any }
	mustNil(t, json.Unmarshal([]byte(body), &list))
	if code != 200 || list.Result["resultType"] != "complete" || list.Result["ttlMs"] != 300000.0 || list.Result["cacheScope"] != "private" || len(list.Result["tools"].([]any)) != len(mcpTools) {
		t.Fatalf("list: %d %s", code, body)
	}

	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_flag","arguments":{"key":"nope"},` + modernMeta + `}}`
	for _, name := range []string{"get_flag", "=?base64?" + base64.StdEncoding.EncodeToString([]byte("get_flag")) + "?="} {
		code, body = mcpPost(t, srv, testAdminToken, call, modernHeaders("tools/call", name))
		if code != 200 {
			t.Fatalf("call: %d %s", code, body)
		}
		sameJSON(t, body, `{"jsonrpc":"2.0","id":3,"result":{"resultType":"complete","content":[{"type":"text","text":"not found: flag nope"}],"isError":true,`+info+`}}`)
	}

	if code, body := mcpPost(t, srv, testAdminToken, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, modernHeaders("notifications/cancelled", "")); code != 202 || body != "" {
		t.Fatalf("notification: %d %q", code, body)
	}

	list2 := `{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{` + modernMeta + `}}`
	with := func(h map[string]string, k, v string) map[string]string {
		if v == "" {
			delete(h, k)
		} else {
			h[k] = v
		}
		return h
	}
	future := strings.ReplaceAll(list2, "2026-07-28", "2099-01-01")
	for name, c := range map[string]struct {
		body   string
		header map[string]string
		status int
		code   int
	}{
		"version differs":        {list2, with(modernHeaders("tools/list", ""), "MCP-Protocol-Version", "2025-11-25"), 400, -32020},
		"version header missing": {list2, with(modernHeaders("tools/list", ""), "MCP-Protocol-Version", ""), 400, -32020},
		"method header missing":  {list2, modernHeaders("", ""), 400, -32020},
		"method header differs":  {list2, modernHeaders("tools/call", ""), 400, -32020},
		"method header case":     {list2, modernHeaders("Tools/List", ""), 400, -32020},
		"name header missing":    {call, modernHeaders("tools/call", ""), 400, -32020},
		"name header differs":    {call, modernHeaders("tools/call", "delete_flag"), 400, -32020},
		"name header bad base64": {call, modernHeaders("tools/call", "=?base64?***?="), 400, -32020},
		"unsupported version":    {future, with(modernHeaders("tools/list", ""), "MCP-Protocol-Version", "2099-01-01"), 400, -32022},
		"no meta":                {`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`, modernHeaders("tools/list", ""), 400, -32602},
		"no client capabilities": {`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`, modernHeaders("tools/list", ""), 400, -32602},
		"ping is gone":           {`{"jsonrpc":"2.0","id":4,"method":"ping","params":{` + modernMeta + `}}`, modernHeaders("ping", ""), 404, -32601},
		"initialize is gone":     {`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{` + modernMeta + `}}`, modernHeaders("initialize", ""), 404, -32601},
		"batch":                  {`[` + list2 + `]`, modernHeaders("tools/list", ""), 400, -32600},
	} {
		code, body := mcpPost(t, srv, testAdminToken, c.body, c.header)
		var out struct{ Error struct{ Code int } }
		mustNil(t, json.Unmarshal([]byte(body), &out))
		if code != c.status || out.Error.Code != c.code {
			t.Errorf("%s: %d %s, want %d %d", name, code, body, c.status, c.code)
		}
	}
}

func TestMCPTools(t *testing.T) {
	_, srv := newTestApp(t)
	admin := testAdminToken

	okTool(t, srv, admin, "create_flag", `{"key":"checkout","description":"New checkout"}`)
	okTool(t, srv, admin, "create_flag", `{"key":"other"}`)
	if out := okTool(t, srv, admin, "create_flag", `{"key":"owned","owner":"Ops","purpose":"release","remove_by":"2030-01-31"}`); !strings.Contains(out, `"owner":"Ops","purpose":"release","remove_by":"2030-01-31"`) {
		t.Fatal(out)
	}
	failTool(t, srv, admin, "create_flag", `{"key":"bad","remove_by":"soon"}`, "remove_by")
	okTool(t, srv, admin, "delete_flag", `{"key":"owned"}`)
	failTool(t, srv, admin, "create_flag", `{"key":"checkout","description":"overwrite"}`, "exists already")
	failTool(t, srv, admin, "create_flag", `{"key":"x","project":"nope"}`, "nope")

	state := `{"env":"production","key":"checkout","enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"value":true}]}`
	if out := okTool(t, srv, admin, "set_flag_state", state); !strings.Contains(out, `"enabled":true`) {
		t.Fatal(out)
	}
	failTool(t, srv, admin, "set_flag_state", `{"env":"production","key":"checkout","enabled":true,"default":false,"rules":[{"condition":[],"value":true}]}`, "unknown field")
	failTool(t, srv, admin, "set_flag_state", `{"env":"production","key":"checkout","enabled":true,"default":false}`, `missing argument "rules"`)
	failTool(t, srv, admin, "set_flag_state", `{"env":"production","key":"checkout","enabled":"yes","default":false,"rules":[]}`, "must be of type boolean")
	failTool(t, srv, admin, "set_flag_state", `{"env":"nope","key":"checkout","enabled":true,"default":false,"rules":[]}`, "nope")
	failTool(t, srv, admin, "set_flag_state", `{"env":"production","key":"checkout","enabled":true,"default":false,"rules":[{"variants":[{"value":1,"weight":1}]}]}`, "sum to 1000")

	listed := okTool(t, srv, admin, "list_flags", `{"search":"CHECK","project":"default"}`)
	sameJSON(t, listed, `[{"key":"checkout","project":"default","description":"New checkout","environments":{"production":true}}]`)
	sameJSON(t, okTool(t, srv, admin, "list_flags", `{"search":"zzz"}`), `[]`)
	failTool(t, srv, admin, "list_flags", `{"project":"nope"}`, "not found")
	failTool(t, srv, admin, "list_flags", `{"projet":"default"}`, `unknown argument "projet"`)

	if out := okTool(t, srv, admin, "get_flag", `{"key":"checkout"}`); !strings.Contains(out, `"country"`) {
		t.Fatal(out)
	}
	failTool(t, srv, admin, "get_flag", `{}`, `missing argument "key"`)
	for _, bad := range []string{`".."`, `"."`, `"a/b"`, `"a?b"`, `"A"`, `""`} {
		failTool(t, srv, admin, "delete_flag", `{"key":`+bad+`}`, "key")
	}
	failTool(t, srv, admin, "delete_flag", `{"key":7}`, "must be of type string")

	if out := okTool(t, srv, admin, "explain_flag", `{"env":"production","key":"checkout","context":{"country":"PL"}}`); !strings.Contains(out, `"reason":"rule:0"`) {
		t.Fatal(out)
	}
	okTool(t, srv, admin, "explain_flag", `{"env":"production","key":"checkout"}`)
	failTool(t, srv, admin, "explain_flag", `{"env":"production","key":"nope"}`, "not found")

	okTool(t, srv, admin, "list_stale_flags", `{}`)
	failTool(t, srv, admin, "get_code_references", `{"key":"no-such-flag"}`, "not found")
	okTool(t, srv, admin, "list_environments", `{}`)

	put(t, srv, "/api/flags/ab", `{}`)
	put(t, srv, abProduct, abFlag)
	put(t, srv, "/api/experiments/exp", abBody)
	if out := okTool(t, srv, admin, "list_experiments", `{}`); !strings.Contains(out, `"exp"`) {
		t.Fatal(out)
	}
	if out := okTool(t, srv, admin, "get_experiment_results", `{"key":"exp"}`); !strings.Contains(out, `"sample_ratio"`) {
		t.Fatal(out)
	}
	failTool(t, srv, admin, "get_experiment_results", `{"key":"nope"}`, "not found")

	failTool(t, srv, admin, "create_change_request", `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"other"}]}`, "does not require")
	failTool(t, srv, admin, "create_change_request", `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flg":"other"}]}`, "unknown field")

	okTool(t, srv, admin, "delete_flag", `{"key":"other"}`)
	failTool(t, srv, admin, "delete_flag", `{"key":"other"}`, "not found")
}

func TestMCPProtectedEnvironment(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	put(t, srv, "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
	failTool(t, srv, testAdminToken, "set_flag_state", `{"env":"production","key":"f","enabled":true,"default":false,"rules":[]}`, "change request required")
	out := okTool(t, srv, testAdminToken, "create_change_request", `{"project":"default","env":"production","title":"on","state":"in_review","changes":[{"op":"set_state","flag":"f","payload":{"enabled":true,"default":false,"rules":[]}}]}`)
	var cr ChangeRequest
	mustNil(t, json.Unmarshal([]byte(out), &cr))
	if cr.State != "in_review" || len(cr.Changes) != 1 {
		t.Fatal(out)
	}
}

func TestMCPViewerServiceAccountAndPrivateProject(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/hidden", `{"name":"Hidden","visibility":"private"}`)
	put(t, srv, "/api/flags/secret", `{"description":"s","project":"hidden"}`)
	put(t, srv, "/api/flags/open", `{}`)
	viewer := namedServiceAccountKey(t, srv, "reader", "viewer")

	if out := okTool(t, srv, viewer, "list_flags", `{}`); !strings.Contains(out, `"open"`) || strings.Contains(out, "secret") {
		t.Fatal(out)
	}
	okTool(t, srv, viewer, "get_flag", `{"key":"open"}`)
	okTool(t, srv, viewer, "explain_flag", `{"env":"production","key":"open"}`)
	failTool(t, srv, viewer, "get_flag", `{"key":"secret"}`, "not found: flag secret")
	failTool(t, srv, viewer, "explain_flag", `{"env":"production","key":"secret"}`, "not found")
	failTool(t, srv, viewer, "list_flags", `{"project":"hidden"}`, "not found")

	for name, args := range map[string]string{
		"create_flag":    `{"key":"new"}`,
		"delete_flag":    `{"key":"open"}`,
		"set_flag_state": `{"env":"production","key":"open","enabled":true,"default":false,"rules":[]}`,
	} {
		failTool(t, srv, viewer, name, args, "forbidden")
	}
	_, api := doAs(t, srv, viewer, "DELETE", "/api/flags/open", "")
	if got := callTool(t, srv, viewer, "delete_flag", `{"key":"open"}`); got.text != strings.TrimSpace(api) {
		t.Fatalf("tool %q, API %q", got.text, api)
	}
}

func TestMCPAuditAndLog(t *testing.T) {
	app, srv := newTestApp(t)
	editor := namedServiceAccountKey(t, srv, "agent", "admin")

	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	before := app.ops.requests[200].Load()
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_flag","arguments":{"key":"made"}}}`))
	req.Header.Set("Authorization", "Bearer "+editor)
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	req.Header.Set("User-Agent", "agent-client/1")
	req.RemoteAddr = "192.0.2.7:1234"
	app.Handler().ServeHTTP(httptest.NewRecorder(), req)
	line := buf.String()
	if n := app.ops.requests[200].Load() - before; n != 1 {
		t.Fatalf("counted %d requests", n)
	}
	for _, part := range []string{`"msg":"audit"`, `"route":"PUT /api/flags/{key}"`, `"path":"/api/flags/made"`, `"via":"mcp"`, `"key_name":"agent"`} {
		if !strings.Contains(line, part) {
			t.Errorf("log lacks %s: %s", part, line)
		}
	}
	if strings.Count(line, `"msg":"audit"`) != 1 || strings.Contains(line, editor) {
		t.Fatalf("log: %s", line)
	}

	events := want(t, srv, 200, "GET", "/api/events?limit=1", "")
	for _, part := range []string{`"service_account"`, `"agent"`, `"flag.`, `"agent-client/1"`, `"192.0.2.7"`} {
		if !strings.Contains(events, part) {
			t.Errorf("audit event lacks %s: %s", part, events)
		}
	}
}

func TestMCPOversizeResult(t *testing.T) {
	_, srv := newTestApp(t)
	long := strings.Repeat("d", 100_000)
	for _, key := range []string{"a", "b", "c"} {
		put(t, srv, "/api/flags/"+key, `{"description":"`+long+`"}`)
	}
	failTool(t, srv, testAdminToken, "list_flags", `{}`, "Narrow the request with the project or search argument")
	if out := okTool(t, srv, testAdminToken, "get_flag", `{"key":"a"}`); len(out) < len(long) {
		t.Fatal(len(out))
	}
}

func TestMCPSecurity(t *testing.T) {
	a, srv := newTestApp(t)
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	session, _ := sessionToken(t, a, "admin")

	for token, status := range map[string]int{"": 401, "bs_admin_nothere0000000000": 401, server: 403, client: 403, testAdminToken: 200} {
		if code, body := mcpPost(t, srv, token, ping, legacyHeaders()); code != status {
			t.Errorf("token %q: %d %s, want %d", token, code, body, status)
		}
	}
	for name, header := range map[string]map[string]string{
		"cookie":            {"Cookie": sessionCookie + "=" + session},
		"cookie with empty": {"Cookie": sessionCookie + "=" + session, "Authorization": "Bearer "},
		"session as bearer": {"Authorization": "Bearer " + session},
	} {
		header["MCP-Protocol-Version"] = "2025-11-25"
		if code, body := mcpPost(t, srv, "", ping, header); code != 401 && code != 403 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	res := rawReq(t, srv, "POST", "/mcp?key="+testAdminToken, "", nil)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("?key=: %d", res.StatusCode)
	}
	for _, method := range []string{"GET", "DELETE", "PUT", "OPTIONS"} {
		res := rawReq(t, srv, method, "/mcp", testAdminToken, nil)
		res.Body.Close()
		if res.StatusCode != 405 || res.Header.Get("Allow") != "POST" {
			t.Errorf("%s: %d", method, res.StatusCode)
		}
	}
	for origin, status := range map[string]int{"http://evil.example": 403, "null": 403, "https://" + strings.TrimPrefix(srv.URL, "http://"): 200, srv.URL: 200} {
		h := legacyHeaders()
		h["Origin"] = origin
		code, body := mcpPost(t, srv, testAdminToken, ping, h)
		if code != status {
			t.Errorf("origin %s: %d %s, want %d", origin, code, body, status)
		}
	}
	req, err := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(ping))
	mustNil(t, err)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	req.Header.Set("Origin", "http://evil.example")
	res, err = srv.Client().Do(req)
	mustNil(t, err)
	res.Body.Close()
	if got := res.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("CORS header: %s", got)
	}
}
