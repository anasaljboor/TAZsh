package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/store"
)

const fixture = "testdata/hosts.conf"

// tazsh runs the CLI in-process against a fresh TAZSH_HOME.
func tazsh(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func home(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("TAZSH_HOME", h)
	return h
}

func TestUsage(t *testing.T) {
	home(t)
	for _, tt := range []struct {
		args []string
		code int
	}{
		{nil, 2},
		{[]string{"nope"}, 2},
		{[]string{"import"}, 2},
		{[]string{"import", "a", "b"}, 2},
		{[]string{"import", "--bogus", fixture}, 2},
		{[]string{"import", "--group", "", fixture}, 2},
		{[]string{"ls", "extra"}, 2},
		{[]string{"version"}, 0},
		{[]string{"import", "testdata/missing.conf"}, 1},
	} {
		if code, _, _ := tazsh(t, "", tt.args...); code != tt.code {
			t.Errorf("tazsh %v: exit %d, want %d", tt.args, code, tt.code)
		}
	}
}

func TestImportDryRunCreatesNothing(t *testing.T) {
	h := home(t)
	code, out, errOut := tazsh(t, "", "import", "--dry-run", fixture)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "added (3): bastion, web, db") || !strings.Contains(out, "dry run") {
		t.Errorf("report:\n%s", out)
	}
	if entries, _ := os.ReadDir(h); len(entries) != 0 {
		t.Errorf("dry run wrote %v", entries)
	}
}

func TestImportWarningsHaveLines(t *testing.T) {
	home(t)
	_, _, errOut := tazsh(t, "", "import", fixture)
	if !strings.Contains(errOut, fixture+":7: Host web: ForwardAgent is not imported") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

func TestImportThenLs(t *testing.T) {
	h := home(t)
	code, out, errOut := tazsh(t, "", "import", "--group", "Lab", fixture)
	if code != 0 {
		t.Fatalf("import exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "+tags web: #edge #eu\n") {
		t.Errorf("import report lacks the +tags line:\n%s", out)
	}
	markProd(t, filepath.Join(h, "tazsh.db"), "db")

	code, out, errOut = tazsh(t, "", "ls")
	if code != 0 {
		t.Fatalf("ls exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		"Lab/\n",
		"  db  postgres@10.0.0.2:5433  [PROD]  via Lab / bastion  #critical\n",
		"  web  deploy@10.0.0.1:22  via Lab / bastion  #edge #eu\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ls output lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "[PROD]") != 1 {
		t.Errorf("only db is prod:\n%s", out)
	}

	// Re-import from stdin: same hosts, nothing duplicated, prod mark kept.
	stdin, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ = tazsh(t, string(stdin), "import", "--group", "Lab", "-")
	if code != 0 || !strings.Contains(out, "unchanged (3)") {
		t.Errorf("re-import exit %d:\n%s", code, out)
	}
	if _, out, _ = tazsh(t, "", "ls"); strings.Count(out, "[PROD]") != 1 {
		t.Errorf("prod mark lost on re-import:\n%s", out)
	}
}

func TestLsWithoutDatabase(t *testing.T) {
	h := home(t)
	code, out, _ := tazsh(t, "", "ls")
	if code != 0 || !strings.Contains(out, "no hosts yet") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if entries, _ := os.ReadDir(h); len(entries) != 0 {
		t.Errorf("ls created %v", entries)
	}
}

func TestLsShowsUnresolvableHost(t *testing.T) {
	var out bytes.Buffer
	c := &core.Catalog{Hosts: map[string]core.Host{
		"h_a": {ID: "h_a", Name: "loop", Address: "10.0.0.1", Settings: core.Settings{JumpHostID: ptr("h_a")}},
	}}
	printTree(&out, c, core.Defaults{User: "me", Port: 22})
	if !strings.Contains(out.String(), "loop  error: ") {
		t.Errorf("output:\n%s", out.String())
	}
}

// markProd sets Env prod and a tag on one host, the way a later UI would.
func markProd(t *testing.T, path, name string) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	c, d, rev, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, h := range c.Hosts {
		if h.Name == name {
			h.Settings.Env = ptr(core.Env("prod"))
			h.Tags = []string{"critical"}
			c.Hosts[id] = h
		}
	}
	if _, err := s.Save(ctx, c, d, rev); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestImportNothingToImport(t *testing.T) {
	h := home(t)
	conf := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(conf, []byte("Include ~/.ssh/config.d/*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := tazsh(t, "", "import", conf)
	if code != 0 || out != "0 hosts found in "+conf+" (1 warning)\nnothing to import\n" {
		t.Errorf("exit %d, stdout %q", code, out)
	}
	if !strings.Contains(errOut, conf+":1: Include ~/.ssh/config.d/*: not followed") {
		t.Errorf("stderr %q", errOut)
	}
	if entries, _ := os.ReadDir(h); len(entries) != 0 {
		t.Errorf("import of nothing wrote %v", entries)
	}

	if _, out, _ := tazsh(t, "", "import", "--dry-run", conf); !strings.HasPrefix(out, "0 hosts found in "+conf+" (1 warning)\n") ||
		!strings.HasSuffix(out, "dry run: nothing saved\n") {
		t.Errorf("dry run stdout %q", out)
	}
	if _, out, _ := tazsh(t, "", "import", "--dry-run", fixture); !strings.HasPrefix(out, "3 hosts found in "+fixture+" (") {
		t.Errorf("summary for a real file: %q", out)
	}
}
