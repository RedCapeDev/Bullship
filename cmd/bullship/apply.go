package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/store"
)

const (
	exitDifferent     = 3
	maxRequestChanges = 100
	maxRequestBytes   = 900 << 10
	flagFileUsage     = `usage: bullship export --url <server> --project <key>
       bullship diff --url <server> --file <path | ->
       bullship apply --url <server> --file <path | ->
The API key is read from BULLSHIP_API_KEY.`
)

type stateChange struct {
	flag, env     string
	before, after string
	state         store.State
	body          json.RawMessage
	version       int64
}

type projectWrite struct {
	Description string `json:"description"`
	Project     string `json:"project"`
	Move        bool   `json:"move"`
}

type flagWrite struct {
	key string
	projectWrite
	store.FlagDetailsPatch
}

type segmentWrite struct {
	projectWrite
	Name       string           `json:"name"`
	Conditions []eval.Condition `json:"conditions"`
}

type flagPlan struct {
	project           string
	segments          []store.SegmentDef
	changedConditions []string
	flags             []flagWrite
	states            []stateChange
	protected         map[string]bool
	lines             []string
	unmanaged         []string
}

type changeBatch struct {
	env     string
	changes []stateChange
}

func makePlan(f flagFile, s *serverState) (*flagPlan, error) {
	p := &flagPlan{project: f.Project, protected: map[string]bool{}}
	for _, key := range sortedKeys(f.Segments) {
		if err := p.addSegment(key, f.Segments[key], s); err != nil {
			return nil, err
		}
	}
	for _, key := range sortedKeys(f.Flags) {
		if err := p.addFlag(key, f, s); err != nil {
			return nil, err
		}
	}
	for _, key := range sortedKeys(s.segments) {
		if _, ok := f.Segments[key]; !ok && s.segments[key].Project == f.Project {
			p.unmanaged = append(p.unmanaged, "segment "+key)
		}
	}
	for _, key := range sortedKeys(s.flags) {
		if s.flags[key].project != f.Project {
			continue
		}
		wanted, ok := f.Flags[key]
		if !ok {
			p.unmanaged = append(p.unmanaged, "flag "+key)
			continue
		}
		for _, env := range sortedKeys(s.flags[key].states) {
			if _, ok := wanted.Environments[env]; !ok {
				p.unmanaged = append(p.unmanaged, fmt.Sprintf("flag %s in %s", key, env))
			}
		}
	}
	return p, nil
}

func (p *flagPlan) addSegment(key string, wanted fileSegment, s *serverState) error {
	current, exists := s.segments[key]
	if exists && current.Project != p.project {
		return fmt.Errorf("segment %s belongs to %s, not to project %s", key, cmp.Or(current.Project, "all projects"), p.project)
	}
	after, err := canonicalJSON(wanted.normal())
	if err != nil {
		return err
	}
	before := ""
	if exists {
		if before, err = canonicalJSON(toFileSegment(current).normal()); err != nil {
			return err
		}
	}
	if before == after {
		return nil
	}
	if err := eval.CheckNewConditions(wanted.Conditions, current.Conditions); err != nil {
		return fmt.Errorf("segment %s: %w", key, err)
	}
	if exists && !reflect.DeepEqual(current.Conditions, wanted.Conditions) {
		p.changedConditions = append(p.changedConditions, key)
	}
	p.segments = append(p.segments, store.SegmentDef{Key: key, Name: wanted.Name, Description: wanted.Description, Project: p.project, Conditions: wanted.Conditions})
	p.show("segment "+key, before, after)
	return nil
}

func (p *flagPlan) addFlag(key string, f flagFile, s *serverState) error {
	wanted := f.Flags[key]
	current, exists := s.flags[key]
	if exists && current.project != p.project {
		return fmt.Errorf("flag %s belongs to project %s, not to %s", key, current.project, p.project)
	}
	before, after := flagTexts(current, wanted)
	if !exists {
		before = ""
	}
	if before != after {
		p.flags = append(p.flags, flagWrite{key, projectWrite{wanted.Description, p.project, false}, wanted.FlagDetailsPatch})
		p.show("flag "+key, before, after)
	}
	for _, env := range sortedKeys(wanted.Environments) {
		if !s.envs[env] {
			return fmt.Errorf("flag %s: the server has no environment %s", key, env)
		}
		state := wanted.Environments[env].normal()
		change := stateChange{flag: key, env: env, state: store.State{Enabled: *state.Enabled, Default: state.Default, Rules: state.Rules}}
		var err error
		if change.after, err = canonicalJSON(state); err != nil {
			return err
		}
		st, ok := current.states[env]
		if !ok {
			st = store.State{Default: json.RawMessage("false")}
		}
		change.version = st.Version
		if change.before, err = canonicalJSON(toFileState(st).normal()); err != nil {
			return err
		}
		if change.before == change.after {
			continue
		}
		if err := cmp.Or(checkRules(state.Rules, st.Rules), checkSegments(state.Rules, f, s)); err != nil {
			return fmt.Errorf("flag %s in %s: %w", key, env, err)
		}
		if change.body, err = json.Marshal(change.state); err != nil {
			return err
		}
		p.states = append(p.states, change)
		p.show(fmt.Sprintf("flag %s in %s", key, env), change.before, change.after)
	}
	return nil
}

func flagTexts(current serverFlag, wanted fileFlag) (before, after string) {
	before, after = fmt.Sprintf("%q", current.description), fmt.Sprintf("%q", wanted.Description)
	details := wanted.Apply(current.details)
	for _, field := range []struct{ name, before, after string }{
		{"owner", current.details.Owner, details.Owner},
		{"purpose", current.details.Purpose, details.Purpose},
		{"remove_by", current.details.RemoveBy, details.RemoveBy},
	} {
		if field.before != field.after {
			before += fmt.Sprintf(", %s %q", field.name, field.before)
			after += fmt.Sprintf(", %s %q", field.name, field.after)
		}
	}
	return before, after
}

func checkSegments(rules []eval.Rule, f flagFile, s *serverState) error {
	for _, rule := range rules {
		for _, key := range rule.Segments {
			_, inFile := f.Segments[key]
			d, onServer := s.segments[key]
			if !inFile && (!onServer || d.Project != "" && d.Project != f.Project) {
				return fmt.Errorf("segment %s is neither in the file nor usable in project %s", key, f.Project)
			}
		}
	}
	return nil
}

func (p *flagPlan) show(name, before, after string) {
	if before == "" {
		p.lines = append(p.lines, "add "+name, "  + "+after)
		return
	}
	p.lines = append(p.lines, "change "+name, "  - "+before, "  + "+after)
}

func (p *flagPlan) empty() bool {
	return len(p.segments)+len(p.flags)+len(p.states) == 0
}

func (p *flagPlan) readProtection(ctx context.Context, client *apiClient, env string) error {
	if _, known := p.protected[env]; known {
		return nil
	}
	var settings store.CRSettings
	if err := client.call(ctx, apiRequest{method: http.MethodGet, path: []string{"api", "projects", p.project, "environments", env, "change-requests"}}, apiMaxAnswer, &settings); err != nil {
		return err
	}
	p.protected[env] = settings.Enabled
	return nil
}

func (p *flagPlan) readStateProtection(ctx context.Context, client *apiClient) error {
	for _, change := range p.states {
		if err := p.readProtection(ctx, client, change.env); err != nil {
			return err
		}
	}
	for _, env := range sortedKeys(p.protected) {
		if p.protected[env] {
			p.lines = append(p.lines, env+" needs an approved change request")
		}
	}
	return nil
}

func (p *flagPlan) checkReleases(ctx context.Context, client *apiClient) error {
	for _, change := range p.states {
		var plan struct {
			State string `json:"state"`
		}
		err := client.call(ctx, apiRequest{method: http.MethodGet, path: []string{"api", "environments", change.env, "flags", change.flag, "release"}}, apiMaxAnswer, &plan)
		var answer *apiError
		if errors.As(err, &answer) && answer.status == http.StatusNotFound {
			continue
		}
		if err != nil {
			return err
		}
		if slices.Contains([]string{"active", "paused", "awaiting_approval"}, plan.State) {
			return fmt.Errorf("flag %s in %s has a release plan in state %s; finish or stop it first", change.flag, change.env, plan.State)
		}
	}
	return nil
}

func (p *flagPlan) checkSegmentUse(ctx context.Context, client *apiClient, requests []store.ChangeRequest) error {
	for _, key := range p.changedConditions {
		for _, cr := range requests {
			if usesSegment(cr, key) {
				return fmt.Errorf("change request %d for %s uses segment %s; apply or cancel it first", cr.ID, cr.Env, key)
			}
		}
		var uses []store.SegmentUse
		if err := client.call(ctx, apiRequest{method: http.MethodGet, path: []string{"api", "segments", key, "usage"}}, apiMaxAnswer, &uses); err != nil {
			return err
		}
		for _, use := range uses {
			if err := p.readProtection(ctx, client, use.Env); err != nil {
				return err
			}
			if p.protected[use.Env] {
				return fmt.Errorf("segment %s is used by flag %s in %s, which requires change requests; create a new segment and switch the flag to it", key, use.Flag, use.Env)
			}
		}
	}
	return nil
}

func usesSegment(cr store.ChangeRequest, key string) bool {
	return slices.ContainsFunc(cr.Changes, func(c store.Change) bool {
		return c.Payload != nil && slices.ContainsFunc(c.Payload.Rules, func(r eval.Rule) bool { return slices.Contains(r.Segments, key) })
	})
}

func (p *flagPlan) openRequests(ctx context.Context, client *apiClient) ([]store.ChangeRequest, error) {
	var requests []store.ChangeRequest
	err := client.call(ctx, apiRequest{method: http.MethodGet, path: []string{"api", "change-requests"}, query: url.Values{"project": {p.project}}}, apiMaxAnswer, &requests)
	return slices.DeleteFunc(requests, func(cr store.ChangeRequest) bool {
		return !slices.Contains([]string{"draft", "in_review", "approved", "scheduled"}, cr.State)
	}), err
}

func (p *flagPlan) splitProtected(requests []store.ChangeRequest) (batches []changeBatch, waiting []int64, err error) {
	byEnv := map[string][]stateChange{}
	for _, change := range p.states {
		if !p.protected[change.env] {
			continue
		}
		id, err := findRequest(requests, change)
		if err != nil {
			return nil, nil, err
		}
		if id == 0 {
			byEnv[change.env] = append(byEnv[change.env], change)
		} else if !slices.Contains(waiting, id) {
			waiting = append(waiting, id)
		}
	}
	for _, env := range sortedKeys(byEnv) {
		size, batch := 0, changeBatch{env: env}
		for _, change := range byEnv[env] {
			if len(batch.changes) == maxRequestChanges || size > 0 && size+len(change.body) > maxRequestBytes {
				batches = append(batches, batch)
				size, batch = 0, changeBatch{env: env}
			}
			batch.changes = append(batch.changes, change)
			size += len(change.body)
		}
		batches = append(batches, batch)
	}
	return batches, waiting, nil
}

func findRequest(requests []store.ChangeRequest, change stateChange) (int64, error) {
	for _, cr := range requests {
		i := slices.IndexFunc(cr.Changes, func(c store.Change) bool { return cr.Env == change.env && c.Flag == change.flag })
		if i < 0 {
			continue
		}
		requested := cr.Changes[i]
		if cr.State != "draft" && requested.Payload != nil && requested.BaseVersion == change.version {
			payload, err := canonicalJSON(toFileState(*requested.Payload).normal())
			if err != nil {
				return 0, err
			}
			if payload == change.after {
				return cr.ID, nil
			}
		}
		return 0, fmt.Errorf("change request %d is open for flag %s in %s; apply or cancel it first", cr.ID, change.flag, change.env)
	}
	return 0, nil
}

func put(ctx context.Context, client *apiClient, body any, ifMatch string, path ...string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return client.call(ctx, apiRequest{method: http.MethodPut, path: path, body: raw, ifMatch: ifMatch}, apiMaxAnswer, &json.RawMessage{})
}

func (p *flagPlan) write(ctx context.Context, client *apiClient, batches []changeBatch, waiting []int64, done func(string, ...any)) error {
	for _, d := range p.segments {
		if err := put(ctx, client, segmentWrite{projectWrite{d.Description, d.Project, false}, d.Name, d.Conditions}, "", "api", "segments", d.Key); err != nil {
			return err
		}
		done("wrote segment %s", d.Key)
	}
	for _, d := range p.flags {
		if err := put(ctx, client, d, "", "api", "flags", d.key); err != nil {
			return err
		}
		done("wrote flag %s", d.key)
	}
	for _, c := range p.states {
		if p.protected[c.env] {
			continue
		}
		if err := put(ctx, client, c.body, fmt.Sprintf(`"%d"`, c.version), "api", "environments", c.env, "flags", c.flag); err != nil {
			return err
		}
		done("wrote flag %s in %s", c.flag, c.env)
	}
	for _, id := range waiting {
		done("change request %d already holds changes of this file", id)
	}
	for _, b := range batches {
		request := store.ChangeRequest{Project: p.project, Env: b.env, State: "in_review", Title: "Apply flag file of " + p.project}
		for _, c := range b.changes {
			request.Changes = append(request.Changes, store.Change{Op: "set_state", Flag: c.flag, Payload: &c.state, ExpectedVersion: &c.version})
		}
		body, err := json.Marshal(request)
		if err != nil {
			return err
		}
		var created store.ChangeRequest
		if err := client.call(ctx, apiRequest{method: http.MethodPost, path: []string{"api", "change-requests"}, body: body}, apiMaxAnswer, &created); err != nil {
			return err
		}
		done("opened change request %d for %s with %d changes", created.ID, b.env, len(b.changes))
	}
	return nil
}

func flagFileCommand(name string, args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return runFlagFile(ctx, name, args, os.Getenv("BULLSHIP_API_KEY"), os.Stdin, os.Stdout, os.Stderr)
}

func runFlagFile(ctx context.Context, name string, args []string, key string, stdin io.Reader, stdout, stderr io.Writer) int {
	key = strings.TrimSpace(key)
	say := printer(key)
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("url", "", "")
	var project, file string
	if name == "export" {
		flags.StringVar(&project, "project", "", "")
	} else {
		flags.StringVar(&file, "file", "", "")
	}
	usage := func(problem string) int {
		say(stderr, "%s: %s\n%s", name, problem, flagFileUsage)
		return 2
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			say(stdout, "%s", flagFileUsage)
			return 0
		}
		return usage("unknown or incomplete argument")
	}
	switch {
	case flags.NArg() > 0:
		return usage("unexpected argument")
	case name == "export" && !store.ValidKey(project):
		return usage("--project needs a project key")
	case name != "export" && file == "":
		return usage("--file is required")
	case key == "":
		return usage("BULLSHIP_API_KEY is not set")
	}
	client, err := newAPIClient(*server, key)
	if err != nil {
		return usage(err.Error())
	}
	fail := func(err error) int {
		say(stderr, "%s: %v", name, err)
		return 1
	}
	if name == "export" {
		s, err := readServer(ctx, client, project)
		if err != nil {
			return fail(err)
		}
		text, err := exportText(s.export(project))
		if err != nil {
			return fail(err)
		}
		if strings.Contains(text, key) {
			return fail(errors.New("the project contains the API key as text; remove it there and revoke the key"))
		}
		say(stdout, "%s", text)
		return 0
	}
	f, err := readFlagFile(file, stdin)
	if err != nil {
		return fail(err)
	}
	s, err := readServer(ctx, client, f.Project)
	if err != nil {
		return fail(err)
	}
	plan, err := makePlan(f, s)
	if err != nil {
		return fail(err)
	}
	if err := plan.readStateProtection(ctx, client); err != nil {
		return fail(err)
	}
	for _, line := range plan.lines {
		say(stdout, "%s", line)
	}
	for _, object := range plan.unmanaged {
		say(stderr, "%s: %s is not in the file and stays as it is", name, object)
	}
	if plan.empty() {
		say(stdout, "no differences")
		return 0
	}
	if name == "diff" {
		return exitDifferent
	}
	if err := plan.checkReleases(ctx, client); err != nil {
		return fail(err)
	}
	requests, err := plan.openRequests(ctx, client)
	if err != nil {
		return fail(err)
	}
	if err := plan.checkSegmentUse(ctx, client, requests); err != nil {
		return fail(err)
	}
	batches, waiting, err := plan.splitProtected(requests)
	if err != nil {
		return fail(err)
	}
	if err := plan.write(ctx, client, batches, waiting, func(format string, a ...any) { say(stdout, format, a...) }); err != nil {
		say(stderr, "apply: %v\napply: stopped. The lines above that start with \"wrote\" or \"opened\" are done. Run the command again to continue.", err)
		return 1
	}
	if len(batches)+len(waiting) > 0 {
		return exitDifferent
	}
	return 0
}
