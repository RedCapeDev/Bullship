package server

import (
	"encoding/json"
	"testing"
)

func TestSegmentsHTTPCRUD(t *testing.T) {
	app, srv := newTestApp(t)
	_ = app
	status, body := do(t, srv, "PUT", "/api/segments/beta", `{"name":"Beta","description":"","project":"","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
	if status != 200 {
		t.Fatalf("put status = %d body=%s", status, body)
	}
	status, body = do(t, srv, "GET", "/api/segments", "")
	if status != 200 {
		t.Fatalf("list status = %d body=%s", status, body)
	}
	var segments []map[string]any
	if err := json.Unmarshal([]byte(body), &segments); err != nil {
		t.Fatal(err)
	}
	if len(segments) != 1 || segments[0]["key"] != "beta" {
		t.Fatalf("segments = %+v", segments)
	}
	status, body = do(t, srv, "DELETE", "/api/segments/beta", "")
	if status != 200 {
		t.Fatalf("delete status = %d body=%s", status, body)
	}
}
