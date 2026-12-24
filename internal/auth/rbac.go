package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bullship-industries/bullship/internal/audit"
	"github.com/bullship-industries/bullship/internal/store"
)

type Permission string

const (
	PermFlagCreate           Permission = "flag.create"
	PermFlagUpdate           Permission = "flag.update"
	PermFlagDelete           Permission = "flag.delete"
	PermStateWrite           Permission = "state.write"
	PermProjectManage        Permission = "project.manage"
	PermEnvManage            Permission = "env.manage"
	PermSegmentManage        Permission = "segment.manage"
	PermAPIKeyManage         Permission = "apikey.manage"
	PermUserManage           Permission = "user.manage"
	PermChangeRequestApprove Permission = "changerequest.approve"
	PermAuditRead            Permission = "audit.read"
	rootAdmin                           = "admin"
	rootEditor                          = "editor"
	rootViewer                          = "viewer"
)

var allPermissions = []Permission{
	PermFlagCreate, PermFlagUpdate, PermFlagDelete, PermStateWrite, PermProjectManage,
	PermEnvManage, PermSegmentManage, PermAPIKeyManage, PermUserManage,
	PermChangeRequestApprove, PermAuditRead,
}

var knownPermissions = func() map[Permission]bool {
	m := make(map[Permission]bool, len(allPermissions))
	for _, p := range allPermissions {
		m[p] = true
	}
	return m
}()

var globalPermissions = map[Permission]bool{
	PermEnvManage: true, PermAPIKeyManage: true, PermUserManage: true, PermAuditRead: true,
}

type Grant struct {
	Perm Permission `json:"perm"`
	Envs []string   `json:"envs,omitempty"`
}

type Role struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Type    string  `json:"type"`
	Grants  []Grant `json:"grants"`
	Builtin bool    `json:"builtin,omitempty"`
}

type Group struct {
	Key            string  `json:"key"`
	Name           string  `json:"name"`
	OIDCClaimValue string  `json:"oidc_claim_value"`
	Members        []int64 `json:"members"`
}

type Assignment struct {
	Project       string `json:"project"`
	PrincipalType string `json:"principal_type"`
	PrincipalID   string `json:"principal_id"`
	Role          string `json:"role"`
}

func (z *Authz) loadRBAC() error {
	z.roles = make(map[string]Role)
	z.groups = make(map[string]Group)
	z.assign = make(map[string][]Assignment)
	z.vis = make(map[string]string)

	rows, err := z.db.Query(`SELECT key,name,type,builtin,grants FROM roles`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r Role
		var builtin int
		var grants string
		if err := rows.Scan(&r.Key, &r.Name, &r.Type, &builtin, &grants); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(grants), &r.Grants); err != nil {
			rows.Close()
			return fmt.Errorf("role %s grants: %w", r.Key, err)
		}
		if r.Grants == nil {
			r.Grants = []Grant{}
		}
		r.Builtin = builtin != 0
		z.roles[r.Key] = r
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = z.db.Query(`SELECT key,name,oidc_claim_value FROM groups`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.Key, &g.Name, &g.OIDCClaimValue); err != nil {
			rows.Close()
			return err
		}
		g.Members = []int64{}
		z.groups[g.Key] = g
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = z.db.Query(`SELECT group_key,user_id FROM group_members`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		var id int64
		if err := rows.Scan(&key, &id); err != nil {
			rows.Close()
			return err
		}
		if g, ok := z.groups[key]; ok {
			if _, exists := z.usersByID[id]; exists {
				g.Members = append(g.Members, id)
				z.groups[key] = g
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for key, g := range z.groups {
		sort.Slice(g.Members, func(i, j int) bool { return g.Members[i] < g.Members[j] })
		z.groups[key] = g
	}

	rows, err = z.db.Query(`SELECT project,principal_type,principal_id,role FROM assignments`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var a Assignment
		if err := rows.Scan(&a.Project, &a.PrincipalType, &a.PrincipalID, &a.Role); err != nil {
			rows.Close()
			return err
		}
		z.assign[a.Project] = append(z.assign[a.Project], a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = z.db.Query(`SELECT key,visibility FROM projects`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, visibility string
		if err := rows.Scan(&key, &visibility); err != nil {
			return err
		}
		z.vis[key] = visibility
	}
	return rows.Err()
}

func (z *Authz) Roles() []Role {
	z.mu.RLock()
	defer z.mu.RUnlock()
	out := make([]Role, 0, len(z.roles))
	for _, r := range z.roles {
		r.Grants = cloneGrants(r.Grants)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (z *Authz) RootRoleExists(key string) bool {
	z.mu.RLock()
	defer z.mu.RUnlock()
	r, ok := z.roles[key]
	return ok && r.Type == "root"
}

func (z *Authz) PutRole(ctx context.Context, r Role) error {
	r.Key = strings.TrimSpace(r.Key)
	r.Name = strings.TrimSpace(r.Name)
	if !store.ValidKey(r.Key) || r.Name == "" || (r.Type != "root" && r.Type != "project") {
		return fmt.Errorf("%w: invalid role", store.ErrInvalid)
	}
	for _, g := range r.Grants {
		if !knownPermissions[g.Perm] || (r.Type == "project" && globalPermissions[g.Perm]) {
			return fmt.Errorf("%w: permission %q is not valid for %s roles", store.ErrInvalid, g.Perm, r.Type)
		}
		if g.Perm != PermStateWrite && g.Perm != PermChangeRequestApprove && len(g.Envs) != 0 {
			return fmt.Errorf("%w: permission %q cannot be environment-scoped", store.ErrInvalid, g.Perm)
		}
		seen := map[string]bool{}
		for _, env := range g.Envs {
			if !store.ValidKey(env) || seen[env] {
				return fmt.Errorf("%w: invalid or duplicate environment %q", store.ErrInvalid, env)
			}
			seen[env] = true
		}
	}
	if r.Grants == nil {
		r.Grants = []Grant{}
	}
	var before json.RawMessage
	raw, err := json.Marshal(r.Grants)
	if err != nil {
		return err
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if old, existed := z.roles[r.Key]; existed {
		before, err = json.Marshal(old)
		if err != nil {
			return err
		}
	}
	if old, ok := z.roles[r.Key]; ok && old.Builtin {
		return fmt.Errorf("%w: built-in role %s", store.ErrConflict, r.Key)
	}
	if err := z.mayPutRoleLocked(ctx, r); err != nil {
		return err
	}
	if old, ok := z.roles[r.Key]; ok && old.Type != r.Type {
		var inUse int
		if err := z.db.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM users WHERE root_role=?)+
			(SELECT count(*) FROM service_accounts WHERE root_role=?)+
			(SELECT count(*) FROM assignments WHERE role=?)`, r.Key, r.Key, r.Key).Scan(&inUse); err != nil {
			return err
		}
		if inUse > 0 {
			return fmt.Errorf("%w: role %s is in use", store.ErrConflict, r.Key)
		}
		isDefault, err := z.isDefaultRootRoleLocked(ctx, r.Key)
		if err != nil {
			return err
		}
		if isDefault {
			return fmt.Errorf("%w: role %s is the default root role", store.ErrConflict, r.Key)
		}
	}
	var count int
	err = audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM roles WHERE key=?`, r.Key).Scan(&count); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO roles(key,name,type,builtin,grants) VALUES(?,?,?,0,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name,type=excluded.type,grants=excluded.grants`, r.Key, r.Name, r.Type, string(raw)); err != nil {
			return err
		}
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		typ := "role.updated"
		if count == 0 {
			typ = "role.created"
		}
		return audit.Record(ctx, tx, audit.Event{Type: typ, Target: r.Key, Before: before, Data: data})
	})
	if err != nil {
		return err
	}
	r.Grants = cloneGrants(r.Grants)
	z.roles[r.Key] = r
	return nil
}

func (z *Authz) DeleteRole(ctx context.Context, key string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	r, ok := z.roles[key]
	if !ok {
		return fmt.Errorf("%w: role %s", store.ErrNotFound, key)
	}
	if r.Builtin {
		return fmt.Errorf("%w: built-in role %s", store.ErrConflict, key)
	}
	var inUse int
	if err := z.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM users WHERE root_role=?)+
		(SELECT count(*) FROM service_accounts WHERE root_role=?)+
		(SELECT count(*) FROM assignments WHERE role=?)`, key, key, key).Scan(&inUse); err != nil {
		return err
	}
	if inUse > 0 {
		return fmt.Errorf("%w: role %s is in use", store.ErrConflict, key)
	}
	isDefault, err := z.isDefaultRootRoleLocked(ctx, key)
	if err != nil {
		return err
	}
	if isDefault {
		return fmt.Errorf("%w: role %s is the default root role", store.ErrConflict, key)
	}
	before, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE key=?`, key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "role.deleted", Target: key, Before: before})
	}); err != nil {
		return err
	}
	delete(z.roles, key)
	return nil
}

func (z *Authz) isDefaultRootRoleLocked(ctx context.Context, key string) (bool, error) {
	var value sql.NullString
	if err := z.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='default_root_role'`).Scan(&value); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if !value.Valid {
		return false, nil
	}
	var role string
	if err := json.Unmarshal([]byte(value.String), &role); err != nil {
		return false, nil
	}
	return role == key, nil
}

func (z *Authz) Groups() []Group {
	z.mu.RLock()
	defer z.mu.RUnlock()
	out := make([]Group, 0, len(z.groups))
	for _, g := range z.groups {
		g.Members = append([]int64{}, g.Members...)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (z *Authz) PutGroup(ctx context.Context, g Group) error {
	g.Key, g.Name = strings.TrimSpace(g.Key), strings.TrimSpace(g.Name)
	if !store.ValidKey(g.Key) || g.Name == "" {
		return fmt.Errorf("%w: invalid group", store.ErrInvalid)
	}
	members := make(map[int64]bool, len(g.Members))
	for _, id := range g.Members {
		if id <= 0 {
			return fmt.Errorf("%w: invalid group member", store.ErrInvalid)
		}
		members[id] = true
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	for id := range members {
		if _, ok := z.usersByID[id]; !ok {
			return fmt.Errorf("%w: unknown user %d", store.ErrInvalid, id)
		}
	}
	g.Members = make([]int64, 0, len(members))
	for id := range members {
		g.Members = append(g.Members, id)
	}
	sort.Slice(g.Members, func(i, j int) bool { return g.Members[i] < g.Members[j] })
	old, existed := z.groups[g.Key]
	if err := z.mayPutGroupLocked(ctx, old, g); err != nil {
		return err
	}
	var before json.RawMessage
	if existed {
		encoded, err := json.Marshal(old)
		if err != nil {
			return err
		}
		before = encoded
	}
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	var count int
	err = audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM groups WHERE key=?`, g.Key).Scan(&count); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO groups(key,name,oidc_claim_value) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name,oidc_claim_value=excluded.oidc_claim_value`, g.Key, g.Name, g.OIDCClaimValue); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_key=?`, g.Key); err != nil {
			return err
		}
		for id := range members {
			if _, err := tx.ExecContext(ctx, `INSERT INTO group_members(group_key,user_id) VALUES(?,?)`, g.Key, id); err != nil {
				return err
			}
		}
		typ := "group.updated"
		if count == 0 {
			typ = "group.created"
		}
		return audit.Record(ctx, tx, audit.Event{Type: typ, Target: g.Key, Before: before, Data: data})
	})
	if err != nil {
		return err
	}
	z.groups[g.Key] = g
	return nil
}

func (z *Authz) DeleteGroup(ctx context.Context, key string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	group, ok := z.groups[key]
	if !ok {
		return fmt.Errorf("%w: group %s", store.ErrNotFound, key)
	}
	before, err := json.Marshal(group)
	if err != nil {
		return err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE principal_type='group' AND principal_id=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_key=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM groups WHERE key=?`, key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "group.deleted", Target: key, Before: before})
	}); err != nil {
		return err
	}
	delete(z.groups, key)
	for project, items := range z.assign {
		z.assign[project] = filterAssignments(items, func(a Assignment) bool {
			return a.PrincipalType != "group" || a.PrincipalID != key
		})
	}
	return nil
}

func (z *Authz) Assignments(project string) []Assignment {
	z.mu.RLock()
	defer z.mu.RUnlock()
	out := append([]Assignment{}, z.assign[project]...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].PrincipalType != out[j].PrincipalType {
			return out[i].PrincipalType < out[j].PrincipalType
		}
		if out[i].PrincipalID != out[j].PrincipalID {
			return out[i].PrincipalID < out[j].PrincipalID
		}
		return out[i].Role < out[j].Role
	})
	return out
}

func (z *Authz) SetAssignments(ctx context.Context, project string, assignments []Assignment) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	var exists int
	if err := z.db.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE key=?`, project).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return fmt.Errorf("%w: project %s", store.ErrNotFound, project)
	}
	seen := map[string]bool{}
	for i := range assignments {
		a := &assignments[i]
		a.Project = project
		if !store.ValidKey(a.Role) || (a.PrincipalType != "user" && a.PrincipalType != "group" && a.PrincipalType != "service_account") {
			return fmt.Errorf("%w: invalid assignment", store.ErrInvalid)
		}
		r, ok := z.roles[a.Role]
		if !ok || r.Type != "project" {
			return fmt.Errorf("%w: assignment role %s is not a project role", store.ErrInvalid, a.Role)
		}
		switch a.PrincipalType {
		case "user":
			id, err := strconv.ParseInt(a.PrincipalID, 10, 64)
			if err != nil || id <= 0 || z.usersByID[id] == nil {
				return fmt.Errorf("%w: unknown user %s", store.ErrInvalid, a.PrincipalID)
			}
			a.PrincipalID = strconv.FormatInt(id, 10)
		case "group":
			if !store.ValidKey(a.PrincipalID) {
				return fmt.Errorf("%w: invalid group %s", store.ErrInvalid, a.PrincipalID)
			}
			if _, ok := z.groups[a.PrincipalID]; !ok {
				return fmt.Errorf("%w: unknown group %s", store.ErrInvalid, a.PrincipalID)
			}
		case "service_account":
			id, err := strconv.ParseInt(a.PrincipalID, 10, 64)
			if err != nil || id <= 0 || z.serviceAccounts[id] == nil {
				return fmt.Errorf("%w: unknown service account %s", store.ErrInvalid, a.PrincipalID)
			}
			a.PrincipalID = strconv.FormatInt(id, 10)
		}
		key := a.PrincipalType + "\x00" + a.PrincipalID + "\x00" + a.Role
		if seen[key] {
			return fmt.Errorf("%w: duplicate assignment", store.ErrInvalid)
		}
		seen[key] = true
		if !slices.Contains(z.assign[project], *a) {
			if err := z.mayGrantLocked(ctx, project, r.Grants); err != nil {
				return err
			}
		}
	}
	data, err := json.Marshal(assignments)
	if err != nil {
		return err
	}
	before, err := json.Marshal(z.assign[project])
	if err != nil {
		return err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE project=?`, project); err != nil {
			return err
		}
		for _, a := range assignments {
			if _, err := tx.ExecContext(ctx, `INSERT INTO assignments(project,principal_type,principal_id,role) VALUES(?,?,?,?)`, project, a.PrincipalType, a.PrincipalID, a.Role); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Type: "access.updated", Project: project, Before: before, Data: data})
	}); err != nil {
		return err
	}
	z.assign[project] = append([]Assignment{}, assignments...)
	return nil
}

func (z *Authz) SetProjectVisibility(project, visibility string) {
	z.mu.Lock()
	z.vis[project] = visibility
	z.mu.Unlock()
}

func (z *Authz) ProjectVisibility(project string) (string, bool) {
	z.mu.RLock()
	defer z.mu.RUnlock()
	v, ok := z.vis[project]
	return v, ok
}

func (z *Authz) DropProject(ctx context.Context, project string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	tx, err := z.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE project=?`, project); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	delete(z.assign, project)
	delete(z.vis, project)
	return nil
}

func (z *Authz) SyncOIDCGroups(ctx context.Context, userID int64, claimValues []string) error {
	claims := make(map[string]bool, len(claimValues))
	for _, value := range claimValues {
		claims[value] = true
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.usersByID[userID] == nil {
		return fmt.Errorf("%w: user %d", store.ErrNotFound, userID)
	}
	type change struct {
		key string
		add bool
	}
	var changes []change
	for key, group := range z.groups {
		if group.OIDCClaimValue == "" {
			continue
		}
		_, member := groupHasMember(group, userID)
		wanted := claims[group.OIDCClaimValue]
		if member != wanted {
			changes = append(changes, change{key: key, add: wanted})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		for _, c := range changes {
			before, err := json.Marshal(z.groups[c.key])
			if err != nil {
				return err
			}
			if c.add {
				_, err = tx.ExecContext(ctx, `INSERT INTO group_members(group_key,user_id) VALUES(?,?)`, c.key, userID)
			} else {
				_, err = tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_key=? AND user_id=?`, c.key, userID)
			}
			if err != nil {
				return err
			}
			group := z.groups[c.key]
			if c.add {
				group.Members = append(group.Members, userID)
				sort.Slice(group.Members, func(i, j int) bool { return group.Members[i] < group.Members[j] })
			} else {
				group.Members = filterIDs(group.Members, userID)
			}
			data, err := json.Marshal(group)
			if err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, audit.Event{Type: "group.updated", Target: c.key, Before: before, Data: data}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, c := range changes {
		group := z.groups[c.key]
		if c.add {
			group.Members = append(group.Members, userID)
			sort.Slice(group.Members, func(i, j int) bool { return group.Members[i] < group.Members[j] })
		} else {
			group.Members = filterIDs(group.Members, userID)
		}
		z.groups[c.key] = group
	}
	return nil
}

func GroupsFromClaims(claims map[string]any, name string) []string {
	if name == "" {
		return nil
	}
	switch value := claims[name].(type) {
	case string:
		if value != "" {
			return []string{value}
		}
	case []any:
		var out []string
		for _, item := range value {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	}
	return nil
}

func (z *Authz) dropPrincipal(ctx context.Context, typ, id string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.dropPrincipalLocked(ctx, typ, id)
}

func (z *Authz) dropPrincipalLocked(ctx context.Context, typ, id string) error {
	tx, err := z.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE principal_type=? AND principal_id=?`, typ, id); err != nil {
		return err
	}
	if typ == "user" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE user_id=?`, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for project, items := range z.assign {
		z.assign[project] = filterAssignments(items, func(a Assignment) bool {
			return a.PrincipalType != typ || a.PrincipalID != id
		})
	}
	if typ == "user" {
		userID, _ := strconv.ParseInt(id, 10, 64)
		for key, g := range z.groups {
			g.Members = filterIDs(g.Members, userID)
			z.groups[key] = g
		}
	}
	return nil
}

func filterAssignments(in []Assignment, keep func(Assignment) bool) []Assignment {
	out := make([]Assignment, 0, len(in))
	for _, item := range in {
		if keep(item) {
			out = append(out, item)
		}
	}
	return out
}

func filterIDs(in []int64, remove int64) []int64 {
	out := make([]int64, 0, len(in))
	for _, id := range in {
		if id != remove {
			out = append(out, id)
		}
	}
	return out
}

func groupHasMember(g Group, userID int64) (int, bool) {
	for i, id := range g.Members {
		if id == userID {
			return i, true
		}
	}
	return 0, false
}

func (z *Authz) Authorize(p Principal, permission Permission, project, env string) error {
	z.mu.RLock()
	defer z.mu.RUnlock()
	role := p.RootRole
	if p.Kind == "apikey" {
		if p.KeyType != KeyAdmin {
			return fmt.Errorf("%w: API key type %s", ErrForbidden, p.KeyType)
		}
		if role == "" {
			role = rootAdmin
		}
	}
	if p.Kind != "user" && p.Kind != "service_account" && p.Kind != "apikey" {
		return fmt.Errorf("%w: principal type %s", ErrForbidden, p.Kind)
	}
	isAdmin := role == rootAdmin
	visibility := "open"
	if v, ok := z.vis[project]; ok {
		visibility = v
	}
	if project != "" && visibility == "private" && !isAdmin && !z.isMemberLocked(p, project) {
		return fmt.Errorf("%w: project %s", store.ErrNotFound, project)
	}
	if isAdmin {
		return nil
	}
	if roleDef, ok := z.roles[role]; ok && roleDef.Type == "root" && (project == "" || visibility == "open") {
		if grantMatches(roleDef.Grants, permission, env) {
			return nil
		}
	}
	if project != "" && !globalPermissions[permission] {
		for _, assignment := range z.assign[project] {
			if !z.assignmentMatchesLocked(p, assignment) {
				continue
			}
			if roleDef, ok := z.roles[assignment.Role]; ok && roleDef.Type == "project" && grantMatches(roleDef.Grants, permission, env) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: permission %s", ErrForbidden, permission)
}

func (z *Authz) CanSeeProject(p Principal, project string) bool {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.canSeeProjectLocked(p, project)
}

func (z *Authz) SDKProjects(p Principal) []string {
	if p.Kind != "service_account" {
		return p.Projects
	}
	if p.RootRole == rootAdmin {
		return []string{"*"}
	}
	z.mu.RLock()
	defer z.mu.RUnlock()
	visible := make([]string, 0, len(z.vis))
	for project := range z.vis {
		if z.canSeeProjectLocked(p, project) {
			visible = append(visible, project)
		}
	}
	sort.Strings(visible)
	return visible
}

func (z *Authz) canSeeProjectLocked(p Principal, project string) bool {
	visibility, exists := z.vis[project]
	if !exists {
		return false
	}
	if visibility != "private" {
		return true
	}
	role := p.RootRole
	if p.Kind == "apikey" && p.KeyType == KeyAdmin && role == "" {
		role = rootAdmin
	}
	return role == rootAdmin || z.isMemberLocked(p, project)
}

func (z *Authz) isMemberLocked(p Principal, project string) bool {
	for _, assignment := range z.assign[project] {
		if z.assignmentMatchesLocked(p, assignment) {
			return true
		}
	}
	return false
}

func (z *Authz) assignmentMatchesLocked(p Principal, a Assignment) bool {
	switch a.PrincipalType {
	case "user":
		id, _ := strconv.ParseInt(a.PrincipalID, 10, 64)
		return p.Kind == "user" && p.UserID != 0 && p.UserID == id
	case "group":
		if p.Kind != "user" || p.UserID == 0 {
			return false
		}
		group, ok := z.groups[a.PrincipalID]
		if !ok {
			return false
		}
		_, member := groupHasMember(group, p.UserID)
		return member
	case "service_account":
		id, _ := strconv.ParseInt(a.PrincipalID, 10, 64)
		return p.Kind == "service_account" && p.ServiceAccountID != 0 && p.ServiceAccountID == id
	default:
		return false
	}
}

func grantMatches(grants []Grant, permission Permission, env string) bool {
	for _, grant := range grants {
		if grant.Perm != permission {
			continue
		}

		if len(grant.Envs) == 0 {
			return true
		}
		if env != "" {
			for _, allowed := range grant.Envs {
				if env == allowed {
					return true
				}
			}
		}
	}
	return false
}

func grantsCover(held, wanted []Grant) bool {
	for _, grant := range wanted {
		if len(grant.Envs) == 0 && !grantMatches(held, grant.Perm, "") {
			return false
		}
		for _, env := range grant.Envs {
			if !grantMatches(held, grant.Perm, env) {
				return false
			}
		}
	}
	return true
}

func IsRootAdmin(p Principal) bool {
	return p.RootRole == rootAdmin || (p.Kind == "apikey" && p.KeyType == KeyAdmin)
}

func restrictedCaller(ctx context.Context) (Principal, bool) {
	p, authenticated := PrincipalFrom(ctx)
	return p, authenticated && !IsRootAdmin(p)
}

func (z *Authz) grantsHeldLocked(p Principal, project string) []Grant {
	var held []Grant
	if role := z.roles[p.RootRole]; role.Type == "root" && (project == "" || z.vis[project] == "open") {
		held = append(held, role.Grants...)
	}
	for _, assignment := range z.assign[project] {
		if z.assignmentMatchesLocked(p, assignment) {
			held = append(held, z.roles[assignment.Role].Grants...)
		}
	}
	return held
}

func (z *Authz) mayGrantLocked(ctx context.Context, project string, wanted []Grant) error {
	p, restricted := restrictedCaller(ctx)
	if !restricted {
		return nil
	}
	if (project != "" && !z.canSeeProjectLocked(p, project)) || !grantsCover(z.grantsHeldLocked(p, project), wanted) {
		return errExceedsCaller
	}
	return nil
}

func (z *Authz) mayGrantRootRoleLocked(ctx context.Context, key string) error {
	if _, restricted := restrictedCaller(ctx); restricted && key == rootAdmin {
		return errExceedsCaller
	}
	return z.mayGrantLocked(ctx, "", z.roles[key].Grants)
}

func (z *Authz) mayActAsLocked(ctx context.Context, target Principal) error {
	if err := z.mayGrantRootRoleLocked(ctx, target.RootRole); err != nil {
		return err
	}
	for project, assignments := range z.assign {
		for _, assignment := range assignments {
			if !z.assignmentMatchesLocked(target, assignment) {
				continue
			}
			if err := z.mayGrantLocked(ctx, project, z.roles[assignment.Role].Grants); err != nil {
				return err
			}
		}
	}
	return nil
}

func (z *Authz) mayPutRoleLocked(ctx context.Context, next Role) error {
	var had []Grant
	if old := z.roles[next.Key]; old.Type == next.Type {
		had = old.Grants
	}
	var added []Grant
	for _, grant := range next.Grants {
		if !grantsCover(had, []Grant{grant}) {
			added = append(added, grant)
		}
	}
	if len(added) == 0 {
		return nil
	}
	if err := z.mayGrantLocked(ctx, "", added); err != nil {
		return err
	}
	for project, assignments := range z.assign {
		if !slices.ContainsFunc(assignments, func(a Assignment) bool { return a.Role == next.Key }) {
			continue
		}
		if err := z.mayGrantLocked(ctx, project, added); err != nil {
			return err
		}
	}
	return nil
}

func (z *Authz) mayPutGroupLocked(ctx context.Context, old, next Group) error {
	joins := slices.ContainsFunc(next.Members, func(id int64) bool { return !slices.Contains(old.Members, id) })
	if !joins && (next.OIDCClaimValue == "" || next.OIDCClaimValue == old.OIDCClaimValue) {
		return nil
	}
	for project, assignments := range z.assign {
		for _, assignment := range assignments {
			if assignment.PrincipalType != "group" || assignment.PrincipalID != next.Key {
				continue
			}
			if err := z.mayGrantLocked(ctx, project, z.roles[assignment.Role].Grants); err != nil {
				return err
			}
		}
	}
	return nil
}

func (z *Authz) MayOpenProject(ctx context.Context, project string) error {
	z.mu.RLock()
	defer z.mu.RUnlock()
	for _, role := range z.roles {
		if role.Type != "root" || role.Key == rootAdmin {
			continue
		}
		inProject := slices.DeleteFunc(slices.Clone(role.Grants), func(g Grant) bool { return globalPermissions[g.Perm] })
		if err := z.mayGrantLocked(ctx, project, inProject); err != nil {
			return err
		}
	}
	return nil
}

func (z *Authz) mayCreateKey(ctx context.Context, t KeyType, projects []string) error {
	p, restricted := restrictedCaller(ctx)
	if !restricted {
		return nil
	}
	if t == KeyAdmin {
		return errExceedsCaller
	}
	z.mu.RLock()
	defer z.mu.RUnlock()
	for _, project := range projects {
		if project == "*" {
			return fmt.Errorf("%w: only an admin can create a key for all projects; list the projects", ErrForbidden)
		}
		if !z.canSeeProjectLocked(p, project) {
			return fmt.Errorf("%w: project %s", store.ErrNotFound, project)
		}
	}
	return nil
}

func (z *Authz) mayCreateServiceAccountKey(ctx context.Context, id int64) error {
	z.mu.RLock()
	defer z.mu.RUnlock()
	account, ok := z.serviceAccounts[id]
	if !ok {
		return fmt.Errorf("%w: service account %d", store.ErrNotFound, id)
	}
	return z.mayActAsLocked(ctx, Principal{Kind: "service_account", ServiceAccountID: id, RootRole: account.RootRole})
}

func cloneGrants(grants []Grant) []Grant {
	out := make([]Grant, len(grants))
	for i, grant := range grants {
		out[i] = Grant{Perm: grant.Perm, Envs: append([]string(nil), grant.Envs...)}
	}
	return out
}
