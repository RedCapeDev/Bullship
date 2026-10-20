# B3 Flag Dependencies, Naming Patterns, Link Templates Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A flag can require other flags (`requires`) and evaluates to its own default with reason `dependency:<parent>` while a requirement is unmet. Projects can enforce a key naming pattern on new flags and attach link templates. Flags can carry their own links.

**Architecture:** Dependencies are evaluated on demand inside `eval.Config.Evaluate` (package `eval`, from M2). The config already holds every flag of the environment, so parents are looked up there. `EvaluateAll` memoises parent results per call. Validation (one level, same project, delete guard) runs in memory in `Store` under the write lock. Naming and link rules live in `links.go`. One appended migration adds the columns.

**Tech Stack:** Go stdlib (`regexp`, `net/url`, `reflect`), `modernc.org/sqlite` (existing), Svelte 5 UI, plain `testing`.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B3 and §7 call 9. Contract: [milestones index](2026-10-20-milestones-index.md) "B3: produces".

**Precondition:** M1, B1, B2 and M2 have merged exactly as the index states: `eval.Config{Version, Flags map[string]Flag}` with `Evaluate`/`EvaluateAll`, `migrations`/`migrate`, `Project`, `FlagDef.Project`, `Store.List(project)`, `newTestApp`/`do`/`put`/`doAs`. This plan assumes `Store` keeps its projects in an in-memory map `s.projects map[string]Project` guarded by the same `RWMutex` as `s.defs`, and that the M2 code that builds an `eval.Flag` from a def plus env state is the single place `Store.Config` reads from. If B2/M2 named these differently, use their names.

## Global Constraints

- No new Go dependencies.
- Keys (flag, project) match `^[a-z0-9._-]{1,64}$`.
- Dependencies: one level only. A parent cannot itself have `requires`; a flag that is a parent cannot gain `requires` (400). The parent must be in the same project. Deleting a parent that still has children gives 409. A parent with no state in the environment counts as disabled.
- A requirement is met if the parent's reason is not `disabled` and, when `values` is set, the parent's value is JSON-equal to one of them. When `values` is omitted, the parent's value must also not be `false`.
- Unmet requirement: child returns its own `default` with reason `dependency:<parent>`.
- `Flag.Evaluate` (pure, no config) stays unchanged; the dependency check wraps it.
- Naming pattern: `{pattern (RE2), example, description}`; applies to *new* flag keys only; a mismatch gives 400 and the error message includes the example.
- Link templates: placeholders `{{flag}}` and `{{project}}`; URLs must be `http`/`https`.
- Write order unchanged: SQLite first, in-memory state after success. Schema change is one appended element of `migrations`; existing elements are never edited.
- Errors: plain text via `http.Error`, status only from `ErrInvalid`/`ErrNotFound`/`ErrConflict`.
- Known ceilings get a `ponytail:` comment.

## Review Focus

1. `{"a":1}` vs `{"a": 1.0}` as `values`: parent values compare as decoded JSON, not as bytes. Test in Task 1.
2. Parent missing from the config (deleted, or never had state in the env): requirement unmet, never a panic or `ok=false` for the child. Test in Task 1.
3. A project-scoped API key (M2) must still see correct dependency results; parent is in the same project so it is in the scoped config. Test in Task 2.
4. Moving a flag to another project while it has dependents or parents would break the same-project rule. Rejected with 400. Test in Task 2.
5. Existing flags that violate a naming pattern added later keep working: updating them does not re-check the key. Test in Task 3.

---

### Task 1: Dependency evaluation in `eval`, plus SDK proof

**Files:**
- Modify: `eval/eval.go` (add `Requirement`, `Flag.Requires`), `eval/config.go` (`Evaluate`, `EvaluateAll`)
- Test: `eval/config_test.go`, `sdk/go/dependencies_test.go`

**Interfaces:**
- Consumes: M2 `eval.Config`, `eval.Flag`, `Flag.Evaluate(ctx) (json.RawMessage, string)`.
- Produces:
  - `type Requirement struct { Flag string `json:"flag"`; Values []json.RawMessage `json:"values,omitempty"` }`
  - `Flag.Requires []Requirement `json:"requires,omitempty"``
  - `Config.Evaluate` and `Config.EvaluateAll` keep their M2 signatures and now resolve `Requires`.

- [ ] **Step 1: Write the failing tests** in `eval/config_test.go`

```go
func raw(s string) json.RawMessage { return json.RawMessage(s) }

func depCfg(parent Flag, req Requirement) *Config {
	parent.Key = "p"
	child := Flag{Key: "c", Enabled: true, Default: raw("false"),
		Rules:    []Rule{{Value: raw("true")}},
		Requires: []Requirement{req}}
	return &Config{Flags: map[string]Flag{"p": parent, "c": child}}
}

func TestDependencyEvaluate(t *testing.T) {
	on := Flag{Enabled: true, Default: raw("true")}
	tests := []struct {
		name   string
		cfg    *Config
		want   string
		reason string
	}{
		{"parent on, no values", depCfg(on, Requirement{Flag: "p"}), "true", "rule:0"},
		{"parent disabled", depCfg(Flag{Enabled: false, Default: raw("true")}, Requirement{Flag: "p"}), "false", "dependency:p"},
		{"parent enabled but value false", depCfg(Flag{Enabled: true, Default: raw("false")}, Requirement{Flag: "p"}), "false", "dependency:p"},
		{"values match", depCfg(Flag{Enabled: true, Default: raw(`"beta"`)}, Requirement{Flag: "p", Values: []json.RawMessage{raw(`"ga"`), raw(`"beta"`)}}), "true", "rule:0"},
		{"values miss", depCfg(Flag{Enabled: true, Default: raw(`"alpha"`)}, Requirement{Flag: "p", Values: []json.RawMessage{raw(`"ga"`)}}), "false", "dependency:p"},
		{"values explicit false is allowed", depCfg(Flag{Enabled: true, Default: raw("false")}, Requirement{Flag: "p", Values: []json.RawMessage{raw("false")}}), "true", "rule:0"},
		{"json-equal, not byte-equal", depCfg(Flag{Enabled: true, Default: raw(`{"a":1}`)}, Requirement{Flag: "p", Values: []json.RawMessage{raw(`{ "a": 1.0 }`)}}), "true", "rule:0"},
		{"parent missing", &Config{Flags: map[string]Flag{"c": {Key: "c", Enabled: true, Default: raw("false"), Requires: []Requirement{{Flag: "p"}}}}}, "false", "dependency:p"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, reason, ok := tt.cfg.Evaluate("c", nil)
			if !ok || string(v) != tt.want || reason != tt.reason {
				t.Fatalf("got %s %q %v, want %s %q true", v, reason, ok, tt.want, tt.reason)
			}
		})
	}
}

func TestDependencyOwnDisabledWins(t *testing.T) {
	c := depCfg(Flag{Enabled: false, Default: raw("true")}, Requirement{Flag: "p"})
	child := c.Flags["c"]; child.Enabled = false; c.Flags["c"] = child
	if _, reason, _ := c.Evaluate("c", nil); reason != "disabled" { t.Fatalf("reason = %q", reason) }
}

func TestDependencySecondRequirementReported(t *testing.T) {
	c := depCfg(Flag{Enabled: true, Default: raw("true")}, Requirement{Flag: "p"})
	c.Flags["q"] = Flag{Key: "q", Enabled: false, Default: raw("true")}
	child := c.Flags["c"]; child.Requires = append(child.Requires, Requirement{Flag: "q"}); c.Flags["c"] = child
	if _, reason, _ := c.Evaluate("c", nil); reason != "dependency:q" { t.Fatalf("reason = %q", reason) }
}

func TestEvaluateAllMatchesEvaluate(t *testing.T) {
	c := depCfg(Flag{Enabled: false, Default: raw("true")}, Requirement{Flag: "p"})
	all := c.EvaluateAll(nil)
	for k := range c.Flags {
		v, _, _ := c.Evaluate(k, nil)
		if string(all[k]) != string(v) { t.Fatalf("%s: all=%s single=%s", k, all[k], v) }
	}
	if string(all["c"]) != "false" { t.Fatalf("c = %s", all["c"]) }
}
```

SDK proof in `sdk/go/dependencies_test.go` (package `bullship`). Reuse the fake config server helper from M2's SDK tests if one exists; otherwise this one:

```go
func TestClientEvaluatesDependencies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stream") { http.NotFound(w, r); return } // force polling
		io.WriteString(w, `{"version":1,"flags":{
		  "p":{"key":"p","enabled":false,"default":true,"rules":[]},
		  "c":{"key":"c","enabled":true,"default":false,"rules":[{"conditions":[],"value":true}],"requires":[{"flag":"p"}]}}}`)
	}))
	defer srv.Close()
	c, err := New(context.Background(), Options{URL: srv.URL, Key: "k", Env: "production"})
	if err != nil { t.Fatal(err) }
	defer c.Close()
	v, reason, ok := c.Value("c", nil)
	if !ok || string(v) != "false" || reason != "dependency:p" { t.Fatalf("got %s %q %v", v, reason, ok) }
	if c.Bool("c", nil, true) { t.Fatal("Bool should be false while parent is disabled") }
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./eval ./sdk/go -run 'Dependency|EvaluateAll|ClientEvaluatesDependencies' -v`
Expected: FAIL to compile (`Requirement` undefined).

- [ ] **Step 3: Implement in `eval/eval.go` and `eval/config.go`**

Add `Requirement` and `Flag.Requires` exactly as in Produces. In `config.go`, `Evaluate` and `EvaluateAll` share a private `func (c *Config) evaluate(f Flag, ctx map[string]any, memo map[string]parentResult) (json.RawMessage, string)` where `type parentResult struct { value json.RawMessage; reason string }`. Algorithm: if `!f.Enabled` return `f.Evaluate(ctx)` (own disabled wins, reason `disabled`). For each requirement in order: look up the parent in `c.Flags` (absent → unmet); take `parentResult` from `memo` or compute with `parent.Evaluate(ctx)` (pure, parents never have requires, so no recursion) and store it; `met := reason != "disabled"`; if `Values` is empty also require value is not JSON `false`, else require JSON-equal to one element. First unmet returns `f.Default, "dependency:"+req.Flag`. All met → `f.Evaluate(ctx)`. JSON-equal: `json.Unmarshal` both sides into `any`, `reflect.DeepEqual`. `Evaluate(key, ctx)` passes a fresh memo; `EvaluateAll` shares one memo across all flags. Add `// ponytail: parents are evaluated without their own requires; Store validation guarantees one level.`

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./eval ./sdk/go`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add eval sdk/go/dependencies_test.go
git commit -m "feat(eval): evaluate flag dependencies with reason dependency:<parent>"
```

---

### Task 2: Storing, validating and serving dependencies

**Files:**
- Modify: `migrate.go` (append one migration), `store.go` (`FlagDef`, `FlagView`, `PutFlag`, `DeleteFlag`, `List`, config build, load), `api_flags.go` (evaluate-one handler must go through `Config.Evaluate`)
- Test: `dependencies_test.go`

**Interfaces:**
- Consumes: `eval.Requirement`, `eval.Flag.Requires` (Task 1); B2 `Store.defs`, `FlagDef.Project`; M2 `Store.Config(env, projects)`.
- Produces:
  - `FlagDef.Requires []eval.Requirement `json:"requires"`` (never nil in JSON; `[]`)
  - `FlagView.Requires []eval.Requirement `json:"requires"``
  - Migration element `migrations[n]`: `ALTER TABLE flags ADD COLUMN requires TEXT NOT NULL DEFAULT '[]'` and `ADD COLUMN links TEXT NOT NULL DEFAULT '[]'` (links is used by Task 3; adding it now keeps B3 to one migration), `ALTER TABLE projects ADD COLUMN naming TEXT` and `ADD COLUMN link_templates TEXT NOT NULL DEFAULT '[]'`.
  - private `func (s *Store) validateRequiresLocked(d FlagDef) error` (caller holds the write lock).

- [ ] **Step 1: Write the failing tests** in `dependencies_test.go`

```go
func putFlag(t *testing.T, srv *httptest.Server, key, body string) { t.Helper(); put(t, srv, "/api/flags/"+key, body) }

func TestRequiresValidation(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/other", `{"name":"Other"}`)
	putFlag(t, srv, "p", `{"description":"parent"}`)
	putFlag(t, srv, "c", `{"requires":[{"flag":"p"}]}`)
	putFlag(t, srv, "far", `{"project":"other"}`)
	putFlag(t, srv, "plain", `{}`)
	cases := []struct{ name, key, body string; want int }{
		{"unknown parent", "x1", `{"requires":[{"flag":"nope"}]}`, 400},
		{"self", "p", `{"requires":[{"flag":"p"}]}`, 400},
		{"parent is a child (two levels)", "x2", `{"requires":[{"flag":"c"}]}`, 400},
		{"flag that is a parent gains requires", "p", `{"requires":[{"flag":"plain"}]}`, 400},
		{"cross project", "x3", `{"requires":[{"flag":"far"}]}`, 400},
		{"duplicate parent", "x4", `{"requires":[{"flag":"p"},{"flag":"p"}]}`, 400},
		{"move child out of parent's project", "c", `{"project":"other","requires":[{"flag":"p"}]}`, 400},
		{"move parent away from its child", "p", `{"project":"other"}`, 400},
		{"ok: second parent", "c", `{"requires":[{"flag":"p"},{"flag":"plain"}]}`, 200},
	}
	for _, tc := range cases {
		if code, body := do(t, srv, "PUT", "/api/flags/"+tc.key, tc.body); code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, code, body, tc.want)
		}
	}
}

func TestDeleteParentConflict(t *testing.T) {
	_, srv := newTestApp(t)
	putFlag(t, srv, "p", `{}`)
	putFlag(t, srv, "c", `{"requires":[{"flag":"p"}]}`)
	if code, _ := do(t, srv, "DELETE", "/api/flags/p", ""); code != 409 { t.Fatalf("delete parent = %d", code) }
	if code, _ := do(t, srv, "DELETE", "/api/flags/c", ""); code != 200 { t.Fatalf("delete child = %d", code) }
	if code, _ := do(t, srv, "DELETE", "/api/flags/p", ""); code != 200 { t.Fatalf("delete parent after child = %d", code) }
}

func TestDependencyOverHTTP(t *testing.T) {
	_, srv := newTestApp(t)
	putFlag(t, srv, "p", `{}`)
	putFlag(t, srv, "c", `{"requires":[{"flag":"p"}]}`)
	put(t, srv, "/api/environments/production/flags/c", `{"enabled":true,"default":false,"rules":[{"conditions":[],"value":true}]}`)
	eval := func() string { _, b := do(t, srv, "POST", "/api/environments/production/evaluate/c", ""); return b }
	if b := eval(); !strings.Contains(b, `"dependency:p"`) { t.Fatalf("parent has no state: %s", b) }
	put(t, srv, "/api/environments/production/flags/p", `{"enabled":true,"default":true}`)
	if b := eval(); !strings.Contains(b, `"rule:0"`) { t.Fatalf("parent on: %s", b) }
	put(t, srv, "/api/environments/production/flags/p", `{"enabled":false,"default":true}`)
	if b := eval(); !strings.Contains(b, `"dependency:p"`) { t.Fatalf("parent off: %s", b) }
	_, all := do(t, srv, "POST", "/api/environments/production/evaluate", "")
	if !strings.Contains(all, `"c":false`) { t.Fatalf("evaluate-all: %s", all) }
}

func TestRequiresPersistAndListed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.db")
	a, srv := newTestApp(t, func(c *Config) { c.DBPath = path })
	putFlag(t, srv, "p", `{}`)
	putFlag(t, srv, "c", `{"requires":[{"flag":"p","values":[true,"beta"]}]}`)
	putFlag(t, srv, "solo", `{}`)
	_, list := do(t, srv, "GET", "/api/flags", "")
	if !strings.Contains(list, `"requires":[{"flag":"p","values":[true,"beta"]}]`) || !strings.Contains(list, `"requires":[]`) {
		t.Fatalf("list: %s", list)
	}
	a.Close()
	a2, err := newApp(a.cfg)
	if err != nil { t.Fatal(err) }
	defer a2.Close()
	for _, f := range a2.store.List("") {
		if f.Key == "c" && (len(f.Requires) != 1 || f.Requires[0].Flag != "p") { t.Fatalf("after reopen: %+v", f.Requires) }
	}
}

func TestDependencyUnderScopedKey(t *testing.T) {
	_, srv := newTestApp(t)
	putFlag(t, srv, "p", `{}`)
	putFlag(t, srv, "c", `{"requires":[{"flag":"p"}]}`)
	put(t, srv, "/api/environments/production/flags/c", `{"enabled":true,"default":false,"rules":[{"conditions":[],"value":true}]}`)
	put(t, srv, "/api/environments/production/flags/p", `{"enabled":true,"default":true}`)
	_, key := do(t, srv, "POST", "/api/api-keys", `{"name":"k","type":"server","env":"production","projects":["default"]}`)
	token := gjsonString(t, key, "token") // helper below
	code, body := doAs(t, srv, token, "GET", "/api/environments/production/config", "")
	if code != 200 || !strings.Contains(body, `"requires":[{"flag":"p"}]`) { t.Fatalf("%d %s", code, body) }
}
```

`gjsonString` is a private test helper: `json.Unmarshal` the body into `map[string]any` and return the string field (use the M2 helper for reading the created token if M2's tests already have one).

- [ ] **Step 2: Run to verify failure**

Run: `go test -race -run 'Requires|DeleteParent|DependencyOver|DependencyUnder' -v .`
Expected: FAIL (requires field ignored: 400 cases return 200, list lacks `requires`).

- [ ] **Step 3: Append the migration** in `migrate.go`: a new element at the end of `migrations` running the four `ALTER TABLE` statements from Produces.

- [ ] **Step 4: Implement in `store.go`**
  - Add `Requires []eval.Requirement` to `FlagDef` and `FlagView`; load/persist as JSON text in `flags.requires`. Normalise nil to empty slice on write and on view so JSON is `[]`.
  - `func (s *Store) validateRequiresLocked(d FlagDef) error`, called from `PutFlag` after the write lock is taken and before SQL. Each failure is `fmt.Errorf("%w: ...", ErrInvalid)`: parent key must pass `validKey`, differ from `d.Key`, appear once, exist in `s.defs`, have `Project == d.Project`, and have no `Requires`. If `len(d.Requires) > 0`, no def in `s.defs` may list `d.Key` as a parent. If the flag already exists with a different `Project`, reject when it has any parents or any children (children = defs listing it).
  - `DeleteFlag`: before SQL, under the write lock, return `fmt.Errorf("%w: required by %s", ErrConflict, strings.Join(children, ", "))` (sorted) when any def requires the key.
  - Config build (the M2 function turning a def + state into `eval.Flag`): copy `Requires`. Because `PutFlag` already rebuilds every env's config and calls `broker.PublishAll()` for description edits, no extra publish is needed; confirm `TestDependencyOverHTTP` sees changes immediately.
  - `List(project)`: fill `FlagView.Requires`.
  - `api_flags.go`: the evaluate-one handler must call `st.Config(env, nil)` then `cfg.Evaluate(key, ctx)`; if it still uses `Store.Get(...).Evaluate`, switch it. 404 when `ok` is false.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add migrate.go store.go api_flags.go dependencies_test.go
git commit -m "feat: flag dependencies stored, validated and evaluated"
```

---

### Task 3: Naming patterns and links

**Files:**
- Create: `links.go`
- Modify: `store.go` (`FlagDef.Links`, `FlagView.Links`, `PutFlag`, `List`), `projects.go` (`Project`, `PutProject`, project load/persist)
- Test: `links_test.go`

**Interfaces:**
- Consumes: B2 `Project`, `Store.PutProject`, `Store.projects`; Task 2 migration columns `flags.links`, `projects.naming`, `projects.link_templates`.
- Produces (exactly the index contract):
  - `type Link struct { Title string `json:"title"`; URL string `json:"url"` }`
  - `type NamingPattern struct { Pattern string `json:"pattern"`; Example string `json:"example"`; Description string `json:"description"` }`
  - `Project.Naming *NamingPattern `json:"naming,omitempty"``; `Project.LinkTemplates []Link `json:"link_templates"`` (never nil)
  - `FlagDef.Links []Link `json:"links"``; `FlagView.Links []Link `json:"links"`` (own links first, then resolved project templates)
  - `func resolveLinks(p Project, flagKey string, own []Link) []Link`
  - private: `func validateLinks(ls []Link, templates bool) error`, `func validateNaming(n *NamingPattern) error`, `func checkNaming(p Project, key string) error`

- [ ] **Step 1: Write the failing tests** in `links_test.go`

```go
func TestResolveLinks(t *testing.T) {
	p := Project{Key: "shop", LinkTemplates: []Link{{Title: "Docs for {{flag}}", URL: "https://wiki.example/{{project}}/{{flag}}"}}}
	got := resolveLinks(p, "new-cart", []Link{{Title: "Ticket", URL: "https://jira.example/1"}})
	want := []Link{{"Ticket", "https://jira.example/1"}, {"Docs for new-cart", "https://wiki.example/shop/new-cart"}}
	if !reflect.DeepEqual(got, want) { t.Fatalf("got %+v", got) }
	if got := resolveLinks(Project{}, "k", nil); got == nil || len(got) != 0 { t.Fatalf("want empty non-nil, got %#v", got) }
}

func TestLinkValidation(t *testing.T) {
	_, srv := newTestApp(t)
	bad := []string{
		`{"links":[{"title":"x","url":"javascript:alert(1)"}]}`,
		`{"links":[{"title":"x","url":"ftp://h/x"}]}`,
		`{"links":[{"title":"x","url":"http://"}]}`,
		`{"links":[{"title":"","url":"https://h/x"}]}`,
	}
	for _, b := range bad {
		if code, _ := do(t, srv, "PUT", "/api/flags/f", b); code != 400 { t.Errorf("%s -> %d", b, code) }
	}
	if code, _ := do(t, srv, "PUT", "/api/flags/f", `{"links":[{"title":"x","url":"HTTPS://h/x"}]}`); code != 200 { t.Fatalf("uppercase scheme: %d", code) }
	badTpl := []string{
		`{"link_templates":[{"title":"t","url":"javascript:{{flag}}"}]}`,
		`{"link_templates":[{"title":"t","url":"https://h/{{flagg}}"}]}`,
		`{"link_templates":[{"title":"t","url":"{{flag}}"}]}`,
	}
	for _, b := range badTpl {
		if code, _ := do(t, srv, "PUT", "/api/projects/default", b); code != 400 { t.Errorf("%s -> %d", b, code) }
	}
}

func TestMergedLinksInList(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/default", `{"name":"Default","link_templates":[{"title":"Wiki","url":"https://w.example/{{project}}/{{flag}}"}]}`)
	put(t, srv, "/api/flags/f", `{"links":[{"title":"Ticket","url":"https://j.example/1"}]}`)
	_, list := do(t, srv, "GET", "/api/flags?project=default", "")
	if !strings.Contains(list, `"links":[{"title":"Ticket","url":"https://j.example/1"},{"title":"Wiki","url":"https://w.example/default/f"}]`) { t.Fatalf("list: %s", list) }
}

func TestNamingPattern(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/legacy", `{}`)
	put(t, srv, "/api/projects/default", `{"name":"Default","naming":{"pattern":"[a-z]+-[0-9]+","example":"shop-12","description":"team-ticket"}}`)
	code, body := do(t, srv, "PUT", "/api/flags/Bad", `{}`)
	if code != 400 { t.Fatalf("code %d", code) }
	code, body = do(t, srv, "PUT", "/api/flags/bad", `{}`)
	if code != 400 || !strings.Contains(body, "shop-12") { t.Fatalf("new mismatching key: %d %s", code, body) }
	if code, _ := do(t, srv, "PUT", "/api/flags/shop-1x", `{}`); code != 400 { t.Fatalf("partial match must fail (anchored): %d", code) }
	put(t, srv, "/api/flags/shop-12", `{}`)
	put(t, srv, "/api/flags/legacy", `{"description":"updated"}`) // existing key: not re-checked
	_ = body
}

func TestNamingValidation(t *testing.T) {
	_, srv := newTestApp(t)
	for _, b := range []string{
		`{"naming":{"pattern":"("}}`,                                    // not RE2
		`{"naming":{"pattern":"","example":"x"}}`,                       // empty
		`{"naming":{"pattern":"[a-z]+-[0-9]+","example":"nope"}}`,       // example must match
	} {
		if code, _ := do(t, srv, "PUT", "/api/projects/default", b); code != 400 { t.Errorf("%s -> %d", b, code) }
	}
	put(t, srv, "/api/projects/default", `{"name":"Default","naming":null}`) // clears
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -race -run 'ResolveLinks|LinkValidation|MergedLinks|Naming' -v .`
Expected: FAIL to compile (`Link`, `resolveLinks` undefined).

- [ ] **Step 3: Implement `links.go`**
  - Types and `resolveLinks` per Produces: own links first (copied), then each template with `{{flag}}` and `{{project}}` replaced in both title and URL via `strings.NewReplacer`. Return an empty non-nil slice when nothing.
  - `validateLinks(ls, templates)`: title non-empty; for templates, reject any `{{...}}` other than the two placeholders (`regexp` `\{\{[^}]*\}\}`), then substitute sample values `flag`/`project`; `url.Parse` must succeed with scheme `http` or `https` (url.Parse lower-cases the scheme) and non-empty `Host`. Failures wrap `ErrInvalid`. Cap each list at 20 entries (`// ponytail: arbitrary UI-sanity cap`).
  - `validateNaming(n)`: nil is fine; pattern non-empty and `regexp.Compile("^(?:" + pattern + ")$")` succeeds; a non-empty `Example` must match.
  - `checkNaming(p, key)`: nil naming OK; else compiled regexp must match `key`, otherwise `fmt.Errorf("%w: key %q does not match naming pattern %q (example: %s)", ErrInvalid, ...)`; include `Description` when set. The pattern is anchored by wrapping, so users write `[a-z]+-[0-9]+`.
- [ ] **Step 4: Wire into store**
  - `Project` gains `Naming` and `LinkTemplates` (nil → `[]`); `PutProject` calls `validateNaming` and `validateLinks(…, true)` before SQL; persist `naming` as JSON text (`NULL` when nil) and `link_templates` as JSON text; load both on startup.
  - `FlagDef.Links` persisted in `flags.links` (nil → `[]`). `PutFlag` calls `validateLinks(d.Links, false)`, and when `d.Key` is not yet in `s.defs` calls `checkNaming(project, d.Key)` after the project lookup (unknown project stays 404). Existing keys are never re-checked.
  - `List(project)`: `FlagView.Links = resolveLinks(proj, key, def.Links)` using the in-memory project under the same read lock.
- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add links.go links_test.go store.go projects.go
git commit -m "feat: project naming patterns, link templates and flag links"
```

---

### Task 4: UI for dependencies, links, naming

**Files:**
- Create: `web/src/components/FlagMeta.svelte`
- Modify: `web/src/api.ts` (types `Requirement`, `Link`, `NamingPattern`; `Project` and `Flag` gain fields), `web/src/pages/Flags.svelte`, `web/src/pages/Projects.svelte`

**Interfaces:**
- Consumes: API fields from Tasks 2–3 (`requires`, `links`, `naming`, `link_templates`); existing `api.ts` wrappers `putFlag`/`putProject` (use their M1/B2 names) and how pages show thrown errors.
- Produces: `FlagMeta.svelte` with props `{ flag: Flag; candidates: Flag[]; onsaved: () => void }`; `candidates` are the other flags of the same project that have no `requires`.

- [ ] **Step 1: Implement**
  - `api.ts`: add the types; `putFlag` sends `description`, `project`, `requires`, `links`.
  - `FlagMeta.svelte`: "Requires" list (select a parent from `candidates`, optional `values` text input holding comma-separated JSON literals such as `"beta", true`, parsed with `JSON.parse('[' + text + ']')`; a parse error shows inline and blocks save), "Links" list (title + URL rows, add/remove), Save button calling `putFlag`; server error text is shown beside Save.
  - `Flags.svelte`: each row gets a "Details" toggle that renders `FlagMeta`; show a `requires: p` chip next to the key; links render as anchors with `rel="noopener noreferrer" target="_blank"`. The create-flag form shows the selected project's naming `example` as the key input placeholder and `description` as hint.
  - `Projects.svelte`: edit form gains Naming (pattern, example, description; empty pattern clears) and Link templates (title + URL rows with the hint "use {{flag}} and {{project}}").
- [ ] **Step 2: Gates**

Run: `cd web && npm run check && npm run build`
Expected: no errors, build succeeds.

- [ ] **Step 3: Manual smoke** — `go run .`, open the served UI:
  1. Projects: edit `default`, naming pattern `[a-z]+-[0-9]+`, example `shop-12`; add a link template `Wiki` → `https://wiki.example/{{project}}/{{flag}}`; save. Reload: values persist. Pattern `(` shows the server error.
  2. Flags: create `bad` → error mentions `shop-12`; create `shop-1` and `shop-2` OK.
  3. Open Details on `shop-2`: add requirement `shop-1`, values `true`, add link `Ticket`; save. Row shows `requires: shop-1` chip; links show `Ticket` then `Wiki` with URL `https://wiki.example/default/shop-2`.
  4. `shop-1`'s Details: `shop-2` is not offered as a parent (it has `requires`). Deleting `shop-1` shows the 409 message.
  5. `curl -s -XPOST localhost:8080/api/environments/production/evaluate/shop-2 -H "Authorization: Bearer $BULLSHIP_ADMIN_TOKEN"` returns `dependency:shop-1` while `shop-1` is off in production.

- [ ] **Step 4: Commit**

```bash
git add web
git commit -m "feat(ui): flag dependencies, links and project naming editors"
```

---

### Task 5: Docs and spec status

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md`

- [ ] **Step 1: Update `docs/arc42.md`**: §5.2 add `links.go` (naming patterns + link resolution) and note `eval` handles `Requires`; §5.3 add the dependency rules (met/unmet, reason `dependency:<parent>`, own `disabled` wins, one level, same project); §6 add a short "Evaluate with dependencies" runtime step (parent resolved from the same `eval.Config`, memoised in `EvaluateAll`); §8 crosscutting: naming applies to new keys only, anchored RE2, links http/https only; §9 add ADR rows "Dependencies evaluated inside eval.Config, validated in Store under write lock (no SQLite FKs)" and "Naming pattern applies to new keys only"; §11 note the `ponytail:` one-level limit; §12 glossary: *dependency*, *naming pattern*, *link template*.
- [ ] **Step 2: Flip the spec**: change the heading `### B3: Flag dependencies, naming patterns, link templates` to append ` *(implemented)*`.
- [ ] **Step 3: Gates**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add docs
git commit -m "docs: arc42 and spec status for B3"
```

## Contract deviations

- `NamingPattern` gains JSON tags: `Pattern string `json:"pattern"``, `Example string `json:"example"``, `Description string `json:"description"``. The index lists the struct without tags, but the spec's wire format is lowercase.
- `FlagDef.Requires`, `FlagDef.Links`, `FlagView.Requires`, `FlagView.Links` carry the JSON tags `requires`/`links` and are never `null` (empty slice). The index leaves tags unstated.
- Behaviour pinned that the index leaves open: a child's own `disabled` wins over `dependency:<parent>`; `resolveLinks` returns own links first, then resolved templates; the naming pattern is anchored (`^(?:pattern)$`).
