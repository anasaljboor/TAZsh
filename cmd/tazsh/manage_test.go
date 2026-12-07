package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// ok runs a command that must succeed and returns its stdout.
func ok(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := tazsh(t, "", args...)
	if code != 0 {
		t.Fatalf("tazsh %v: exit %d\n%s", args, code, errOut)
	}
	return out
}

// fails runs a command that must exit with code and returns its stderr.
func fails(t *testing.T, code int, args ...string) string {
	t.Helper()
	got, _, errOut := tazsh(t, "", args...)
	if got != code {
		t.Fatalf("tazsh %v: exit %d, want %d\n%s", args, got, code, errOut)
	}
	return errOut
}

var idInHeader = regexp.MustCompile(`\(h_[a-z2-7]{26}\)`)

// show returns `host show` output with the host ID replaced by (ID).
func show(t *testing.T, ref string) string {
	t.Helper()
	return idInHeader.ReplaceAllString(ok(t, "host", "show", ref), "(ID)")
}

// acme builds the spec's example catalog with commands only.
func acme(t *testing.T) {
	t.Helper()
	home(t)
	key := filepath.Join(t.TempDir(), "id_acme")
	if err := os.WriteFile(key, []byte("fake key, never read"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok(t, "identity", "add", "k", "--key", key)
	ok(t, "group", "add", "acme", "--env", "prod", "--identity", "k")
	ok(t, "group", "add", "prod", "--parent", "acme", "--user", "deploy")
	ok(t, "host", "add", "bastion", "--address", "10.0.0.9", "--group", "acme")
	ok(t, "group", "edit", "acme", "--jump", "bastion")
	ok(t, "host", "add", "db-1", "--address", "10.0.0.5", "--group", "acme/prod", "--tag", "db", "--tag", "eu")
}

func TestHostShow(t *testing.T) {
	acme(t)
	want := `acme / prod / db-1   (ID)
  address   10.0.0.5
  user      deploy           from group acme / prod
  port      22               default
  identity  k                from group acme
  env       PROD             from group acme
  via       acme / bastion
  tags      #db #eu
`
	if got := show(t, "acme/prod/db-1"); got != want {
		t.Errorf("host show:\n%s\nwant:\n%s", got, want)
	}

	// The bastion inherits the group's jump host, which is itself: no via line (spec 001 rule).
	if got := show(t, "bastion"); strings.Contains(got, "via") || !strings.Contains(got, "acme / bastion   (ID)") {
		t.Errorf("host show bastion:\n%s", got)
	}

	ok(t, "host", "edit", "db-1", "--port", "2222")
	if got := show(t, "db-1"); !strings.Contains(got, "  port      2222             set on host\n") {
		t.Errorf("after --port 2222:\n%s", got)
	}
	ok(t, "host", "edit", "db-1", "--unset", "port")
	if got := show(t, "db-1"); !strings.Contains(got, "  port      22               default\n") {
		t.Errorf("after --unset port:\n%s", got)
	}

	ok(t, "host", "mv", "db-1", "--top")
	got := show(t, "db-1")
	for _, want := range []string{"db-1   (ID)\n", "  env       -\n", "  identity  -\n", "  user      " + app.OSPaths{}.User()} {
		if !strings.Contains(got, want) {
			t.Errorf("after mv --top, lacks %q:\n%s", want, got)
		}
	}
}

func TestBadFlagValues(t *testing.T) {
	acme(t)
	for _, tt := range []struct {
		args []string
		flag string
	}{
		{[]string{"host", "edit", "db-1", "--port", "0"}, "--port"},
		{[]string{"host", "edit", "db-1", "--port", "70000"}, "--port"},
		{[]string{"group", "add", "x", "--env", "live"}, "--env"},
		{[]string{"host", "edit", "db-1", "--user", "x", "--unset", "user"}, "--user"},
		{[]string{"host", "edit", "db-1", "--unset", "colour"}, "--unset"},
		{[]string{"host", "add", "x"}, "--address"},
		{[]string{"host", "add", "x", "--address", "1.2.3.4", "--tag", "a b"}, "--tag"},
		{[]string{"group", "edit", "acme", "--parent", "acme/prod", "--top"}, "--top"},
		{[]string{"identity", "edit", "k", "--unset", "key"}, "--unset"},
	} {
		if errOut := fails(t, 2, tt.args...); !strings.Contains(errOut, tt.flag) {
			t.Errorf("%v: stderr does not name %s:\n%s", tt.args, tt.flag, errOut)
		}
	}
}

func TestSafeRemoval(t *testing.T) {
	acme(t)
	if errOut := fails(t, 1, "host", "rm", "bastion"); !strings.Contains(errOut, "group acme") {
		t.Errorf("host rm bastion:\n%s", errOut)
	}
	if errOut := fails(t, 1, "group", "rm", "acme"); !strings.Contains(errOut, "group acme / prod") ||
		!strings.Contains(errOut, "host acme / bastion") {
		t.Errorf("group rm acme:\n%s", errOut)
	}
	if errOut := fails(t, 1, "identity", "rm", "k"); !strings.Contains(errOut, "group acme") {
		t.Errorf("identity rm k:\n%s", errOut)
	}

	ok(t, "host", "rm", "acme/prod/db-1")
	ok(t, "group", "rm", "acme/prod")
	ok(t, "group", "edit", "acme", "--unset", "jump,identity")
	ok(t, "host", "rm", "bastion")
	if out := ok(t, "group", "rm", "acme"); !strings.HasPrefix(out, "removed group acme (g_") {
		t.Errorf("group rm: %q", out)
	}
	ok(t, "identity", "rm", "k")
	if out := ok(t, "group", "ls") + ok(t, "identity", "ls"); out != "" {
		t.Errorf("catalog not empty:\n%s", out)
	}
}

func TestIdentities(t *testing.T) {
	acme(t)
	dir := t.TempDir()
	if errOut := fails(t, 0, "identity", "add", "k2", "--key", filepath.Join(dir, "missing"), "--user", "ops"); !strings.Contains(errOut, "does not exist") {
		t.Errorf("missing key: no warning:\n%s", errOut)
	}
	if errOut := fails(t, 0, "identity", "add", "k3", "--key", filepath.Join(dir, "x.pub")); !strings.Contains(errOut, "public key") {
		t.Errorf(".pub key: no warning:\n%s", errOut)
	}
	if errOut := fails(t, 1, "identity", "add", "k", "--key", filepath.Join(dir, "y")); !strings.Contains(errOut, `"k"`) {
		t.Errorf("duplicate name:\n%s", errOut)
	}
	fails(t, 1, "identity", "edit", "k2", "--name", "k")
	ok(t, "identity", "edit", "k2", "--name", "ops-key", "--unset", "user")

	out := ok(t, "identity", "ls")
	for _, want := range []string{
		"k  -  ", "  used by 0 hosts, 1 group\n",
		"ops-key  -  " + filepath.Join(dir, "missing") + "  used by 0 hosts, 0 groups\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("identity ls lacks %q:\n%s", want, out)
		}
	}
}

func TestGroupCycleRefused(t *testing.T) {
	acme(t)
	before := ok(t, "group", "ls")
	if errOut := fails(t, 1, "group", "edit", "acme", "--parent", "acme/prod"); !strings.Contains(errOut, "cannot move group acme under acme / prod") {
		t.Errorf("cycle message:\n%s", errOut)
	}
	if after := ok(t, "group", "ls"); after != before {
		t.Errorf("catalog changed:\n%s\nwas:\n%s", after, before)
	}
	if before != "acme  (1 host)\n  prod  (1 host)\n" {
		t.Errorf("group ls:\n%s", before)
	}
	ok(t, "group", "edit", "prod", "--top", "--name", "production")
	if got := ok(t, "group", "ls"); got != "acme  (1 host)\nproduction  (1 host)\n" {
		t.Errorf("after --top:\n%s", got)
	}
}

func TestTags(t *testing.T) {
	acme(t)
	ok(t, "host", "add", "web", "--address", "10.0.0.7", "--tag", "a", "--tag", "a")
	ok(t, "host", "edit", "web", "--tag-rm", "missing", "--tag-add", "b", "--tag-add", "a")
	if got := show(t, "web"); !strings.Contains(got, "  tags      #a #b\n") {
		t.Errorf("tags:\n%s", got)
	}
	ok(t, "host", "edit", "web", "--tag-rm", "a")
	if got := show(t, "web"); !strings.Contains(got, "  tags      #b\n") {
		t.Errorf("after --tag-rm a:\n%s", got)
	}
}

func TestAmbiguousName(t *testing.T) {
	acme(t)
	ok(t, "host", "add", "db-1", "--address", "10.0.0.6", "--group", "acme")
	errOut := fails(t, 1, "host", "show", "db-1")
	if !strings.Contains(errOut, "acme / db-1") || !strings.Contains(errOut, "acme / prod / db-1") {
		t.Errorf("ambiguous name:\n%s", errOut)
	}
	// Same name in one group is refused by Validate on save.
	fails(t, 1, "host", "add", "db-1", "--address", "10.0.0.8", "--group", "acme")
	fails(t, 1, "host", "show", "nope")
}

// A change that loses a race keeps the CLI's wording; app/ tests the race itself.
func TestConcurrentChange(t *testing.T) {
	var out strings.Builder
	err := changed(&out, nil, &app.Error{Code: pb.ErrorCode_ERROR_CODE_CONFLICT, Message: "catalog changed since revision 1 (now 2)"}, nil, nil)
	if err == nil || err.Error() != "catalog changed by another tazsh; run the command again" || out.Len() != 0 {
		t.Errorf("err = %v, output %q", err, out.String())
	}
}

func TestReadOnlyCommandsOnEmptyHome(t *testing.T) {
	h := home(t)
	if out := ok(t, "group", "ls") + ok(t, "identity", "ls"); out != "" {
		t.Errorf("output on empty home: %q", out)
	}
	fails(t, 1, "host", "show", "x")
	if entries, _ := os.ReadDir(h); len(entries) != 0 {
		t.Errorf("read-only commands created %v", entries)
	}
	for _, args := range [][]string{{"host"}, {"group"}, {"identity"}, {"host", "nope"}, {"group", "ls", "x"}, {"host", "mv", "a"}} {
		fails(t, 2, args...)
	}
}

func TestPastedKeyNeverEchoed(t *testing.T) {
	acme(t)
	pasted := "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAASECRETSECRET\n-----END OPENSSH PRIVATE KEY-----"
	for _, args := range [][]string{
		{"identity", "add", "kx", "--key", pasted},
		{"identity", "edit", "k", "--key", pasted},
	} {
		code, out, errOut := tazsh(t, "", args...)
		if code != 2 {
			t.Errorf("%s: exit %d, want 2", args[1], code)
		}
		if strings.Contains(out+errOut, "BEGIN") || strings.Contains(out+errOut, "SECRET") {
			t.Errorf("%s: key material echoed:\n%s%s", args[1], out, errOut)
		}
	}
	if strings.Contains(ok(t, "identity", "ls"), "kx") {
		t.Error("identity with key material was saved")
	}
}

// A failed lookup names the flag it came from; an import error names the file. The CLI maps
// app/'s request fields and messages to these, so a rename in app/ must fail here.
func TestErrorWording(t *testing.T) {
	h := home(t)
	ok(t, "group", "add", "acme")
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"host", "add", "x", "--address", "10.0.0.1", "--identity", "nope"}, `tazsh: --identity: identity "nope": not found`},
		{[]string{"host", "add", "x", "--address", "10.0.0.1", "--group", "nope"}, `tazsh: --group: group "nope": not found`},
		{[]string{"host", "add", "x", "--address", "10.0.0.1", "--jump", "nope"}, `tazsh: --jump: host "nope": not found`},
		{[]string{"host", "edit", "nope", "--port", "22"}, `tazsh: host "nope": not found`},
		{[]string{"host", "mv", "nope", "acme"}, `tazsh: host "nope": not found`},
		{[]string{"group", "add", "y", "--parent", "nope"}, `tazsh: --parent: group "nope": not found`},
		{[]string{"group", "edit", "acme", "--parent", "nope"}, `tazsh: --parent: group "nope": not found`},
		{[]string{"group", "edit", "acme", "--parent", ""}, `tazsh: --parent: group "": not found`},
		{[]string{"group", "edit", "acme", "--identity", "nope"}, `tazsh: --identity: identity "nope": not found`},
		{[]string{"import", "--group", "a/b", fixture}, "tazsh: import " + fixture + ": merge import: "},
	} {
		if errOut := fails(t, 1, tt.args...); !strings.HasPrefix(lastLine(errOut), tt.want) {
			t.Errorf("%q: stderr\n%s\nwant a last line starting %q", tt.args, errOut, tt.want)
		}
	}
	// A database it cannot open is not the file's fault: no "import FILE:".
	if err := os.WriteFile(filepath.Join(h, "tazsh.db"), []byte("not a database, just text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errOut := fails(t, 1, "import", fixture); !strings.HasPrefix(lastLine(errOut), "tazsh: open database: ") {
		t.Errorf("unreadable database: stderr\n%s", errOut)
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return lines[len(lines)-1]
}
