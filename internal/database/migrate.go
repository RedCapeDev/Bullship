package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// migration is one schema step. Steps are append-only: never edit an element
// once released; PRAGMA user_version records how many have run.
type migration func(tx *sql.Tx) error

var migrations = []migration{migration0, migration1, migration2, migration3, migration4, migration5, migration6, migration7, migration8, migration9, migration10, migration11, migration12, migration13, migration14, migration15, migration16, migration17, migration18, migration19, migration20, migration21}

func migrate(db *sql.DB) error { return runMigrations(db, migrations) }

// runMigrations applies every pending step in one transaction.
func runMigrations(db *sql.DB, steps []migration) error {
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var v int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > len(steps) {
		return fmt.Errorf("database schema version %d is newer than this binary (%d)", v, len(steps))
	}
	if v == 0 {
		legacy, err := legacyM1(tx)
		if err != nil {
			return err
		}
		if legacy {
			v = 1 // M1 database: step 0 already happened
		}
	}
	for i := v; i < len(steps); i++ {
		if err := steps[i](tx); err != nil {
			return fmt.Errorf("migration %d: %w", i, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(steps))); err != nil {
		return err
	}
	return tx.Commit()
}

// legacyM1 reports a database created by M1 (before user_version was used).
func legacyM1(tx *sql.Tx) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('flags','environments')`).Scan(&n)
	return n == 2, err
}

// flags.enabled/def/rules are legacy columns (pre-environments): kept, read only by the seed.
const ddl = `
CREATE TABLE IF NOT EXISTS flags (
	key         TEXT PRIMARY KEY,
	description TEXT NOT NULL DEFAULT '',
	enabled     INTEGER NOT NULL DEFAULT 0,
	def         TEXT NOT NULL DEFAULT 'false',
	rules       TEXT NOT NULL DEFAULT '[]'
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS environments (
	key  TEXT PRIMARY KEY,
	name TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS flag_env (
	flag_key TEXT NOT NULL,
	env_key  TEXT NOT NULL,
	enabled  INTEGER NOT NULL DEFAULT 0,
	def      TEXT NOT NULL DEFAULT 'false',
	rules    TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (flag_key, env_key)
) WITHOUT ROWID;`

// migration1 adds projects and flags.project.
func migration1(tx *sql.Tx) error {
	for _, q := range []string{
		`CREATE TABLE projects(key TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '') WITHOUT ROWID`,
		`INSERT INTO projects VALUES('default','Default','')`,
		`ALTER TABLE flags ADD COLUMN project TEXT NOT NULL DEFAULT 'default'`,
		`CREATE INDEX flags_project ON flags(project)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// migration2 adds API keys.
func migration2(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS api_keys (
		id          TEXT PRIMARY KEY,
		name        TEXT NOT NULL,
		type        TEXT NOT NULL,
		env         TEXT NOT NULL DEFAULT '',
		projects    TEXT NOT NULL,
		prefix      TEXT NOT NULL,
		hash        TEXT NOT NULL UNIQUE,
		created_at  INTEGER NOT NULL,
		last_used_at INTEGER,
		revoked_at  INTEGER
	) WITHOUT ROWID`)
	return err
}

func migration3(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE pipelines (
	id         TEXT PRIMARY KEY,
	project    TEXT NOT NULL,
	name       TEXT NOT NULL,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE pipeline_versions (
	pipeline_id TEXT NOT NULL,
	version     INTEGER NOT NULL,
	graph       TEXT NOT NULL,
	author      TEXT NOT NULL,
	created_at  INTEGER NOT NULL,
	PRIMARY KEY (pipeline_id, version)
);
CREATE TABLE runs (
	id            TEXT PRIMARY KEY,
	pipeline_id   TEXT NOT NULL,
	version       INTEGER NOT NULL,
	parent_run_id TEXT NOT NULL DEFAULT '',
	parent_node   TEXT NOT NULL DEFAULT '',
	params        TEXT NOT NULL,
	status        TEXT NOT NULL,
	actor         TEXT NOT NULL,
	created_at    INTEGER NOT NULL,
	started_at    INTEGER,
	finished_at   INTEGER,
	error         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX runs_pipeline_created ON runs(pipeline_id, created_at);
CREATE INDEX runs_status ON runs(status);
CREATE TABLE run_steps (
	run_id      TEXT NOT NULL,
	node_id     TEXT NOT NULL,
	status      TEXT NOT NULL,
	job_name    TEXT NOT NULL DEFAULT '',
	output      TEXT NOT NULL DEFAULT '{}',
	log         TEXT NOT NULL DEFAULT '',
	started_at  INTEGER,
	finished_at INTEGER,
	error       TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (run_id, node_id)
);
CREATE TABLE releases (
	pipeline_id TEXT NOT NULL,
	env         TEXT NOT NULL,
	version     TEXT NOT NULL,
	run_id      TEXT NOT NULL,
	at          INTEGER NOT NULL,
	PRIMARY KEY (pipeline_id, env, at)
);
CREATE TABLE events (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	at         INTEGER NOT NULL,
	actor_id   TEXT NOT NULL,
	actor_name TEXT NOT NULL,
	type       TEXT NOT NULL,
	target     TEXT NOT NULL,
	data       TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX events_type_at ON events(type, at);
CREATE INDEX events_target_at ON events(target, at);`)
	return err
}

func migration4(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE segments (
		key         TEXT PRIMARY KEY,
		name        TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		project     TEXT NOT NULL DEFAULT '',
		conditions  TEXT NOT NULL
	) WITHOUT ROWID`)
	return err
}

func migration5(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL UNIQUE COLLATE NOCASE,
	name TEXT NOT NULL,
	root_role TEXT NOT NULL,
	password_hash TEXT,
	disabled INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT ''
) WITHOUT ROWID;
CREATE TABLE service_accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	root_role TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE login_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at INTEGER NOT NULL,
	email TEXT NOT NULL,
	user_id INTEGER,
	method TEXT NOT NULL,
	ok INTEGER NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX login_events_at ON login_events(at);
CREATE TABLE settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
) WITHOUT ROWID;
ALTER TABLE api_keys ADD COLUMN service_account_id INTEGER NOT NULL DEFAULT 0`)
	return err
}

func migration6(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE roles (
	key TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	type TEXT NOT NULL CHECK(type IN ('root','project')),
	builtin INTEGER NOT NULL DEFAULT 0,
	grants TEXT NOT NULL DEFAULT '[]'
) WITHOUT ROWID;
CREATE TABLE groups (
	key TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	oidc_claim_value TEXT NOT NULL DEFAULT ''
) WITHOUT ROWID;
CREATE TABLE group_members (
	group_key TEXT NOT NULL,
	user_id INTEGER NOT NULL,
	PRIMARY KEY(group_key, user_id)
) WITHOUT ROWID;
CREATE TABLE assignments (
	project TEXT NOT NULL,
	principal_type TEXT NOT NULL,
	principal_id TEXT NOT NULL,
	role TEXT NOT NULL,
	PRIMARY KEY(project, principal_type, principal_id, role)
) WITHOUT ROWID;
ALTER TABLE projects ADD COLUMN visibility TEXT NOT NULL DEFAULT 'open';
INSERT INTO roles(key,name,type,builtin,grants) VALUES
('admin','Administrator','root',1,'[{"perm":"flag.create"},{"perm":"flag.update"},{"perm":"flag.delete"},{"perm":"state.write"},{"perm":"project.manage"},{"perm":"env.manage"},{"perm":"segment.manage"},{"perm":"apikey.manage"},{"perm":"user.manage"},{"perm":"changerequest.approve"},{"perm":"audit.read"}]'),
('editor','Editor','root',1,'[{"perm":"flag.create"},{"perm":"flag.update"},{"perm":"flag.delete"},{"perm":"state.write"},{"perm":"segment.manage"}]'),
('viewer','Viewer','root',1,'[]')`)
	return err
}

func migration7(tx *sql.Tx) error {
	_, err := tx.Exec(`
ALTER TABLE events ADD COLUMN actor_type TEXT NOT NULL DEFAULT 'system';
ALTER TABLE events ADD COLUMN project TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN env TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN flag TEXT NOT NULL DEFAULT '';
CREATE INDEX events_project_at ON events(project, at);
CREATE INDEX events_env_at ON events(env, at);
CREATE INDEX events_flag_at ON events(flag, at);`)
	return err
}

func migration8(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE jobs (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	kind    TEXT NOT NULL,
	ref     TEXT NOT NULL,
	due_at  INTEGER NOT NULL,
	state   TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','done','failed','cancelled')),
	error   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX jobs_due ON jobs(state, due_at);`)
	return err
}

func migration9(tx *sql.Tx) error {
	_, err := tx.Exec(`
ALTER TABLE events ADD COLUMN before_state TEXT;
ALTER TABLE events ADD COLUMN ip TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
CREATE INDEX events_flag_id ON events(flag, id);
CREATE INDEX events_project_id ON events(project, id);
CREATE INDEX events_env_id ON events(env, id);`)
	return err
}

func migration10(tx *sql.Tx) error {
	_, err := tx.Exec(`
ALTER TABLE flag_env ADD COLUMN version INTEGER NOT NULL DEFAULT 0;
UPDATE flag_env SET version=1;
CREATE TABLE cr_settings (
	project TEXT NOT NULL,
	env TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 0,
	required_approvals INTEGER NOT NULL DEFAULT 1 CHECK(required_approvals >= 1),
	PRIMARY KEY(project, env)
) WITHOUT ROWID;
CREATE TABLE change_requests (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project TEXT NOT NULL,
	env TEXT NOT NULL,
	title TEXT NOT NULL,
	state TEXT NOT NULL,
	author_id INTEGER NOT NULL DEFAULT 0,
	changes TEXT NOT NULL,
	approvals TEXT NOT NULL DEFAULT '[]',
	scheduled_at TEXT,
	job_id INTEGER,
	error TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX change_requests_env ON change_requests(project, env, state);`)
	return err
}

func migration11(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE flag_env_versions (
	flag_key TEXT NOT NULL,
	env_key  TEXT NOT NULL,
	version  INTEGER NOT NULL,
	PRIMARY KEY(flag_key, env_key)
) WITHOUT ROWID;
CREATE TABLE deleted_flags (
	flag_key TEXT PRIMARY KEY,
	project  TEXT NOT NULL
) WITHOUT ROWID;
ALTER TABLE change_requests ADD COLUMN segments TEXT NOT NULL DEFAULT '{}';`)
	return err
}

func migration12(tx *sql.Tx) error {
	if _, err := tx.Exec(`
CREATE TABLE eval_counts (
	hour   INTEGER NOT NULL,
	env    TEXT NOT NULL,
	flag   TEXT NOT NULL,
	reason TEXT NOT NULL,
	count  INTEGER NOT NULL,
	PRIMARY KEY(hour, env, flag, reason)
) WITHOUT ROWID;
CREATE INDEX eval_counts_flag ON eval_counts(flag, hour);
CREATE TABLE eval_counts_daily (
	day    INTEGER NOT NULL,
	env    TEXT NOT NULL,
	flag   TEXT NOT NULL,
	reason TEXT NOT NULL,
	count  INTEGER NOT NULL,
	PRIMARY KEY(day, env, flag, reason)
) WITHOUT ROWID;
CREATE INDEX eval_counts_daily_flag ON eval_counts_daily(flag, day);
ALTER TABLE flags ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;`); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE flags SET created_at=?`, time.Now().Unix())
	return err
}

func migration13(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE signal_endpoints (
	key        TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	token_hash TEXT NOT NULL,
	created_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE signals (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	endpoint    TEXT NOT NULL,
	received_at INTEGER NOT NULL,
	payload     TEXT NOT NULL
);
CREATE INDEX signals_endpoint ON signals(endpoint, id);`)
	return err
}

func migration14(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE action_sets (
	key                TEXT PRIMARY KEY,
	name               TEXT NOT NULL,
	endpoint           TEXT NOT NULL,
	filters            TEXT NOT NULL,
	actions            TEXT NOT NULL,
	service_account_id INTEGER NOT NULL,
	cooldown_seconds   INTEGER NOT NULL,
	enabled            INTEGER NOT NULL,
	last_fired_at      INTEGER
) WITHOUT ROWID;
CREATE TABLE action_runs (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	action_set TEXT NOT NULL,
	at         INTEGER NOT NULL,
	signal_id  INTEGER NOT NULL,
	status     TEXT NOT NULL,
	results    TEXT NOT NULL
);
CREATE INDEX action_runs_set ON action_runs(action_set, id);`)
	return err
}

func migration15(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE release_templates (
	key         TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	description TEXT NOT NULL,
	milestones  TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE release_plans (
	id                   INTEGER PRIMARY KEY AUTOINCREMENT,
	template             TEXT NOT NULL,
	project              TEXT NOT NULL,
	flag                 TEXT NOT NULL,
	env                  TEXT NOT NULL,
	current_idx          INTEGER NOT NULL,
	state                TEXT NOT NULL,
	reason               TEXT NOT NULL,
	safeguards           TEXT NOT NULL,
	milestones           TEXT NOT NULL,
	base                 TEXT NOT NULL,
	segments             TEXT NOT NULL,
	version              INTEGER NOT NULL,
	job_id               INTEGER,
	tripped              INTEGER NOT NULL,
	pending_cr           INTEGER,
	started_by           INTEGER NOT NULL,
	started_at           INTEGER NOT NULL,
	milestone_started_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX release_plans_unfinished ON release_plans(flag, env) WHERE state IN ('active','paused','awaiting_approval');
CREATE INDEX release_plans_target ON release_plans(flag, env, id);
CREATE INDEX release_plans_pending_cr ON release_plans(pending_cr) WHERE pending_cr IS NOT NULL;`)
	return err
}

func migration16(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE experiments (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	key        TEXT NOT NULL UNIQUE,
	name       TEXT NOT NULL,
	env        TEXT NOT NULL,
	flag       TEXT NOT NULL,
	rule       INTEGER NOT NULL,
	unit_attr  TEXT NOT NULL,
	control    INTEGER NOT NULL,
	variants   TEXT NOT NULL,
	metrics    TEXT NOT NULL,
	salt       BLOB NOT NULL,
	state      TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	started_at INTEGER,
	stopped_at INTEGER,
	shipped    INTEGER,
	shipping   INTEGER,
	ship_request INTEGER,
	mismatched INTEGER NOT NULL DEFAULT 0,
	purged     INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX experiments_running ON experiments(env, flag) WHERE state = 'running';
CREATE TABLE experiment_units (
	experiment INTEGER NOT NULL,
	unit       INTEGER NOT NULL,
	variant    INTEGER NOT NULL,
	exposed_at INTEGER NOT NULL,
	PRIMARY KEY(experiment, unit)
) WITHOUT ROWID;
CREATE TABLE experiment_values (
	experiment INTEGER NOT NULL,
	metric     INTEGER NOT NULL,
	unit       INTEGER NOT NULL,
	n          INTEGER NOT NULL,
	sum        REAL NOT NULL,
	PRIMARY KEY(experiment, metric, unit)
) WITHOUT ROWID;
CREATE TABLE experiment_totals (
	experiment INTEGER NOT NULL,
	metric     INTEGER NOT NULL,
	variant    INTEGER NOT NULL,
	units      INTEGER NOT NULL,
	converted  INTEGER NOT NULL,
	sum        REAL NOT NULL,
	sum_sq     REAL NOT NULL,
	PRIMARY KEY(experiment, metric, variant)
) WITHOUT ROWID;
CREATE TABLE experiment_pending (
	id          INTEGER PRIMARY KEY,
	experiment  INTEGER NOT NULL,
	metric      INTEGER NOT NULL,
	unit        INTEGER NOT NULL,
	value       REAL NOT NULL,
	at          INTEGER NOT NULL,
	received_at INTEGER NOT NULL
);
CREATE INDEX experiment_pending_unit ON experiment_pending(experiment, unit);
CREATE INDEX experiment_pending_received ON experiment_pending(received_at);
CREATE TABLE experiment_batches (
	id TEXT PRIMARY KEY,
	at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX experiment_batches_at ON experiment_batches(at);
CREATE TABLE experiment_purges (experiment INTEGER PRIMARY KEY);`)
	return err
}

func migration17(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE code_repos (
	name       TEXT PRIMARY KEY,
	branch     TEXT NOT NULL,
	commit_id  TEXT NOT NULL,
	scanned_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE code_repo_flags (
	repo       TEXT NOT NULL,
	flag       TEXT NOT NULL,
	branch     TEXT NOT NULL,
	commit_id  TEXT NOT NULL,
	scanned_at INTEGER NOT NULL,
	PRIMARY KEY(repo, flag)
) WITHOUT ROWID;
CREATE INDEX code_repo_flags_flag ON code_repo_flags(flag);
CREATE TABLE code_refs (
	repo TEXT NOT NULL,
	flag TEXT NOT NULL,
	path TEXT NOT NULL,
	line INTEGER NOT NULL,
	PRIMARY KEY(repo, flag, path, line)
) WITHOUT ROWID;
CREATE INDEX code_refs_flag ON code_refs(flag, repo);`)
	return err
}

func migration18(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE webhooks (
	key              TEXT PRIMARY KEY,
	url              TEXT NOT NULL,
	secret           TEXT NOT NULL,
	format           TEXT NOT NULL,
	events           TEXT NOT NULL,
	projects         TEXT NOT NULL,
	enabled          INTEGER NOT NULL,
	revision         INTEGER NOT NULL,
	created_at       INTEGER NOT NULL,
	cursor           INTEGER NOT NULL,
	skipped          INTEGER NOT NULL DEFAULT 0,
	failures         INTEGER NOT NULL DEFAULT 0,
	failing_since    INTEGER,
	next_attempt_at  INTEGER,
	last_delivery_at INTEGER,
	last_error       TEXT NOT NULL DEFAULT ''
) WITHOUT ROWID;`)
	return err
}

func migration19(tx *sql.Tx) error {
	_, err := tx.Exec(`
ALTER TABLE flags ADD COLUMN owner TEXT NOT NULL DEFAULT '';
ALTER TABLE flags ADD COLUMN purpose TEXT NOT NULL DEFAULT '';
ALTER TABLE flags ADD COLUMN remove_by TEXT NOT NULL DEFAULT '';`)
	return err
}

func migration20(tx *sql.Tx) error {
	_, err := tx.Exec(`
ALTER TABLE environments ADD COLUMN production INTEGER NOT NULL DEFAULT 0;
UPDATE environments SET production=1 WHERE key='production';`)
	return err
}

func migration21(tx *sql.Tx) error {
	_, err := tx.Exec(`
ALTER TABLE signal_endpoints ADD COLUMN old_token_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE signal_endpoints ADD COLUMN old_token_until INTEGER;`)
	return err
}

// migration0 is the M1 schema plus its one-shot seed: creates `production` and
// copies every pre-environment flag state into it (only while environments is empty).
func migration0(tx *sql.Tx) error {
	if _, err := tx.Exec(ddl); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM environments`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := tx.Exec(`INSERT INTO environments(key,name) VALUES('production','production')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO flag_env(flag_key,env_key,enabled,def,rules)
			SELECT key,'production',enabled,def,rules FROM flags`); err != nil {
			return err
		}
	}
	return nil
}
