package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/config"
	"github.com/bullship-industries/bullship/internal/server"
	"github.com/bullship-industries/bullship/internal/store"
)

const refsToken = "bs_admin_refstoken000000000000000"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func refsCall(t *testing.T, srv *httptest.Server, method, path, body string) string {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+refsToken)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%s %s: %d %s %v", method, path, res.StatusCode, out, err)
	}
	return string(out)
}

func TestRefsEndToEnd(t *testing.T) {
	app, err := server.New(config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: refsToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		srv.Close()
		app.Close()
	})
	for _, key := range []string{"checkout", "checkout-v2", "a.b", "unused"} {
		refsCall(t, srv, "PUT", "/api/flags/"+key, `{}`)
	}

	dir, outside := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(dir, "src", "main.go"), "if on(\"checkout\") || on('checkout') {\r\n\tcheckout-v2 := `a.b`\n}\n// mycheckout checkout_x checkout. zcheckout écheckout\nflags[checkout]")
	writeFile(t, filepath.Join(outside, "out.go"), `"unused"`)
	for _, skipped := range []string{".git/x", "node_modules/x", "vendor/x", "dist/x", "sub/vendor/x"} {
		writeFile(t, filepath.Join(dir, skipped), `"unused"`)
	}
	writeFile(t, filepath.Join(dir, "binary"), "unused\x00")
	writeFile(t, filepath.Join(dir, "large"), "unused "+strings.Repeat("x", refsMaxFile))
	if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "out.go"), filepath.Join(dir, "link.go")); err != nil {
		t.Fatal(err)
	}

	run := func(key string, args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := runRefs(context.Background(), args, key, &stdout, &stderr)
		if key != "" && strings.Contains(stdout.String()+stderr.String(), key) {
			t.Fatalf("the key was printed: %s %s", stdout.String(), stderr.String())
		}
		return code, stdout.String(), stderr.String()
	}
	args := []string{"--repo", "web", "--dir", dir, "--url", srv.URL, "--branch", "main", "--commit", "abc"}

	code, stdout, stderr := run(refsToken, append(args, "--dry-run")...)
	var upload store.CodeUpload
	if err := json.Unmarshal([]byte(stdout), &upload); code != 0 || err != nil {
		t.Fatalf("dry run %d %s %s %v", code, stdout, stderr, err)
	}
	got := fmt.Sprint(upload.Flags)
	if got != "map[a.b:[{src/main.go 2}] checkout:[{src/main.go 1} {src/main.go 5}] checkout-v2:[{src/main.go 2}] unused:[]]" {
		t.Fatalf("flags %s", got)
	}
	if !strings.Contains(stderr, "read 1 files") || !strings.Contains(stderr, "skipped 1 files over 1 MiB, 1 binary files") {
		t.Fatalf("stderr %s", stderr)
	}
	if list := refsCall(t, srv, "GET", "/api/code-references", ""); list != "[]\n" {
		t.Fatalf("dry run uploaded: %s", list)
	}

	if code, stdout, stderr = run(refsToken, args...); code != 0 || !strings.Contains(stdout, "stored 4 places for 4 flags of web, 0 flags skipped") {
		t.Fatalf("upload %d %s %s", code, stdout, stderr)
	}
	if out := refsCall(t, srv, "GET", "/api/flags/checkout/code-references", ""); !strings.Contains(out, `"places":2`) || !strings.Contains(out, `"commit":"abc"`) {
		t.Fatalf("references %s", out)
	}

	for name, c := range map[string]struct {
		key  string
		args []string
		want int
	}{
		"no key":      {"", args, 2},
		"no repo":     {refsToken, []string{"--url", srv.URL}, 2},
		"bad url":     {refsToken, []string{"--repo", "web", "--url", "ftp://x"}, 2},
		"key in flag": {refsToken, []string{"--key", refsToken}, 2},
		"extra":       {refsToken, append(args, refsToken), 2},
		"help":        {"", []string{"--help"}, 0},
		"wrong key":   {"bs_admin_wrong0000000000000000000", args, 1},
		"no dir":      {refsToken, []string{"--repo", "web", "--url", srv.URL, "--dir", filepath.Join(dir, "none")}, 1},
	} {
		if code, stdout, stderr := run(c.key, c.args...); code != c.want {
			t.Errorf("%s: %d %s %s", name, code, stdout, stderr)
		}
	}
}

func TestRefsRedirects(t *testing.T) {
	hits := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		io.WriteString(w, `[]`)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	var stdout, stderr bytes.Buffer
	code := runRefs(context.Background(), []string{"--repo", "web", "--url", srv.URL, "--dir", t.TempDir()}, refsToken, &stdout, &stderr)
	if code != 1 || hits != 0 || !strings.Contains(stderr.String(), "another origin") {
		t.Fatalf("%d %d %s", code, hits, stderr.String())
	}
}

func TestRefsLimitsKeepEveryFlag(t *testing.T) {
	scan := &refsScan{places: map[string][]store.CodePlace{}}
	for i := range 1000 {
		key := fmt.Sprintf("flag-%d", i)
		for line := range 100 {
			scan.places[key] = append(scan.places[key], store.CodePlace{Path: "a.go", Line: line + 1})
		}
	}
	upload, body, omitted, err := scan.upload("", "")
	if err != nil || omitted != 0 || len(upload.Flags) != 1000 || len(body) > store.MaxCodeUploadBytes || upload.Validate() != nil {
		t.Fatal(len(upload.Flags), omitted, len(body), err, upload.Validate())
	}
	for key, places := range upload.Flags {
		if len(places) == 0 {
			t.Fatal("no place left for", key)
		}
	}
}

func TestRefsScanIsFast(t *testing.T) {
	keys := make([]string, 1000)
	for i := range keys {
		keys[i] = fmt.Sprintf("flag-%d", i)
	}
	dir := t.TempDir()
	content := strings.Repeat("some ordinary line of code with flag-7 and other words here\n", 16000)
	for i := range 20 {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%d.go", i)), content)
	}
	start := time.Now()
	scan, err := scanRefs(context.Background(), dir, keys)
	if err != nil || scan.files != 20 || len(scan.places["flag-7"]) != 100 || scan.found["flag-7"] != 320000 {
		t.Fatal(err, scan.files, scan.found["flag-7"])
	}
	t.Logf("19 MiB with 1000 keys in %s", time.Since(start))
}
