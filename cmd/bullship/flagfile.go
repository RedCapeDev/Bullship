package main

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/store"
)

const flagFileFormat = 1

type flagFile struct {
	Format   int                    `json:"format"`
	Project  string                 `json:"project"`
	Segments map[string]fileSegment `json:"segments"`
	Flags    map[string]fileFlag    `json:"flags"`
}

type fileSegment struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Conditions  []eval.Condition `json:"conditions"`
}

type fileFlag struct {
	Description string `json:"description"`
	store.FlagDetailsPatch
	Environments map[string]fileState `json:"environments"`
}

type fileState struct {
	Enabled *bool           `json:"enabled"`
	Default json.RawMessage `json:"default"`
	Rules   []eval.Rule     `json:"rules"`
}

type serverFlag struct {
	description string
	project     string
	details     store.FlagDetails
	states      map[string]store.State
}

type serverState struct {
	flags    map[string]serverFlag
	segments map[string]store.SegmentDef
	envs     map[string]bool
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func toFileState(st store.State) fileState {
	return fileState{Enabled: &st.Enabled, Default: st.Default, Rules: st.Rules}
}

func toFileSegment(d store.SegmentDef) fileSegment {
	return fileSegment{Name: d.Name, Description: d.Description, Conditions: d.Conditions}
}

func (s fileState) normal() fileState {
	s.Rules = append([]eval.Rule{}, s.Rules...)
	for i := range s.Rules {
		if s.Rules[i].Conditions == nil {
			s.Rules[i].Conditions = []eval.Condition{}
		}
	}
	return s
}

func (s fileSegment) normal() fileSegment {
	if s.Conditions == nil {
		s.Conditions = []eval.Condition{}
	}
	return s
}

func jsonText(v any, opts ...jsontext.Options) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	text := jsontext.Value(raw)
	if err := text.Format(append(opts, jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))...); err != nil {
		return "", err
	}
	return string(text), nil
}

func canonicalJSON(v any) (string, error) {
	return jsonText(v, jsontext.ReorderRawObjects(true))
}

func exportText(f flagFile) (string, error) {
	return jsonText(f, jsontext.WithIndent("  "))
}

func readFlagFile(path string, stdin io.Reader) (flagFile, error) {
	read := func() ([]byte, error) { return os.ReadFile(path) }
	if path == "-" {
		read = func() ([]byte, error) { return io.ReadAll(stdin) }
	}
	raw, err := read()
	if err != nil {
		return flagFile{}, err
	}
	f, err := parseFlagFile(raw)
	if err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

func parseFlagFile(raw []byte) (flagFile, error) {
	var f flagFile
	if err := jsonv2.Unmarshal(raw, &f, jsonv2.RejectUnknownMembers(true)); err != nil {
		return f, err
	}
	if f.Format != flagFileFormat {
		return f, fmt.Errorf("format is %d, this version of bullship reads format %d", f.Format, flagFileFormat)
	}
	if !store.ValidKey(f.Project) {
		return f, fmt.Errorf("project key %q is not valid", f.Project)
	}
	for _, key := range sortedKeys(f.Segments) {
		if !store.ValidKey(key) {
			return f, fmt.Errorf("segment key %q is not valid", key)
		}
		if len(f.Segments[key].Conditions) == 0 {
			return f, fmt.Errorf("segment %s has no conditions", key)
		}
	}
	for _, key := range sortedKeys(f.Flags) {
		if !store.ValidKey(key) {
			return f, fmt.Errorf("flag key %q is not valid", key)
		}
		if err := f.Flags[key].Apply(store.FlagDetails{}).Validate(); err != nil {
			return f, fmt.Errorf("flag %s: %w", key, err)
		}
		for _, env := range sortedKeys(f.Flags[key].Environments) {
			if err := f.Flags[key].Environments[env].check(); err != nil {
				return f, fmt.Errorf("flag %s in %s: %w", key, env, err)
			}
		}
	}
	return f, nil
}

func checkConditions(conditions []eval.Condition) error {
	for _, c := range conditions {
		if c.Attr == "" {
			return errors.New("a condition has no attr")
		}
		if err := c.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (s fileState) check() error {
	if s.Enabled == nil {
		return errors.New("enabled is missing")
	}
	if len(s.Default) == 0 {
		return errors.New("default is missing")
	}
	return nil
}

func checkRules(rules []eval.Rule) error {
	for i, rule := range rules {
		if err := cmp.Or(checkConditions(rule.Conditions), rule.Validate()); err != nil {
			return fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	return nil
}

func readServer(ctx context.Context, client *apiClient, project string) (*serverState, error) {
	get := func(out any, path ...string) error {
		return client.call(ctx, apiRequest{method: http.MethodGet, path: append([]string{"api"}, path...)}, apiMaxAnswer, out)
	}
	var projects []store.Project
	var envs []store.Env
	var flags []struct {
		Key         string `json:"key"`
		Description string `json:"description"`
		Project     string `json:"project"`
		store.FlagDetails
		Environments map[string]json.RawMessage `json:"environments"`
	}
	var segments []struct {
		store.SegmentDef
		Conditions json.RawMessage `json:"conditions"`
	}
	if err := get(&projects, "projects"); err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(projects, func(p store.Project) bool { return p.Key == project }) {
		return nil, fmt.Errorf("the server has no project %s that this key can see", project)
	}
	if err := cmp.Or(get(&envs, "environments"), get(&flags, "flags"), get(&segments, "segments")); err != nil {
		return nil, err
	}
	s := &serverState{flags: map[string]serverFlag{}, segments: map[string]store.SegmentDef{}, envs: map[string]bool{}}
	for _, e := range envs {
		s.envs[e.Key] = true
	}
	known := jsonv2.RejectUnknownMembers(true)
	for _, d := range segments {
		def := d.SegmentDef
		if err := jsonv2.Unmarshal(d.Conditions, &def.Conditions, known); err != nil {
			return nil, fmt.Errorf("segment %s does not fit into a flag file of this version of bullship: %w", d.Key, err)
		}
		s.segments[d.Key] = def
	}
	for _, f := range flags {
		flag := serverFlag{description: f.Description, project: f.Project, details: f.FlagDetails, states: map[string]store.State{}}
		for env, raw := range f.Environments {
			var st store.State
			if err := jsonv2.Unmarshal(raw, &st, known); err != nil {
				return nil, fmt.Errorf("the state of flag %s in %s does not fit into a flag file of this version of bullship: %w", f.Key, env, err)
			}
			flag.states[env] = st
		}
		s.flags[f.Key] = flag
	}
	return s, nil
}

func (s *serverState) export(project string) flagFile {
	f := flagFile{Format: flagFileFormat, Project: project, Segments: map[string]fileSegment{}, Flags: map[string]fileFlag{}}
	for key, d := range s.segments {
		if d.Project == project {
			f.Segments[key] = toFileSegment(d).normal()
		}
	}
	for key, flag := range s.flags {
		if flag.project != project {
			continue
		}
		details := store.FlagDetailsPatch{Owner: &flag.details.Owner, Purpose: &flag.details.Purpose, RemoveBy: &flag.details.RemoveBy}
		out := fileFlag{Description: flag.description, FlagDetailsPatch: details, Environments: map[string]fileState{}}
		for env, st := range flag.states {
			out.Environments[env] = toFileState(st).normal()
		}
		f.Flags[key] = out
	}
	return f
}
