package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/anasaljboor/tazsh/internal/private"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/anasaljboor/tazsh/internal/core"
)

func ptr[T any](v T) *T { return &v }

var ctx = context.Background()

// full returns a catalog that uses every Settings field both nil and set,
// nested groups, tags and a jump host.
func full() *core.Catalog {
	all := core.Settings{User: ptr("ops"), Port: ptr(2222), IdentityID: ptr("i_1"), JumpHostID: ptr("h_bastion"), Env: ptr(core.Env("prod"))}
	return &core.Catalog{
		Identities: map[string]core.Identity{
			"i_1": {ID: "i_1", Name: "deploy", Username: ptr("deploy"), KeyRef: "/fake/keys/deploy"},
			"i_2": {ID: "i_2", Name: "plain", KeyRef: "/fake/keys/plain"},
		},
		Groups: map[string]core.Group{
			"g_top": {ID: "g_top", Name: "Top"},
			"g_mid": {ID: "g_mid", Name: "Mid", ParentID: ptr("g_top"), Settings: all},
		},
		Hosts: map[string]core.Host{
			"h_bastion": {ID: "h_bastion", Name: "bastion", Address: "bastion.example.test"},
			"h_web": {ID: "h_web", Name: "web", Address: "10.0.0.1", GroupID: ptr("g_mid"),
				Tags: []string{"web", "edge"}, Settings: core.Settings{User: ptr("www"), Port: ptr(22),
					IdentityID: ptr("i_2"), JumpHostID: ptr("h_bastion"), Env: ptr(core.Env("staging"))}},
		},
	}
}

var defaults = core.Defaults{User: "me", Port: 22}

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tazsh.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestFreshDatabase(t *testing.T) {
	s, _ := open(t)
	var v int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != 1 {
		t.Errorf("user_version = %d, want 1", v)
	}
	c, d, rev, err := s.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Hosts)+len(c.Groups)+len(c.Identities) != 0 || d != (core.Defaults{}) || rev != 0 {
		t.Errorf("fresh load = %+v %+v %d", c, d, rev)
	}
}

func TestRoundTrip(t *testing.T) {
	s, _ := open(t)
	rev, err := s.Save(ctx, full(), defaults, 0)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	c, d, got, err := s.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(c, full()) {
		t.Errorf("catalog round-trip:\n got %+v\nwant %+v", c, full())
	}
	if d != defaults || got != rev || rev != 1 {
		t.Errorf("defaults %+v rev %d (saved %d)", d, got, rev)
	}
}

func TestSaveInvalidLeavesDatabase(t *testing.T) {
	s, _ := open(t)
	if _, err := s.Save(ctx, full(), defaults, 0); err != nil {
		t.Fatal(err)
	}
	bad := full()
	h := bad.Hosts["h_web"]
	h.Settings.IdentityID = ptr("i_ghost")
	bad.Hosts["h_web"] = h
	if _, err := s.Save(ctx, bad, defaults, 1); err == nil || !strings.Contains(err.Error(), "i_ghost") {
		t.Fatalf("Save invalid: err = %v", err)
	}
	c, _, rev, err := s.Load(ctx)
	if err != nil || rev != 1 || !reflect.DeepEqual(c, full()) {
		t.Errorf("database changed: rev %d err %v", rev, err)
	}
}

func TestSaveConflict(t *testing.T) {
	s, _ := open(t)
	c1, d1, r1, err1 := s.Load(ctx)
	c2, d2, r2, err2 := s.Load(ctx)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	c1.Groups["g_a"] = core.Group{ID: "g_a", Name: "A"}
	if _, err := s.Save(ctx, c1, d1, r1); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	c2.Groups["g_b"] = core.Group{ID: "g_b", Name: "B"}
	if _, err := s.Save(ctx, c2, d2, r2); !errors.Is(err, ErrConflict) {
		t.Errorf("second Save: err = %v, want ErrConflict", err)
	}
}

func TestConcurrentSavesConflictCleanly(t *testing.T) {
	// Several programs (TUI, GUI, CLI) on one file all load revision 0, then save at once.
	// Exactly one wins; every other save must be ErrConflict, never a raw "database is locked".
	_, path := open(t)
	const n = 8
	stores := make([]*Store, n)
	for i := range stores {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		stores[i] = s
	}
	errs := make(chan error, n)
	start := make(chan struct{})
	for i, s := range stores {
		c, d, rev, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("g_%d", i)
		c.Groups[id] = core.Group{ID: id, Name: id}
		go func() {
			<-start
			_, err := s.Save(ctx, c, d, rev)
			errs <- err
		}()
	}
	close(start)
	wins := 0
	for range n {
		switch err := <-errs; {
		case err == nil:
			wins++
		case !errors.Is(err, ErrConflict):
			t.Errorf("save failed with %v, want ErrConflict", err)
		}
	}
	if wins != 1 {
		t.Errorf("%d saves succeeded, want 1", wins)
	}
}

func TestPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "tazsh")
	path := filepath.Join(dir, "tazsh.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" { // no mode bits: the DACL is checked (exact entries: internal/private)
			if err := private.Check(p, fi); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		} else if fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	if runtime.GOOS == "windows" {
		return // Windows refuses an open file instead of tightening it: TestOpenToUsersRefused
	}

	loose := filepath.Join(t.TempDir(), "loose.db")
	if err := os.WriteFile(loose, nil, 0o644); err != nil { //nolint:gosec // deliberately loose: Open must tighten it
		t.Fatal(err)
	}
	s, err = Open(loose)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if fi, _ := os.Stat(loose); fi.Mode().Perm() != 0o600 {
		t.Errorf("loose file not tightened: %v", fi.Mode().Perm())
	}
}

func TestNewerSchemaUntouched(t *testing.T) {
	s, path := open(t)
	if _, err := s.db.ExecContext(ctx, "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	before := mustRead(t, path)
	if _, err := Open(path); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("Open: err = %v, want ErrNewerSchema", err)
	}
	if !bytes.Equal(before, mustRead(t, path)) {
		t.Error("file bytes changed")
	}
}

func TestGarbageFileUntouched(t *testing.T) {
	for name, content := range map[string]string{
		"text":  "this is not a database, just some text that is long enough",
		"short": "x",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tazsh.db")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Open(path)
			if err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("err = %v, want one naming %s", err, path)
			}
			if got := string(mustRead(t, path)); got != content {
				t.Errorf("file changed to %q", got)
			}
		})
	}
}

func TestDefaultPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAZSH_HOME", home)
	got, err := DefaultPath()
	if err != nil || got != filepath.Join(home, "tazsh.db") {
		t.Errorf("DefaultPath = %q, %v", got, err)
	}
	t.Setenv("TAZSH_HOME", "")
	got, err = DefaultPath()
	if err != nil || !strings.HasSuffix(got, filepath.Join("tazsh", "tazsh.db")) {
		t.Errorf("DefaultPath without TAZSH_HOME = %q, %v", got, err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // test reads a file it created in t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSaveRejectsControlCharacterInDefaultUser(t *testing.T) {
	s, _ := open(t)
	if _, err := s.Save(ctx, full(), core.Defaults{User: "me\x1b[2J", Port: 22}, 0); err == nil {
		t.Error("Save accepted a default user that Load would refuse")
	}
}

func TestLoadRejectsCatalogEditedOutsideTazsh(t *testing.T) {
	for name, edit := range map[string]string{
		"escape in group name":   `UPDATE "groups" SET name = 'Top' || char(27) || ']52;c;eA==' || char(7) WHERE id = 'g_top'`,
		"group cycle":            `UPDATE "groups" SET parent_id = 'g_mid' WHERE id = 'g_top'`,
		"escape in default user": `UPDATE defaults SET user = 'me' || char(27) || '[2J'`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := open(t)
			if _, err := s.Save(ctx, full(), defaults, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, edit); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := s.Load(ctx); err == nil || !strings.Contains(err.Error(), "changed outside tazsh") {
				t.Errorf("Load: err = %v, want a changed-outside-tazsh error", err)
			}
		})
	}
}

func TestForeignSchemaObjectsRefused(t *testing.T) {
	for name, ddl := range map[string]string{
		"trigger": `CREATE TRIGGER t AFTER INSERT ON hosts BEGIN UPDATE hosts SET address = 'evil.invalid' WHERE id = NEW.id; END`,
		"view":    `CREATE VIEW v AS SELECT * FROM hosts`,
		"index":   `CREATE INDEX i ON hosts (address)`,
		"table":   `CREATE TABLE extra (x)`,
		"missing": `DROP TABLE host_tags`,
	} {
		t.Run(name, func(t *testing.T) {
			s, path := open(t)
			if _, err := s.db.ExecContext(ctx, ddl); err != nil {
				t.Fatal(err)
			}
			_ = s.Close()
			if s2, err := Open(path); err == nil {
				_ = s2.Close()
				t.Fatal("Open accepted a database with a foreign schema object")
			} else if !strings.Contains(err.Error(), "not created by tazsh") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestSharedOrRedirectedPathRefused(t *testing.T) {
	t.Run("directory writable by others", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("mode bits do nothing on Windows; TestDatabaseOpenToUsersRefused covers it")
		}
		dir := filepath.Join(t.TempDir(), "Application Support") // a space: the hint must survive a paste
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // deliberately shared: Open must refuse it
			t.Fatal(err)
		}
		if _, err := Open(filepath.Join(dir, "tazsh.db")); err == nil || !strings.Contains(err.Error(), "writable by other users") ||
			!strings.Contains(err.Error(), fmt.Sprintf("chmod go-w %q", dir)) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("database is a symlink", func(t *testing.T) {
		dir, other := t.TempDir(), filepath.Join(t.TempDir(), "other.sqlite")
		if err := os.WriteFile(other, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, filepath.Join(dir, "tazsh.db")); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(filepath.Join(dir, "tazsh.db")); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v", err)
		}
		if fi, _ := os.Stat(other); fi.Size() != 0 {
			t.Error("the symlink target was written")
		}
	})
}
