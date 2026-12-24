package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestConditionOperatorsValidateOverHTTP(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/environments/production", `{"name":"Production"}`)
	put(t, srv, "/api/flags/f", `{"description":"operators"}`)

	flagState := func(conditions string) string {
		return `{"enabled":true,"default":false,"rules":[{"conditions":[` + conditions + `],"value":true}]}`
	}
	cond := func(op string, value string) string {
		return fmt.Sprintf(`{"attr":"app","op":%q,"value":%s}`, op, value)
	}
	const url = "/api/environments/production/flags/f"

	flagCases := []struct {
		name string
		body string
		code int
	}{
		{"flag semver ok", flagState(cond("semver_gte", `"1.10"`)), 200},
		{"flag regex ok", flagState(cond("regex", `"^checkout-[0-9]+$"`)), 200},
		{"flag bad version", flagState(cond("semver_gt", `"1.01.0"`)), 400},
		{"flag version number", flagState(cond("semver_gt", `1.5`)), 400},
		{"flag bad regex", flagState(cond("regex", `"("`)), 400},
		{"flag long regex", flagState(cond("regex", `"`+strings.Repeat("a", 257)+`"`)), 400},
		{"flag old operator still ok", flagState(cond("contains", `"x"`)), 200},
	}
	for _, c := range flagCases {
		code, body := do(t, srv, "PUT", url, c.body)
		if code != c.code {
			t.Errorf("%s: status %d, want %d: %s", c.name, code, c.code, body)
		}
	}

	segmentCases := []struct {
		name string
		body string
		code int
	}{
		{"segment regex ok", `{"name":"S","conditions":[{"attr":"app","op":"regex","value":"^pro"}]}`, 200},
		{"segment bad version", `{"name":"S2","conditions":[{"attr":"app","op":"semver_lt","value":"1.-1"}]}`, 400},
		{"segment bad regex", `{"name":"S3","conditions":[{"attr":"app","op":"regex","value":"a{1001}"}]}`, 400},
		{"segment unknown operator", `{"name":"S4","conditions":[{"attr":"app","op":"startswith","value":"a"}]}`, 400},
	}
	for i, c := range segmentCases {
		code, body := do(t, srv, "PUT", fmt.Sprintf("/api/segments/seg%d", i), c.body)
		if code != c.code {
			t.Errorf("%s: status %d, want %d: %s", c.name, code, c.code, body)
		}
	}

	mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, app, srv, "admin")
	filterBody := func(filters string) string {
		return fmt.Sprintf(`{"name":"Kill checkout","endpoint":"alertmanager","enabled":true,"cooldown_seconds":0,"service_account_id":%d,
	 "filters":[%s],
	 "actions":[{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]}`, sa, filters)
	}
	filterCases := []struct {
		name string
		body string
		code int
	}{
		{"filter regex ok", filterBody(`{"attr":"status","op":"regex","value":"^fir"}`), 200},
		{"filter bad regex", filterBody(`{"attr":"status","op":"regex","value":"["}`), 400},
		{"filter bad version", filterBody(`{"attr":"commonLabels.version","op":"semver_gte","value":"v1..2"}`), 400},
		{"filter unknown operator", filterBody(`{"attr":"status","op":"startswith","value":"f"}`), 400},
		{"filter old operator ok", filterBody(`{"attr":"status","op":"eq","value":"firing"}`), 200},
	}
	for _, c := range filterCases {
		code, body := do(t, srv, "PUT", "/api/action-sets/kill-checkout", c.body)
		if code != c.code {
			t.Errorf("%s: status %d, want %d: %s", c.name, code, c.code, body)
		}
	}
}
