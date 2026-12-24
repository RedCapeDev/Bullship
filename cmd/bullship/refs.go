package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bullship-industries/bullship/internal/store"
)

const (
	refsTimeout     = 30 * time.Second
	refsMaxFile     = 1 << 20
	refsMaxFlagList = 64 << 20
	refsMaxAnswer   = 64 << 10
	refsUsage       = "usage: bullship refs --repo <name> --url <server> [--dir <path>] [--branch <name>] [--commit <id>] [--dry-run]\nThe API key is read from BULLSHIP_API_KEY."
)

var refsSkippedDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true, "dist": true}

type refsScan struct {
	places     map[string][]store.CodePlace
	found      map[string]int
	files      int
	badPaths   int
	largeFiles int
	binary     int
}

func isKeyRune(r rune) bool {
	return r == '_' || r == '-' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func (s *refsScan) add(path string, content []byte) {
	line, start := 1, -1
	seen := map[string]int{}
	for i := 0; i <= len(content); {
		r, size := rune('\n'), 1
		if i < len(content) {
			r, size = utf8.DecodeRune(content[i:])
		}
		if isKeyRune(r) {
			if start < 0 {
				start = i
			}
		} else {
			if start >= 0 {
				if places, ok := s.places[string(content[start:i])]; ok {
					key := string(content[start:i])
					if seen[key] != line {
						seen[key] = line
						s.found[key]++
						if len(places) < store.MaxCodePlaces {
							s.places[key] = append(places, store.CodePlace{Path: path, Line: line})
						}
					}
				}
				start = -1
			}
			if r == '\n' {
				line++
			}
		}
		i += size
	}
}

func scanRefs(ctx context.Context, dir string, keys []string) (*refsScan, error) {
	s := &refsScan{places: make(map[string][]store.CodePlace, len(keys)), found: map[string]int{}}
	for _, key := range keys {
		s.places[key] = []store.CodePlace{}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if !utf8.ValidString(path) {
				s.badPaths++
				return fs.SkipDir
			}
			if path != "." && refsSkippedDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			return err
		}
		defer f.Close()
		content, err := io.ReadAll(io.LimitReader(f, refsMaxFile+1))
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		switch {
		case len(content) > refsMaxFile:
			s.largeFiles++
		case bytes.IndexByte(content, 0) >= 0:
			s.binary++
		case !store.ValidCodePath(path):
			s.badPaths++
		default:
			s.files++
			s.add(path, content)
		}
		return nil
	})
	return s, err
}

func (s *refsScan) upload(branch, commit string) (store.CodeUpload, []byte, int, error) {
	keys := make([]string, 0, len(s.places))
	for key := range s.places {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for limit := store.MaxCodePlaces; ; limit = limit * 3 / 4 {
		u := store.CodeUpload{Branch: branch, Commit: commit, Flags: make(map[string][]store.CodePlace, len(keys))}
		total, omitted := 0, 0
		for _, key := range keys {
			places := s.places[key]
			places = places[:min(len(places), max(limit, 1))]
			if len(u.Flags) >= store.MaxCodeFlags || total+len(places) > store.MaxCodeUpload {
				omitted++
				continue
			}
			total += len(places)
			u.Flags[key] = places
		}
		body, err := json.Marshal(u)
		if err != nil {
			return u, nil, 0, err
		}
		if omitted == 0 && len(body) <= store.MaxCodeUploadBytes {
			return u, body, 0, nil
		}
		if limit <= 1 {
			if len(body) > store.MaxCodeUploadBytes {
				return u, nil, 0, errors.New("the result is larger than the server accepts; scan a smaller directory")
			}
			return u, body, omitted, nil
		}
	}
}

type refsClient struct {
	base *url.URL
	key  string
	http *http.Client
}

func newRefsClient(raw, key string) (*refsClient, error) {
	base, err := url.Parse(raw)
	if err != nil || base.Scheme != "http" && base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("--url must be an http or https URL without user, query or fragment")
	}
	return &refsClient{base: base, key: key, http: &http.Client{
		Timeout: refsTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			switch {
			case req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host:
				return errors.New("redirect to another origin refused")
			case req.Method != via[0].Method:
				return errors.New("redirect that changes the method refused")
			case len(via) >= 5:
				return errors.New("too many redirects")
			}
			return nil
		},
	}}, nil
}

func (c *refsClient) call(ctx context.Context, method string, body []byte, limit int64, out any, path ...string) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base.JoinPath(path...).String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s %s: %s: %s", method, req.URL.Path, res.Status, strings.TrimSpace(string(text)))
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(out); err != nil {
		return fmt.Errorf("%s %s: read the answer: %w", method, req.URL.Path, err)
	}
	return nil
}

func refsCommand(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return runRefs(ctx, args, os.Getenv("BULLSHIP_API_KEY"), os.Stdout, os.Stderr)
}

func runRefs(ctx context.Context, args []string, key string, stdout, stderr io.Writer) int {
	key = strings.TrimSpace(key)
	say := func(w io.Writer, format string, a ...any) {
		text := fmt.Sprintf(format, a...)
		if key != "" {
			text = strings.ReplaceAll(text, key, "[key]")
		}
		fmt.Fprintln(w, text)
	}
	flags := flag.NewFlagSet("refs", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repo := flags.String("repo", "", "")
	dir := flags.String("dir", ".", "")
	server := flags.String("url", "", "")
	branch := flags.String("branch", "", "")
	commit := flags.String("commit", "", "")
	dryRun := flags.Bool("dry-run", false, "")
	usage := func(problem string) int {
		say(stderr, "refs: %s\n%s", problem, refsUsage)
		return 2
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			say(stdout, "%s", refsUsage)
			return 0
		}
		return usage("unknown or incomplete argument")
	}
	switch {
	case flags.NArg() > 0:
		return usage("unexpected argument")
	case !store.ValidKey(*repo) || *repo == "." || *repo == "..":
		return usage("--repo needs 1 to 64 characters from a-z, 0-9, \".\", \"_\" and \"-\"")
	case key == "":
		return usage("BULLSHIP_API_KEY is not set")
	}
	if err := (store.CodeUpload{Branch: *branch, Commit: *commit}).Validate(); err != nil {
		return usage(err.Error())
	}
	client, err := newRefsClient(*server, key)
	if err != nil {
		return usage(err.Error())
	}
	fail := func(err error) int {
		say(stderr, "refs: %v", err)
		return 1
	}
	var list []struct {
		Key string `json:"key"`
	}
	if err := client.call(ctx, http.MethodGet, nil, refsMaxFlagList, &list, "api", "flags"); err != nil {
		return fail(err)
	}
	keys := make([]string, len(list))
	for i, f := range list {
		keys[i] = f.Key
	}
	scan, err := scanRefs(ctx, *dir, keys)
	if err != nil {
		return fail(err)
	}
	upload, body, omitted, err := scan.upload(*branch, *commit)
	if err != nil {
		return fail(err)
	}
	places, total := 0, 0
	for _, found := range scan.found {
		total += found
	}
	for _, p := range upload.Flags {
		places += len(p)
	}
	say(stderr, "refs: read %d files, searched %d flags, found %d places for %d flags", scan.files, len(keys), total, len(scan.found))
	if scan.largeFiles+scan.binary+scan.badPaths > 0 {
		say(stderr, "refs: skipped %d files over 1 MiB, %d binary files and %d files with an unusable path", scan.largeFiles, scan.binary, scan.badPaths)
	}
	if places < total {
		say(stderr, "refs: the limits keep %d of %d places", places, total)
	}
	if omitted > 0 {
		say(stderr, "refs: %d flags did not fit and are not part of this scan", omitted)
	}
	if *dryRun {
		var out bytes.Buffer
		if err := json.Indent(&out, body, "", "  "); err != nil {
			return fail(err)
		}
		say(stdout, "%s", out.String())
		return 0
	}
	var answer struct {
		Flags   int `json:"flags"`
		Places  int `json:"places"`
		Skipped int `json:"skipped"`
	}
	if err := client.call(ctx, http.MethodPut, body, refsMaxAnswer, &answer, "api", "code-references", *repo); err != nil {
		return fail(err)
	}
	say(stdout, "refs: stored %d places for %d flags of %s, %d flags skipped", answer.Places, answer.Flags, *repo, answer.Skipped)
	return 0
}
