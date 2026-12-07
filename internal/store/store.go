// Package store keeps the catalog in a local SQLite database.
// It holds only what core holds: no key bytes, no passwords.
package store

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/private"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, registered as "sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	// ErrConflict means the catalog was saved by someone else since it was loaded.
	ErrConflict = errors.New("catalog changed since it was loaded")
	// ErrInvalid means Save refused a catalog that does not validate; nothing was written.
	ErrInvalid = errors.New("invalid catalog")
	// ErrNewerSchema means the database was written by a newer TAZsh; it is left untouched.
	ErrNewerSchema = errors.New("database was written by a newer version of TAZsh")
)

// Revision counts saves; Save only succeeds against the revision it was loaded at.
type Revision int64

// Store is an open catalog database.
type Store struct {
	db   *sql.DB
	path string
}

// DefaultPath is $TAZSH_HOME/tazsh.db, or tazsh/tazsh.db in the user config directory.
func DefaultPath() (string, error) {
	dir := os.Getenv("TAZSH_HOME")
	if dir == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("find config directory: %w", err)
		}
		dir = filepath.Join(cfg, "tazsh")
	}
	return filepath.Join(dir, "tazsh.db"), nil
}

// Open opens or creates the database at path and brings its schema up to date.
// A file that is not SQLite, or has a newer schema, is reported and never modified.
func Open(path string) (*Store, error) {
	// shortcut: '?' would be read as the start of driver options; quote the DSN if a user ever needs it.
	if strings.Contains(path, "?") {
		return nil, fmt.Errorf("open %s: path must not contain '?'", path)
	}
	if err := prepareDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := prepareFile(path); err != nil {
		return nil, err
	}
	// _txlock=immediate: take the write lock when a transaction starts, so a concurrent Save waits
	// and then sees the new revision (ErrConflict) instead of failing with "database is locked".
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1) // one writer; keeps the per-connection pragmas on every query
	s := &Store{db: db, path: path}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.checkSchema(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// checkSchema refuses a database whose schema differs from the one the migrations
// create: a trigger planted in the file would run inside every Save, after Validate.
func (s *Store) checkSchema(ctx context.Context) error {
	mem, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return fmt.Errorf("open %s: check schema: %w", s.path, err)
	}
	defer func() { _ = mem.Close() }()
	mem.SetMaxOpenConns(1) // one connection = one in-memory database
	if err := (&Store{db: mem, path: ":memory:"}).migrate(ctx); err != nil {
		return fmt.Errorf("open %s: check schema: %w", s.path, err)
	}
	want, err := schema(ctx, mem)
	if err != nil {
		return fmt.Errorf("open %s: check schema: %w", s.path, err)
	}
	got, err := schema(ctx, s.db)
	if err != nil {
		return fmt.Errorf("open %s: check schema: %w", s.path, err)
	}
	var foreign []string // added, changed or missing objects
	for k := range got {
		if v, ok := want[k]; !ok || got[k] != v {
			foreign = append(foreign, k)
		}
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			foreign = append(foreign, k)
		}
	}
	if len(foreign) > 0 {
		slices.Sort(foreign)
		return fmt.Errorf("open %s: the database has schema objects not created by tazsh (%s); refusing to use it",
			s.path, strings.Join(foreign, ", "))
	}
	return nil
}

// schema maps "type name" to the SQL of every object in sqlite_master.
func schema(ctx context.Context, db *sql.DB) (map[string]string, error) {
	m := map[string]string{}
	rows, err := db.QueryContext(ctx, "SELECT type || ' ' || name, coalesce(sql, '') FROM sqlite_master")
	if err != nil {
		return nil, fmt.Errorf("read schema: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("read schema: %w", err)
		}
		m[k] = v
	}
	return m, rows.Err() //nolint:wrapcheck // the callers wrap with the path
}

// prepareDir creates the database directory private to the user and refuses one that another
// user owns or can write: they could swap the database or its -wal and -shm files.
func prepareDir(dir string) error {
	if err := private.MkdirAll(dir); err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	return private.Check(dir, fi) //nolint:wrapcheck // its message names the directory and the fix
}

// prepareFile creates the file private to the user and checks that an existing one is a regular file
// you own, that others cannot write to, and is SQLite; on unix it removes others' read access.
// It never writes file contents.
func prepareFile(path string) error {
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("open %s: not a regular file (a symlink?); it was left untouched", path)
	}
	f, err := private.OpenFile(filepath.Clean(path), os.O_RDONLY|os.O_CREATE)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if err := private.Check(path, fi); err != nil {
		return err //nolint:wrapcheck // its message names the file and the fix
	}
	if fi.Size() > 0 {
		header := make([]byte, 16)
		if _, err := io.ReadFull(f, header); err != nil || !bytes.Equal(header, []byte("SQLite format 3\x00")) {
			return fmt.Errorf("open %s: not a TAZsh database (not an SQLite file); it was left untouched", path)
		}
	}
	if err := private.Tighten(f); err != nil {
		return fmt.Errorf("open %s: tighten permissions: %w", path, err)
	}
	return nil
}

// migrate applies the embedded migrations newer than PRAGMA user_version, in order.
func (s *Store) migrate(ctx context.Context) error {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("open %s: list migrations: %w", s.path, err)
	}
	slices.Sort(names)

	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("open %s: read schema version: %w", s.path, err)
	}
	if version > len(names) {
		return fmt.Errorf("open %s: schema version %d, this build knows %d: %w", s.path, version, len(names), ErrNewerSchema)
	}
	// Only after the version check: switching to WAL rewrites the file header.
	if _, err := s.db.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("open %s: enable WAL: %w", s.path, err)
	}
	for i := version; i < len(names); i++ {
		script, err := migrations.ReadFile(names[i])
		if err != nil {
			return fmt.Errorf("open %s: read %s: %w", s.path, names[i], err)
		}
		err = s.inTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, string(script)); err != nil {
				return err //nolint:wrapcheck // wrapped below with the migration name
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1))
			return err //nolint:wrapcheck // wrapped below with the migration name
		})
		if err != nil {
			return fmt.Errorf("open %s: apply %s: %w", s.path, names[i], err)
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close %s: %w", s.path, err)
	}
	return nil
}

// Load reads the whole catalog, the stored defaults (zero if never saved) and the current revision.
func (s *Store) Load(ctx context.Context) (*core.Catalog, core.Defaults, Revision, error) {
	c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	var d core.Defaults
	var rev Revision
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'revision'").Scan(&rev); err != nil {
			return fmt.Errorf("revision: %w", err)
		}
		err := tx.QueryRowContext(ctx, "SELECT user, port FROM defaults WHERE id = 1").Scan(&d.User, &d.Port)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("defaults: %w", err)
		}
		if err := scanAll(ctx, tx, "SELECT id, name, username, key_ref FROM identities", func(r *sql.Rows) error {
			var i core.Identity
			err := r.Scan(&i.ID, &i.Name, &i.Username, &i.KeyRef)
			c.Identities[i.ID] = i
			return err //nolint:wrapcheck // wrapped by scanAll
		}); err != nil {
			return err
		}
		if err := scanAll(ctx, tx, `SELECT id, name, parent_id, user, port, identity_id, jump_host_id, env FROM "groups"`, func(r *sql.Rows) error {
			var g core.Group
			st := &g.Settings
			err := r.Scan(&g.ID, &g.Name, &g.ParentID, &st.User, &st.Port, &st.IdentityID, &st.JumpHostID, &st.Env)
			c.Groups[g.ID] = g
			return err //nolint:wrapcheck // wrapped by scanAll
		}); err != nil {
			return err
		}
		if err := scanAll(ctx, tx, "SELECT id, name, address, group_id, user, port, identity_id, jump_host_id, env FROM hosts", func(r *sql.Rows) error {
			var h core.Host
			st := &h.Settings
			err := r.Scan(&h.ID, &h.Name, &h.Address, &h.GroupID, &st.User, &st.Port, &st.IdentityID, &st.JumpHostID, &st.Env)
			c.Hosts[h.ID] = h
			return err //nolint:wrapcheck // wrapped by scanAll
		}); err != nil {
			return err
		}
		return scanAll(ctx, tx, "SELECT host_id, tag FROM host_tags ORDER BY host_id, position", func(r *sql.Rows) error {
			var id, tag string
			if err := r.Scan(&id, &tag); err != nil {
				return err //nolint:wrapcheck // wrapped by scanAll
			}
			h := c.Hosts[id]
			h.Tags = append(h.Tags, tag)
			c.Hosts[id] = h
			return nil
		})
	})
	if err != nil {
		return nil, core.Defaults{}, 0, fmt.Errorf("load %s: %w", s.path, err)
	}
	// Save validated what it wrote, but the file may have been changed since (a restored
	// backup, a synced folder); the CLI relies on a valid catalog (bounded walks, safe output).
	if err := validate(c, d); err != nil {
		return nil, core.Defaults{}, 0, fmt.Errorf("load %s: the database was changed outside tazsh and is not valid: %w", s.path, err)
	}
	return c, d, rev, nil
}

// Save validates c and replaces the stored catalog and defaults with it in one
// transaction. It fails with ErrConflict if the database is no longer at base.
func (s *Store) Save(ctx context.Context, c *core.Catalog, d core.Defaults, base Revision) (Revision, error) {
	if err := validate(c, d); err != nil {
		return 0, fmt.Errorf("save %s: %w: %w", s.path, ErrInvalid, err)
	}
	next := base + 1
	// ponytail: whole-catalog replace; switch to per-row writes if saves ever get slow (thousands of hosts).
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var rev Revision
		if err := tx.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'revision'").Scan(&rev); err != nil {
			return fmt.Errorf("revision: %w", err)
		}
		if rev != base {
			return fmt.Errorf("loaded at revision %d, database is at %d: %w", base, rev, ErrConflict)
		}
		stmts := []struct {
			q    string
			args [][]any
		}{
			{`DELETE FROM host_tags; DELETE FROM hosts; DELETE FROM "groups"; DELETE FROM identities`, [][]any{nil}},
			{"INSERT INTO defaults (id, user, port) VALUES (1, ?, ?) ON CONFLICT (id) DO UPDATE SET user = excluded.user, port = excluded.port",
				[][]any{{d.User, d.Port}}},
			{"UPDATE meta SET value = ? WHERE key = 'revision'", [][]any{{next}}},
			{"INSERT INTO identities (id, name, username, key_ref) VALUES (?, ?, ?, ?)", rows(c.Identities, func(i core.Identity) []any {
				return []any{i.ID, i.Name, i.Username, i.KeyRef}
			})},
			{`INSERT INTO "groups" (id, name, parent_id, user, port, identity_id, jump_host_id, env) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				rows(c.Groups, func(g core.Group) []any {
					return append([]any{g.ID, g.Name, g.ParentID}, settingsArgs(g.Settings)...)
				})},
			{"INSERT INTO hosts (id, name, address, group_id, user, port, identity_id, jump_host_id, env) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
				rows(c.Hosts, func(h core.Host) []any {
					return append([]any{h.ID, h.Name, h.Address, h.GroupID}, settingsArgs(h.Settings)...)
				})},
			{"INSERT INTO host_tags (host_id, position, tag) VALUES (?, ?, ?)", tagRows(c.Hosts)},
		}
		for _, st := range stmts {
			for _, a := range st.args {
				if _, err := tx.ExecContext(ctx, st.q, a...); err != nil {
					return fmt.Errorf("write: %w", err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("save %s: %w", s.path, err)
	}
	return next, nil
}

func settingsArgs(s core.Settings) []any {
	return []any{s.User, s.Port, s.IdentityID, s.JumpHostID, s.Env}
}

func rows[T any](m map[string]T, args func(T) []any) [][]any {
	out := make([][]any, 0, len(m))
	for _, v := range m {
		out = append(out, args(v))
	}
	return out
}

func tagRows(hosts map[string]core.Host) [][]any {
	var out [][]any
	for _, h := range hosts {
		for i, tag := range h.Tags {
			out = append(out, []any{h.ID, i, tag})
		}
	}
	return out
}

// inTx runs fn in a transaction and commits it, or rolls back if fn fails.
func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func scanAll(ctx context.Context, tx *sql.Tx, q string, scan func(*sql.Rows) error) error {
	r, err := tx.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("query: %w", err)
	}
	defer func() { _ = r.Close() }()
	for r.Next() {
		if err := scan(r); err != nil {
			return fmt.Errorf("scan: %w", err)
		}
	}
	if err := r.Err(); err != nil {
		return fmt.Errorf("read rows: %w", err)
	}
	return nil
}

// validate checks what Save writes and Load returns: the catalog and the stored default user.
func validate(c *core.Catalog, d core.Defaults) error {
	err := core.Validate(c)
	if e := core.CheckText(d.User); e != nil {
		err = errors.Join(err, fmt.Errorf("default user %w", e))
	}
	return err //nolint:wrapcheck // callers wrap with the path
}
