package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxCodeRepos       = 100
	MaxCodePlaces      = 100
	MaxCodeUpload      = 20_000
	MaxCodeFlags       = 20_000
	MaxCodeLabel       = 200
	MaxCodePath        = 500
	MaxCodeUploadBytes = 8 << 20
	maxCodeLine        = 1<<31 - 1
)

type CodePlace struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

type CodeUpload struct {
	Branch string                 `json:"branch"`
	Commit string                 `json:"commit"`
	Flags  map[string][]CodePlace `json:"flags"`
}

type CodeScan struct {
	Repo      string    `json:"repo"`
	Branch    string    `json:"branch"`
	Commit    string    `json:"commit"`
	ScannedAt time.Time `json:"scanned_at"`
}

type CodeRepo struct {
	CodeScan
	Places int `json:"places"`
}

type CodeFlagRepo struct {
	CodeScan
	Places []CodePlace `json:"places"`
}

func ValidCodePath(p string) bool {
	if p == "" || len(p) > MaxCodePath || !utf8.ValidString(p) || p == "." || path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return false
	}
	return !strings.ContainsFunc(p, unicode.IsControl)
}

func validCodeLabel(s string) bool {
	return len(s) <= MaxCodeLabel && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func (u CodeUpload) Validate() error {
	if !validCodeLabel(u.Branch) || !validCodeLabel(u.Commit) {
		return fmt.Errorf("%w: branch and commit are at most %d bytes without control characters", ErrInvalid, MaxCodeLabel)
	}
	if len(u.Flags) > MaxCodeFlags {
		return fmt.Errorf("%w: more than %d flags", ErrInvalid, MaxCodeFlags)
	}
	total := 0
	for _, places := range u.Flags {
		if len(places) > MaxCodePlaces {
			return fmt.Errorf("%w: more than %d places for one flag", ErrInvalid, MaxCodePlaces)
		}
		total += len(places)
		for _, p := range places {
			if !ValidCodePath(p.Path) || p.Line < 1 || p.Line > maxCodeLine {
				return fmt.Errorf("%w: a place needs a relative path of at most %d bytes without \"..\" and a line from 1", ErrInvalid, MaxCodePath)
			}
		}
	}
	if total > MaxCodeUpload {
		return fmt.Errorf("%w: more than %d places", ErrInvalid, MaxCodeUpload)
	}
	return nil
}

type CodeCounts struct {
	Repo   string `json:"repo"`
	Flags  int    `json:"flags"`
	Places int    `json:"places"`
}

func codeRepoFlags(ctx context.Context, tx *sql.Tx, repo string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT flag FROM code_repo_flags WHERE repo=?`, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var flag string
		if err := rows.Scan(&flag); err != nil {
			return nil, err
		}
		out = append(out, flag)
	}
	return out, rows.Err()
}

func codeRepoExists(ctx context.Context, tx *sql.Tx, repo string) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM code_repos WHERE name=?`, repo).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func deleteCodeRows(ctx context.Context, tx *sql.Tx, repo string, flags []string) (int, error) {
	removed := 0
	for _, flag := range flags {
		res, err := tx.ExecContext(ctx, `DELETE FROM code_refs WHERE repo=? AND flag=?`, repo, flag)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		removed += int(n)
		if _, err := tx.ExecContext(ctx, `DELETE FROM code_repo_flags WHERE repo=? AND flag=?`, repo, flag); err != nil {
			return 0, err
		}
	}
	return removed, nil
}

func deleteCodeRefsOfFlag(ctx context.Context, tx *sql.Tx, flag string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM code_refs WHERE flag=?`, flag); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM code_repo_flags WHERE flag=?`, flag)
	return err
}

func (s *Store) ReplaceCodeRefsTx(ctx context.Context, tx *sql.Tx, repo string, upload CodeUpload, writable func(flag string) bool, now time.Time) (CodeCounts, error) {
	out := CodeCounts{Repo: repo}
	exists, err := codeRepoExists(ctx, tx, repo)
	if err != nil {
		return out, err
	}
	if !exists {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM code_repos`).Scan(&n); err != nil {
			return out, err
		}
		if n >= MaxCodeRepos {
			return out, fmt.Errorf("%w: at most %d repositories", ErrConflict, MaxCodeRepos)
		}
	}
	old, err := codeRepoFlags(ctx, tx, repo)
	if err != nil {
		return out, err
	}
	old = slices.DeleteFunc(old, func(flag string) bool { return !writable(flag) })
	if _, err := deleteCodeRows(ctx, tx, repo, old); err != nil {
		return out, err
	}
	at := now.UnixMilli()
	if _, err := tx.ExecContext(ctx, `INSERT INTO code_repos(name,branch,commit_id,scanned_at) VALUES(?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET branch=excluded.branch, commit_id=excluded.commit_id, scanned_at=excluded.scanned_at`,
		repo, upload.Branch, upload.Commit, at); err != nil {
		return out, err
	}
	covered, err := tx.PrepareContext(ctx, `INSERT INTO code_repo_flags(repo,flag,branch,commit_id,scanned_at) VALUES(?,?,?,?,?)`)
	if err != nil {
		return out, err
	}
	defer covered.Close()
	place, err := tx.PrepareContext(ctx, `INSERT INTO code_refs(repo,flag,path,line) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return out, err
	}
	defer place.Close()
	for flag, places := range upload.Flags {
		if !writable(flag) {
			continue
		}
		if _, err := covered.ExecContext(ctx, repo, flag, upload.Branch, upload.Commit, at); err != nil {
			return out, err
		}
		out.Flags++
		for _, p := range places {
			res, err := place.ExecContext(ctx, repo, flag, p.Path, p.Line)
			if err != nil {
				return out, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return out, err
			}
			out.Places += int(n)
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	return out, recordEvent(ctx, tx, Event{Type: "code_references.put", Target: repo, Data: data})
}

func (s *Store) DeleteCodeRepoTx(ctx context.Context, tx *sql.Tx, repo string, visible, writable func(flag string) bool, denied error) error {
	notFound := fmt.Errorf("%w: repository %s", ErrNotFound, repo)
	exists, err := codeRepoExists(ctx, tx, repo)
	if err != nil {
		return err
	}
	if !exists {
		return notFound
	}
	flags, err := codeRepoFlags(ctx, tx, repo)
	if err != nil {
		return err
	}
	total := len(flags)
	if total > 0 && !slices.ContainsFunc(flags, visible) {
		return notFound
	}
	flags = slices.DeleteFunc(flags, func(flag string) bool { return !writable(flag) })
	if total > 0 && len(flags) == 0 {
		return fmt.Errorf("%w: repository %s", denied, repo)
	}
	places, err := deleteCodeRows(ctx, tx, repo, flags)
	if err != nil {
		return err
	}
	if len(flags) == total {
		if _, err := tx.ExecContext(ctx, `DELETE FROM code_repos WHERE name=?`, repo); err != nil {
			return err
		}
	}
	before, err := json.Marshal(CodeCounts{Repo: repo, Flags: len(flags), Places: places})
	if err != nil {
		return err
	}
	return recordEvent(ctx, tx, Event{Type: "code_references.deleted", Target: repo, Before: before})
}

func scanOf(repo, branch, commit string, at int64) CodeScan {
	return CodeScan{Repo: repo, Branch: branch, Commit: commit, ScannedAt: time.UnixMilli(at).UTC()}
}

func (s *Store) CodeRepos(ctx context.Context, visible func(flag string) bool) ([]CodeRepo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.name, coalesce(f.flag,''), coalesce(f.branch,r.branch), coalesce(f.commit_id,r.commit_id),
			coalesce(f.scanned_at,r.scanned_at),
			(SELECT count(*) FROM code_refs c WHERE c.repo=f.repo AND c.flag=f.flag)
		FROM code_repos r LEFT JOIN code_repo_flags f ON f.repo=r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byName := map[string]*CodeRepo{}
	for rows.Next() {
		var repo, flag, branch, commit string
		var at int64
		var places int
		if err := rows.Scan(&repo, &flag, &branch, &commit, &at, &places); err != nil {
			return nil, err
		}
		if flag != "" && !visible(flag) {
			continue
		}
		scan := scanOf(repo, branch, commit, at)
		entry := byName[repo]
		if entry == nil {
			entry = &CodeRepo{CodeScan: scan}
			byName[repo] = entry
		} else if scan.ScannedAt.After(entry.ScannedAt) {
			entry.CodeScan = scan
		}
		entry.Places += places
	}
	out := make([]CodeRepo, 0, len(byName))
	for _, entry := range byName {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Repo < out[j].Repo })
	return out, rows.Err()
}

func (s *Store) CodeRefs(ctx context.Context, flag string) ([]CodeFlagRepo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.repo, f.branch, f.commit_id, f.scanned_at, coalesce(c.path,''), coalesce(c.line,0)
		FROM code_repo_flags f LEFT JOIN code_refs c ON c.flag=f.flag AND c.repo=f.repo
		WHERE f.flag=? ORDER BY f.repo, c.path, c.line`, flag)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodeFlagRepo{}
	for rows.Next() {
		var repo, branch, commit, p string
		var at int64
		var line int
		if err := rows.Scan(&repo, &branch, &commit, &at, &p, &line); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Repo != repo {
			out = append(out, CodeFlagRepo{CodeScan: scanOf(repo, branch, commit, at), Places: []CodePlace{}})
		}
		if line > 0 {
			last := &out[len(out)-1]
			last.Places = append(last.Places, CodePlace{Path: p, Line: line})
		}
	}
	return out, rows.Err()
}

func (s *Store) CodeRefCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.flag, sum((SELECT count(*) FROM code_refs c WHERE c.flag=f.flag AND c.repo=f.repo))
		FROM code_repo_flags f GROUP BY f.flag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var flag string
		var n int
		if err := rows.Scan(&flag, &n); err != nil {
			return nil, err
		}
		out[flag] = n
	}
	return out, rows.Err()
}
