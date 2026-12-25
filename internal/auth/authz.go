package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redcapedev/bullship/internal/audit"
	"github.com/redcapedev/bullship/internal/store"
	"golang.org/x/crypto/bcrypt"
)

var bcryptCost = bcrypt.DefaultCost

var (
	storeErrInvalid  = store.ErrInvalid
	storeErrConflict = store.ErrConflict
	storeErrNotFound = store.ErrNotFound
)

type User struct {
	ID           int64     `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	RootRole     string    `json:"root_role"`
	Disabled     bool      `json:"disabled"`
	CreatedAt    time.Time `json:"created_at"`
	passwordHash []byte
}

type ServiceAccount struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	RootRole  string    `json:"root_role"`
	CreatedAt time.Time `json:"created_at"`
}

type UserUpdate struct {
	Name     *string `json:"name,omitempty"`
	RootRole *string `json:"root_role,omitempty"`
	Password *string `json:"password,omitempty"`
	Disabled *bool   `json:"disabled,omitempty"`
}

type ServiceAccountUpdate struct {
	Name     *string `json:"name,omitempty"`
	RootRole *string `json:"root_role,omitempty"`
}

type LoginEvent struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Email     string    `json:"email"`
	UserID    *int64    `json:"user_id"`
	Method    string    `json:"method"`
	OK        bool      `json:"ok"`
	Reason    string    `json:"reason"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
}

type session struct {
	TokenHash string
	UserID    int64
	ExpiresAt time.Time
	IP        string
	UserAgent string
}

type Authz struct {
	mu              sync.RWMutex
	db              *sql.DB
	now             func() time.Time
	usersByID       map[int64]*User
	usersByEmail    map[string]*User
	serviceAccounts map[int64]*ServiceAccount
	sessions        map[string]session
	roles           map[string]Role
	groups          map[string]Group
	assign          map[string][]Assignment
	vis             map[string]string
	setupToken      string
	throttle        loginThrottle
	passwordChecks  chan struct{}
	unusableHash    func() ([]byte, error)
}

func NewAuthz(db *sql.DB) (*Authz, error) {
	z := &Authz{
		db: db, now: time.Now,
		usersByID: map[int64]*User{}, usersByEmail: map[string]*User{},
		serviceAccounts: map[int64]*ServiceAccount{}, sessions: map[string]session{},
		roles: map[string]Role{}, groups: map[string]Group{}, assign: map[string][]Assignment{}, vis: map[string]string{},
		throttle:       newLoginThrottle(),
		passwordChecks: make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2)),
		unusableHash: sync.OnceValues(func() ([]byte, error) {
			return bcrypt.GenerateFromPassword([]byte(rand.Text()), bcryptCost)
		}),
	}
	if err := z.loadUsers(); err != nil {
		return nil, err
	}
	if err := z.loadServiceAccounts(); err != nil {
		return nil, err
	}
	if err := z.loadSessions(); err != nil {
		return nil, err
	}
	if err := z.loadRBAC(); err != nil {
		return nil, err
	}
	if len(z.usersByID) == 0 {
		random := make([]byte, 24)
		if _, err := rand.Read(random); err != nil {
			return nil, err
		}
		z.setupToken = hex.EncodeToString(random)
	}
	return z, nil
}

func (z *Authz) SetupToken() string {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.setupToken
}

func (z *Authz) SetupAdmin(ctx context.Context, token, email, name, password string) (User, error) {
	z.mu.RLock()
	valid := z.setupToken != "" && token == z.setupToken
	empty := len(z.usersByID) == 0
	z.mu.RUnlock()
	if !valid || !empty {
		return User{}, fmt.Errorf("%w: setup unavailable", ErrUnauthorized)
	}
	u, err := z.CreateUser(ctx, email, name, password, "admin")
	if err != nil {
		return User{}, err
	}
	z.mu.Lock()
	z.setupToken = ""
	z.mu.Unlock()
	return u, nil
}

func (z *Authz) loadUsers() error {
	rows, err := z.db.Query(`SELECT id,email,name,root_role,password_hash,disabled,created_at FROM users`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u User
		var hash sql.NullString
		var disabled int
		var created int64
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.RootRole, &hash, &disabled, &created); err != nil {
			return err
		}
		u.Email = strings.ToLower(u.Email)
		u.Disabled = disabled != 0
		u.CreatedAt = time.UnixMilli(created)
		if hash.Valid {
			u.passwordHash = []byte(hash.String)
		}
		z.usersByID[u.ID] = &u
		z.usersByEmail[u.Email] = &u
	}
	return rows.Err()
}

func (z *Authz) loadServiceAccounts() error {
	rows, err := z.db.Query(`SELECT id,name,root_role,created_at FROM service_accounts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s ServiceAccount
		var created int64
		if err := rows.Scan(&s.ID, &s.Name, &s.RootRole, &created); err != nil {
			return err
		}
		s.CreatedAt = time.UnixMilli(created)
		z.serviceAccounts[s.ID] = &s
	}
	return rows.Err()
}

func (z *Authz) loadSessions() error {
	rows, err := z.db.Query(`SELECT token_hash,user_id,expires_at,ip,user_agent FROM sessions`)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := z.now().UnixMilli()
	for rows.Next() {
		var s session
		var expires int64
		if err := rows.Scan(&s.TokenHash, &s.UserID, &expires, &s.IP, &s.UserAgent); err != nil {
			return err
		}
		s.ExpiresAt = time.UnixMilli(expires)
		if expires <= now {
			continue
		}
		z.sessions[s.TokenHash] = s
	}
	return rows.Err()
}

func validPassword(password string) error {
	if len(password) < 8 || len(password) > 72 {
		return fmt.Errorf("%w: password must be 8-72 bytes", storeErrInvalid)
	}
	return nil
}

func hashPassword(password string) ([]byte, error) {
	if err := validPassword(password); err != nil {
		return nil, err
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
}

func (z *Authz) CreateUser(ctx context.Context, email, name, password, rootRole string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if _, err := mail.ParseAddress(email); err != nil || !strings.Contains(email, "@") {
		return User{}, fmt.Errorf("%w: invalid email", store.ErrInvalid)
	}
	if !z.RootRoleExists(rootRole) {
		return User{}, fmt.Errorf("%w: invalid root role", storeErrInvalid)
	}
	var hash *string
	if password != "" {
		b, err := hashPassword(password)
		if err != nil {
			return User{}, err
		}
		h := string(b)
		hash = &h
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if role, ok := z.roles[rootRole]; !ok || role.Type != "root" {
		return User{}, fmt.Errorf("%w: invalid root role", storeErrInvalid)
	}
	if err := z.mayGrantRootRoleLocked(ctx, rootRole); err != nil {
		return User{}, err
	}
	if _, exists := z.usersByEmail[email]; exists {
		return User{}, fmt.Errorf("%w: email %s", storeErrConflict, email)
	}
	now := z.now().UnixMilli()
	var created User
	err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO users(email,name,root_role,password_hash,disabled,created_at) VALUES(?,?,?,?,0,?)`,
			email, name, rootRole, hash, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		created = User{ID: id, Email: email, Name: name, RootRole: rootRole, CreatedAt: time.UnixMilli(now)}
		data, err := json.Marshal(created)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "user.created", Target: created.Email, Data: data})
	})
	if err != nil {
		return User{}, err
	}
	u := &created
	if hash != nil {
		u.passwordHash = []byte(*hash)
	}
	z.usersByID[u.ID] = u
	z.usersByEmail[email] = u
	return *u, nil
}

func (z *Authz) Users() []User {
	z.mu.RLock()
	defer z.mu.RUnlock()
	out := make([]User, 0, len(z.usersByID))
	for _, u := range z.usersByID {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (z *Authz) enabledAdminsLocked() int {
	n := 0
	for _, u := range z.usersByID {
		if u.RootRole == "admin" && !u.Disabled {
			n++
		}
	}
	return n
}

func (z *Authz) UpdateUser(ctx context.Context, id int64, u UserUpdate) (User, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	cur, ok := z.usersByID[id]
	if !ok {
		return User{}, fmt.Errorf("%w: user %d", storeErrNotFound, id)
	}
	next := *cur
	if u.Name != nil {
		next.Name = *u.Name
	}
	if u.RootRole != nil {
		if role, ok := z.roles[*u.RootRole]; !ok || role.Type != "root" {
			return User{}, fmt.Errorf("%w: invalid root role", storeErrInvalid)
		}
		next.RootRole = *u.RootRole
	}
	if u.Disabled != nil {
		next.Disabled = *u.Disabled
	}
	if next.RootRole != cur.RootRole {
		if err := z.mayGrantRootRoleLocked(ctx, next.RootRole); err != nil {
			return User{}, err
		}
	}
	if u.Password != nil || (cur.Disabled && !next.Disabled) {
		if err := z.mayActAsLocked(ctx, Principal{Kind: "user", UserID: id, RootRole: next.RootRole}); err != nil {
			return User{}, err
		}
	}
	if u.Password != nil {
		hash, err := hashPassword(*u.Password)
		if err != nil {
			return User{}, err
		}
		next.passwordHash = hash
	}
	if cur.RootRole == "admin" && !cur.Disabled && (next.Disabled || next.RootRole != "admin") {
		if z.enabledAdminsLocked() <= 1 {
			return User{}, fmt.Errorf("%w: cannot remove the last enabled admin", storeErrConflict)
		}
	}
	var hash any
	if next.passwordHash != nil {
		hash = string(next.passwordHash)
	}
	data, err := json.Marshal(next)
	if err != nil {
		return User{}, err
	}
	before, err := json.Marshal(*cur)
	if err != nil {
		return User{}, err
	}
	endSessions := next.Disabled || u.Password != nil
	err = audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET name=?,root_role=?,password_hash=?,disabled=? WHERE id=?`,
			next.Name, next.RootRole, hash, boolInt(next.Disabled), id); err != nil {
			return err
		}
		if endSessions {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Type: "user.updated", Target: cur.Email, Before: before, Data: data})
	})
	if err != nil {
		return User{}, err
	}
	*cur = next
	if endSessions {
		z.dropSessionsLocked(id)
	}
	return next, nil
}

func (z *Authz) DeleteUser(ctx context.Context, id int64) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	u, ok := z.usersByID[id]
	if !ok {
		return fmt.Errorf("%w: user %d", storeErrNotFound, id)
	}
	if u.RootRole == "admin" && !u.Disabled && z.enabledAdminsLocked() <= 1 {
		return fmt.Errorf("%w: cannot delete the last enabled admin", storeErrConflict)
	}
	before, err := json.Marshal(*u)
	if err != nil {
		return err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE principal_type='user' AND principal_id=?`, fmt.Sprintf("%d", id)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE user_id=?`, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "user.deleted", Target: u.Email, Before: before})
	}); err != nil {
		return err
	}
	z.dropSessionsLocked(id)
	delete(z.usersByID, id)
	delete(z.usersByEmail, u.Email)
	for project, items := range z.assign {
		z.assign[project] = filterAssignments(items, func(a Assignment) bool {
			return a.PrincipalType != "user" || a.PrincipalID != fmt.Sprintf("%d", id)
		})
	}
	for key, group := range z.groups {
		group.Members = filterIDs(group.Members, id)
		z.groups[key] = group
	}
	return nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (z *Authz) Setting(key string) (json.RawMessage, error) {
	var value sql.NullString
	if err := z.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	switch key {
	case "default_root_role":
		if value.Valid {
			var role string
			if json.Unmarshal([]byte(value.String), &role) == nil && z.RootRoleExists(role) {
				return []byte(value.String), nil
			}
		}
		return json.RawMessage(`"viewer"`), nil
	case "audit_retention_days":
		if value.Valid {
			var days int
			if json.Unmarshal([]byte(value.String), &days) == nil && days >= 0 && days <= 36500 {
				return []byte(value.String), nil
			}
		}
		return json.RawMessage(`365`), nil
	case "stale_after_days":
		if value.Valid && validStaleAfter(json.RawMessage(value.String)) == nil {
			return []byte(value.String), nil
		}
		return json.RawMessage(`30`), nil
	default:
		return nil, fmt.Errorf("%w: setting %s", storeErrNotFound, key)
	}
}

func (z *Authz) SetSetting(ctx context.Context, key string, value json.RawMessage) error {
	if key != "default_root_role" && key != "audit_retention_days" && key != "stale_after_days" {
		return fmt.Errorf("%w: setting %s", storeErrNotFound, key)
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	switch key {
	case "default_root_role":
		var role string
		if err := json.Unmarshal(value, &role); err != nil {
			return fmt.Errorf("%w: default_root_role must name an existing root role", storeErrInvalid)
		}
		if roleDef, ok := z.roles[role]; !ok || roleDef.Type != "root" {
			return fmt.Errorf("%w: default_root_role must name an existing root role", storeErrInvalid)
		}
		if err := z.mayGrantRootRoleLocked(ctx, role); err != nil {
			return err
		}
	case "audit_retention_days":
		if err := validRetention(value); err != nil {
			return err
		}
	case "stale_after_days":
		if err := validStaleAfter(value); err != nil {
			return err
		}
	}
	data, err := json.Marshal(map[string]any{"key": key, "value": json.RawMessage(value)})
	if err != nil {
		return err
	}
	return audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		before := json.RawMessage("null")
		var old string
		if err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&old); err == nil {
			before, err = json.Marshal(map[string]any{"key": key, "value": json.RawMessage(old)})
			if err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, string(value)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "setting.updated", Target: key, Before: before, Data: data})
	})
}

func validRetention(raw json.RawMessage) error {
	var days int
	if err := json.Unmarshal(raw, &days); err != nil || days < 0 || days > 36500 {
		return fmt.Errorf("%w: audit_retention_days must be an integer from 0 to 36500", storeErrInvalid)
	}
	return nil
}

func validStaleAfter(raw json.RawMessage) error {
	var days int
	if err := json.Unmarshal(raw, &days); err != nil || days < 1 || days > 400 {
		return fmt.Errorf("%w: stale_after_days must be an integer from 1 to 400", storeErrInvalid)
	}
	return nil
}

func (z *Authz) Settings() map[string]json.RawMessage {
	out := map[string]json.RawMessage{
		"default_root_role":    json.RawMessage(`"viewer"`),
		"audit_retention_days": json.RawMessage(`365`),
		"stale_after_days":     json.RawMessage(`30`),
	}
	for _, key := range []string{"default_root_role", "audit_retention_days", "stale_after_days"} {
		if v, err := z.Setting(key); err == nil {
			out[key] = v
		}
	}
	return out
}

func (z *Authz) UpsertOIDCUser(ctx context.Context, email, name string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	z.mu.RLock()
	u, ok := z.usersByEmail[email]
	z.mu.RUnlock()
	if ok {
		return *u, nil
	}
	raw, err := z.Setting("default_root_role")
	if err != nil {
		return User{}, err
	}
	var role string
	if err := json.Unmarshal(raw, &role); err != nil {
		role = "viewer"
	}
	return z.CreateUser(ctx, email, name, "", role)
}

func (z *Authz) CreateServiceAccount(ctx context.Context, name, rootRole string) (ServiceAccount, error) {
	if !z.RootRoleExists(rootRole) {
		return ServiceAccount{}, fmt.Errorf("%w: invalid root role", storeErrInvalid)
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if role, ok := z.roles[rootRole]; !ok || role.Type != "root" {
		return ServiceAccount{}, fmt.Errorf("%w: invalid root role", storeErrInvalid)
	}
	if err := z.mayGrantRootRoleLocked(ctx, rootRole); err != nil {
		return ServiceAccount{}, err
	}
	if err := z.validServiceAccountNameLocked(name, 0); err != nil {
		return ServiceAccount{}, err
	}
	now := z.now().UnixMilli()
	var created ServiceAccount
	err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO service_accounts(name,root_role,created_at) VALUES(?,?,?)`, name, rootRole, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		created = ServiceAccount{ID: id, Name: name, RootRole: rootRole, CreatedAt: time.UnixMilli(now)}
		data, err := json.Marshal(created)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "service_account.created", Target: name, Data: data})
	})
	if err != nil {
		return ServiceAccount{}, err
	}
	z.serviceAccounts[created.ID] = &created
	return created, nil
}

func (z *Authz) UpdateServiceAccount(ctx context.Context, id int64, u ServiceAccountUpdate) (ServiceAccount, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	cur, ok := z.serviceAccounts[id]
	if !ok {
		return ServiceAccount{}, fmt.Errorf("%w: service account %d", storeErrNotFound, id)
	}
	next := *cur
	if u.Name != nil {
		if err := z.validServiceAccountNameLocked(*u.Name, id); err != nil {
			return ServiceAccount{}, err
		}
		next.Name = *u.Name
	}
	if u.RootRole != nil && *u.RootRole != cur.RootRole {
		if role, ok := z.roles[*u.RootRole]; !ok || role.Type != "root" {
			return ServiceAccount{}, fmt.Errorf("%w: invalid root role", storeErrInvalid)
		}
		if err := z.mayGrantRootRoleLocked(ctx, *u.RootRole); err != nil {
			return ServiceAccount{}, err
		}
		next.RootRole = *u.RootRole
	}
	before, err := json.Marshal(*cur)
	if err != nil {
		return ServiceAccount{}, err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return ServiceAccount{}, err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE service_accounts SET name=?,root_role=? WHERE id=?`, next.Name, next.RootRole, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "service_account.updated", Target: next.Name, Before: before, Data: data})
	}); err != nil {
		return ServiceAccount{}, err
	}
	*cur = next
	return next, nil
}

func (z *Authz) validServiceAccountNameLocked(name string, id int64) error {
	if name == "" || len(name) > 64 {
		return fmt.Errorf("%w: invalid service account name", storeErrInvalid)
	}
	for _, s := range z.serviceAccounts {
		if s.ID != id && strings.EqualFold(s.Name, name) {
			return fmt.Errorf("%w: service account %s", storeErrConflict, name)
		}
	}
	return nil
}

func (z *Authz) ServiceAccounts() []ServiceAccount {
	z.mu.RLock()
	defer z.mu.RUnlock()
	out := make([]ServiceAccount, 0, len(z.serviceAccounts))
	for _, s := range z.serviceAccounts {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (z *Authz) ServiceAccount(id int64) (ServiceAccount, bool) {
	z.mu.RLock()
	defer z.mu.RUnlock()
	s, ok := z.serviceAccounts[id]
	if !ok {
		return ServiceAccount{}, false
	}
	return *s, true
}

func (z *Authz) DeleteServiceAccount(ctx context.Context, id int64, inTx ...func(*sql.Tx) error) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	account, ok := z.serviceAccounts[id]
	if !ok {
		return fmt.Errorf("%w: service account %d", storeErrNotFound, id)
	}
	before, err := json.Marshal(*account)
	if err != nil {
		return err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM service_accounts WHERE id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE principal_type='service_account' AND principal_id=?`, fmt.Sprintf("%d", id)); err != nil {
			return err
		}
		for _, fn := range inTx {
			if err := fn(tx); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Type: "service_account.deleted", Target: account.Name, Before: before})
	}); err != nil {
		return err
	}
	delete(z.serviceAccounts, id)
	for project, items := range z.assign {
		z.assign[project] = filterAssignments(items, func(a Assignment) bool {
			return a.PrincipalType != "service_account" || a.PrincipalID != fmt.Sprintf("%d", id)
		})
	}
	return nil
}

func (z *Authz) dropSessionsLocked(userID int64) {
	for hash, s := range z.sessions {
		if s.UserID == userID {
			delete(z.sessions, hash)
		}
	}
}

var errWrongPassword = errors.New("wrong password")

func (z *Authz) checkPassword(ctx context.Context, email, password, network string) (User, error) {
	leave, err := z.throttle.enter(network)
	if err != nil {
		return User{}, err
	}
	defer leave()
	select {
	case z.passwordChecks <- struct{}{}:
		defer func() { <-z.passwordChecks }()
	case <-ctx.Done():
		return User{}, ctx.Err()
	}
	if err := z.throttle.attempt(loginKey(email, network), z.now()); err != nil {
		return User{}, err
	}
	var u User
	z.mu.RLock()
	known, exists := z.usersByEmail[email]
	if exists {
		u = *known
	}
	z.mu.RUnlock()
	hash, usable := u.passwordHash, exists && !u.Disabled && len(u.passwordHash) > 0
	if !usable {
		if hash, err = z.unusableHash(); err != nil {
			return User{}, err
		}
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || !usable {
		return u, errWrongPassword
	}
	return u, nil
}

func (z *Authz) Login(ctx context.Context, email, password, ip, userAgent string) (string, User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	network := loginNetwork(ip)
	u, err := z.checkPassword(ctx, email, password, network)
	var userID *int64
	if u.ID != 0 {
		userID = &u.ID
	}
	if errors.Is(err, errWrongPassword) {
		const generic = "invalid email or password"
		z.recordLogin(ctx, email, userID, "password", false, generic, ip, userAgent)
		return "", User{}, fmt.Errorf("%w: %s", ErrUnauthorized, generic)
	}
	if err != nil {
		return "", User{}, err
	}
	token, err := z.createSession(ctx, u.ID, u.passwordHash, ip, userAgent)
	if err != nil {
		return "", User{}, err
	}
	z.throttle.clear(loginKey(email, network))
	z.recordLogin(ctx, email, userID, "password", true, "", ip, userAgent)
	return token, u, nil
}

func (z *Authz) ChangePassword(ctx context.Context, userID int64, current, next, ip, userAgent string) (string, error) {
	if err := validPassword(next); err != nil {
		return "", err
	}
	z.mu.RLock()
	known, ok := z.usersByID[userID]
	var u User
	if ok {
		u = *known
	}
	z.mu.RUnlock()
	if len(u.passwordHash) == 0 {
		return "", fmt.Errorf("%w: this account has no password", storeErrInvalid)
	}
	email, network := u.Email, loginNetwork(ip)
	u, err := z.checkPassword(ctx, email, current, network)
	if errors.Is(err, errWrongPassword) {
		z.recordLogin(ctx, email, &userID, "password", false, "wrong current password", ip, userAgent)
		return "", fmt.Errorf("%w: the current password is wrong", ErrForbidden)
	}
	if err != nil {
		return "", err
	}
	hash, err := hashPassword(next)
	if err != nil {
		return "", err
	}
	token, s, err := z.newSession(u.ID, ip, userAgent)
	if err != nil {
		return "", err
	}
	if err := z.replacePassword(ctx, u, hash, s); err != nil {
		return "", err
	}
	z.throttle.clear(loginKey(email, network))
	return token, nil
}

func (z *Authz) replacePassword(ctx context.Context, checked User, hash []byte, s session) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	cur, ok := z.usersByID[checked.ID]
	if !ok || cur.Disabled || !bytes.Equal(cur.passwordHash, checked.passwordHash) {
		return fmt.Errorf("%w: the account changed in the meantime", storeErrConflict)
	}
	data, err := json.Marshal(*cur)
	if err != nil {
		return err
	}
	if err := audit.WithTx(ctx, z.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=?`, string(hash), cur.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, cur.ID); err != nil {
			return err
		}
		if err := insertSession(ctx, tx, s); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "user.updated", Target: cur.Email, Before: data, Data: data})
	}); err != nil {
		return err
	}
	cur.passwordHash = hash
	z.dropSessionsLocked(cur.ID)
	z.sessions[s.TokenHash] = s
	return nil
}

func (z *Authz) CreateSession(ctx context.Context, userID int64, ip, userAgent string) (string, error) {
	return z.createSession(ctx, userID, nil, ip, userAgent)
}

func (z *Authz) newSession(userID int64, ip, userAgent string) (string, session, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", session{}, err
	}
	token := hex.EncodeToString(random)
	sum := sha256.Sum256([]byte(token))
	return token, session{TokenHash: hex.EncodeToString(sum[:]), UserID: userID, ExpiresAt: z.now().Add(12 * time.Hour), IP: ip, UserAgent: userAgent}, nil
}

func insertSession(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, s session) error {
	_, err := db.ExecContext(ctx, `INSERT INTO sessions(token_hash,user_id,expires_at,ip,user_agent) VALUES(?,?,?,?,?)`,
		s.TokenHash, s.UserID, s.ExpiresAt.UnixMilli(), s.IP, s.UserAgent)
	return err
}

func (z *Authz) createSession(ctx context.Context, userID int64, checkedHash []byte, ip, userAgent string) (string, error) {
	token, s, err := z.newSession(userID, ip, userAgent)
	if err != nil {
		return "", err
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	u, ok := z.usersByID[userID]
	if !ok || u.Disabled {
		return "", fmt.Errorf("%w: disabled or unknown user", ErrUnauthorized)
	}
	if checkedHash != nil && !bytes.Equal(checkedHash, u.passwordHash) {
		return "", fmt.Errorf("%w: the password changed during sign-in", ErrUnauthorized)
	}
	if err := insertSession(ctx, z.db, s); err != nil {
		return "", err
	}
	z.sessions[s.TokenHash] = s
	return token, nil
}

func (z *Authz) PrincipalForSession(token string) (Principal, bool) {
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])
	z.mu.RLock()
	s, ok := z.sessions[hash]
	if !ok {
		z.mu.RUnlock()
		return Principal{}, false
	}
	u, ok := z.usersByID[s.UserID]
	if !ok || u.Disabled || z.now().After(s.ExpiresAt) {
		z.mu.RUnlock()
		return Principal{}, false
	}
	p := Principal{Kind: "user", ID: fmt.Sprintf("%d", u.ID), Name: u.Name, KeyType: KeyAdmin, UserID: u.ID, RootRole: u.RootRole, At: z.now()}
	z.mu.RUnlock()
	return p, true
}

func (z *Authz) Logout(ctx context.Context, token string) {
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])
	z.mu.Lock()
	delete(z.sessions, hash)
	_, _ = z.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, hash)
	z.mu.Unlock()
}

func (z *Authz) recordLogin(ctx context.Context, email string, userID *int64, method string, ok bool, reason, ip, userAgent string) {
	_, _ = z.db.ExecContext(ctx, `INSERT INTO login_events(at,email,user_id,method,ok,reason,ip,user_agent) VALUES(?,?,?,?,?,?,?,?)`,
		z.now().UnixMilli(), email, userID, method, boolInt(ok), reason, ip, userAgent)
}

func (z *Authz) RecordOIDCLogin(ctx context.Context, email string, userID *int64, ok bool, reason, ip, userAgent string) {
	z.recordLogin(ctx, email, userID, "oidc", ok, reason, ip, userAgent)
}

func (z *Authz) LoginEvents(limit int) []LoginEvent {
	if limit <= 0 {
		limit = 50
	}
	rows, err := z.db.Query(`SELECT id,at,email,user_id,method,ok,reason,ip,user_agent FROM login_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return []LoginEvent{}
	}
	defer rows.Close()
	out := make([]LoginEvent, 0)
	for rows.Next() {
		var e LoginEvent
		var at int64
		var userID sql.NullInt64
		var ok int
		if err := rows.Scan(&e.ID, &at, &e.Email, &userID, &e.Method, &ok, &e.Reason, &e.IP, &e.UserAgent); err != nil {
			continue
		}
		e.At = time.UnixMilli(at)
		if userID.Valid {
			id := userID.Int64
			e.UserID = &id
		}
		e.OK = ok != 0
		out = append(out, e)
	}
	return out
}
