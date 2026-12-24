package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/eval"
)

func TestExplainRoute(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/segments/beta", `{"name":"Beta","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
	put(t, srv, "/api/flags/f", `{"description":"d"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"segments":["beta"],"value":true}]}`)
	const path = "/api/environments/production/explain/f"

	want(t, srv, 200, "POST", path, `{"country":"PL","plan":"pro"}`)
	body := want(t, srv, 200, "POST", path, `{"country":"DE"}`)
	var got eval.Explanation
	mustNil(t, json.Unmarshal([]byte(body), &got))
	if string(got.Value) != "false" || got.Reason != "default" || !got.Enabled || len(got.Rules) != 1 {
		t.Fatalf("%s", body)
	}
	c := got.Rules[0].Conditions
	if got.Rules[0].Outcome != eval.OutcomeConditions || len(c) != 2 || c[0].Actual != "DE" || c[0].Matched || !c[1].Missing || c[1].Segment != "beta" {
		t.Fatalf("%s", body)
	}

	long := strings.Repeat("ż", 5000)
	body = want(t, srv, 200, "POST", path, fmt.Sprintf(`{"country":%q}`, long))
	mustNil(t, json.Unmarshal([]byte(body), &got))
	cond := got.Rules[0].Conditions[0]
	if text, _ := cond.Actual.(string); !cond.Truncated || len(text) > maxExplainedActual || len(body) > 2*maxExplainedActual {
		t.Fatalf("actual not shortened: %d bytes", len(body))
	}

	want(t, srv, 400, "POST", path, `[1]`)
	want(t, srv, 400, "POST", "/api/environments/production/explain/Bad", `{}`)
	want(t, srv, 404, "POST", "/api/environments/nope/explain/f", `{}`)
	want(t, srv, 404, "POST", "/api/environments/production/explain/nope", `{}`)

	for _, key := range []string{
		mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`),
		mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`),
	} {
		if code, resp := doAs(t, srv, key, "POST", path, `{}`); code != 403 || strings.Contains(resp, "rules") {
			t.Fatalf("sdk key: %d %s", code, resp)
		}
	}
	if code, _ := doAs(t, srv, "", "POST", path, `{}`); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
}

func TestExplainPrivateProject(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/hidden", `{"name":"Hidden","visibility":"private"}`)
	put(t, srv, "/api/flags/secret", `{"description":"s","project":"hidden"}`)
	viewer, userID := sessionToken(t, a, "viewer")
	const path = "/api/environments/production/explain/secret"

	code, missing := doSession(t, srv, viewer, "POST", "/api/environments/production/explain/nothing", `{}`)
	hiddenCode, hidden := doSession(t, srv, viewer, "POST", path, `{}`)
	if code != 404 || hiddenCode != 404 || strings.Contains(hidden, "hidden") || hidden != strings.ReplaceAll(missing, "nothing", "secret") {
		t.Fatalf("%d %s / %d %s", code, missing, hiddenCode, hidden)
	}
	put(t, srv, "/api/roles/qa", `{"name":"QA","type":"project","grants":[{"perm":"flag.update"}]}`)
	put(t, srv, "/api/projects/hidden/access", fmt.Sprintf(`[{"principal_type":"user","principal_id":"%d","role":"qa"}]`, userID))
	if code, body := doSession(t, srv, viewer, "POST", path, `{}`); code != 200 || !strings.Contains(body, `"reason":"disabled"`) {
		t.Fatalf("member: %d %s", code, body)
	}
}
