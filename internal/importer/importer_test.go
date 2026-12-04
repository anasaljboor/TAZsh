package importer

import (
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/anasaljboor/tazsh/internal/core"
)

// hostView flattens a Host for comparison; "" and 0 mean "not set".
type hostView struct {
	Name, Address, User string
	Port                int
	Identity, Jump      string
	Tags                string // comma-joined, in order
}

func view(hs []core.Host) []hostView {
	deref := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	var out []hostView
	for _, h := range hs {
		v := hostView{Name: h.Name, Address: h.Address, User: deref(h.Settings.User),
			Identity: deref(h.Settings.IdentityID), Jump: deref(h.Settings.JumpHostID), Tags: strings.Join(h.Tags, ",")}
		if h.Settings.Port != nil {
			v.Port = *h.Settings.Port
		}
		out = append(out, v)
	}
	return out
}

// fixtures is rooted at testdata, so tests cannot read outside it.
var fixtures = os.DirFS("testdata")

type wantWarn struct {
	line int
	has  string
}

func importFile(t *testing.T, name string) *ImportResult {
	t.Helper()
	f, err := fixtures.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	res, err := ImportSSHConfig(f, "Imported")
	if err != nil {
		t.Fatalf("ImportSSHConfig: %v", err)
	}
	return res
}

func TestImportSSHConfig(t *testing.T) {
	tests := []struct {
		file  string
		hosts []hostView
		ids   int
		warns []wantWarn
	}{
		{
			file: "simple.conf",
			hosts: []hostView{
				{Name: "web", Address: "web.example.test", User: "deploy", Port: 2222},
				{Name: "db", Address: "10.0.0.5", User: "postgres"},
				{Name: "cache", Address: "cache.example.test"},
			},
		},
		{
			file: "shared_identity.conf",
			hosts: []hostView{
				{Name: "a", Address: "a.example.test", Identity: "identity:/fake/keys/shared"},
				{Name: "b", Address: "b.example.test", Identity: "identity:/fake/keys/shared"},
				{Name: "c", Address: "c.example.test", Identity: "identity:~/fake/keys/other"},
			},
			ids:   2,
			warns: []wantWarn{{10, "IdentityFile"}},
		},
		{
			file: "jump.conf",
			hosts: []hostView{
				{Name: "app", Address: "10.0.0.3", Jump: "host:inner"},
				{Name: "inner", Address: "10.0.0.2", Jump: "host:bastion"},
				{Name: "bastion", Address: "bastion.example.test"},
			},
		},
		{
			file: "tags.conf",
			hosts: []hostView{
				{Name: "web-1", Address: "10.0.0.1", Tags: "prod,eu"}, // duplicate dropped, file order kept
				{Name: "web-2", Address: "10.0.0.2"},                  // every Tag invalid, host still imported
				{Name: "api", Address: "10.0.0.3", Tags: "spaced"},    // value trimmed
			},
			warns: []wantWarn{
				{9, "one value"}, {10, "comma"}, {11, "empty"}, {12, "64"}, {13, "empty"},
				{14, "Host *"}, // the block's own warning; its Tag adds none
			},
		},
		{
			file:  "bad_names.conf", // names the catalog cannot hold are skipped, not fatal (spec 004)
			hosts: []hostView{{Name: "ok", Address: "10.0.0.3"}},
			warns: []wantWarn{{2, "'/'"}, {4, "128"}},
		},
		{
			file: "jump_loop.conf", // loops are dropped with a warning; d jumps through c, which no longer jumps
			hosts: []hostView{
				{Name: "a", Address: "10.0.0.1"},
				{Name: "b", Address: "10.0.0.2"},
				{Name: "c", Address: "10.0.0.3"},
				{Name: "d", Address: "10.0.0.4", Jump: "host:c"},
			},
			warns: []wantWarn{{3, "loop"}, {6, "loop"}, {9, "loop"}},
		},
		{
			file: "skips.conf",
			hosts: []hostView{
				{Name: "web", Address: "web.example.test"},
				{Name: "api", Address: "api"}, // no HostName: alias is the address
				{Name: "svc", Address: "10.0.0.7"},
			},
			warns: []wantWarn{
				{2, "User"}, {3, "Include"}, {5, "Host *"}, {7, "*.internal"}, {9, "a b"},
				{11, "Match"}, {15, "user@10.0.0.9:2222"}, {16, "ForwardAgent"}, {18, "ProxyCommand"},
				{20, "a.example.test,b.example.test"}, {23, "ghost"}, {24, "already defined on line 13"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			res := importFile(t, tt.file)
			if got := view(res.Hosts); !reflect.DeepEqual(got, tt.hosts) {
				t.Errorf("hosts:\n got %+v\nwant %+v", got, tt.hosts)
			}
			if len(res.Groups) != 1 || res.Groups[0].Name != "Imported" {
				t.Errorf("groups = %+v", res.Groups)
			}
			for _, h := range res.Hosts {
				if h.GroupID == nil || *h.GroupID != res.Groups[0].ID {
					t.Errorf("host %s not in imported group", h.Name)
				}
			}
			if len(res.Identities) != tt.ids {
				t.Errorf("identities = %+v, want %d", res.Identities, tt.ids)
			}
			if len(res.Warnings) != len(tt.warns) {
				t.Fatalf("warnings:\n got %+v\nwant %+v", res.Warnings, tt.warns)
			}
			for i, w := range tt.warns {
				if g := res.Warnings[i]; g.Line != w.line || !strings.Contains(g.Msg, w.has) {
					t.Errorf("warning %d = %+v, want line %d containing %q", i, g, w.line, w.has)
				}
			}
		})
	}
}

func TestImportedJumpChainResolves(t *testing.T) {
	res := importFile(t, "jump.conf")
	c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	for _, h := range res.Hosts {
		c.Hosts[h.ID] = h
	}
	for _, g := range res.Groups {
		c.Groups[g.ID] = g
	}
	cfg, err := core.Resolve(c, "host:app", core.Defaults{User: "me", Port: 22})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var chain []string
	for _, j := range cfg.JumpChain {
		chain = append(chain, j.Address)
	}
	if want := []string{"bastion.example.test", "10.0.0.2"}; !reflect.DeepEqual(chain, want) {
		t.Errorf("chain = %v, want %v", chain, want)
	}
}

func TestImportDropsTooDeepJumpChain(t *testing.T) {
	var sb strings.Builder
	for i := range 7 { // h0 -> h1 -> ... -> h6: six hops from h0, one too many
		fmt.Fprintf(&sb, "Host h%d\n  HostName 10.0.0.%d\n", i, i+1)
		if i < 6 {
			fmt.Fprintf(&sb, "  ProxyJump h%d\n", i+1)
		}
	}
	res, err := ImportSSHConfig(strings.NewReader(sb.String()), "Imported")
	if err != nil {
		t.Fatal(err)
	}
	if res.Hosts[0].Settings.JumpHostID != nil || res.Hosts[1].Settings.JumpHostID == nil {
		t.Errorf("want only h0's jump dropped: %+v", view(res.Hosts))
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Line != 3 || !strings.Contains(res.Warnings[0].Msg, "depth") {
		t.Errorf("warnings = %+v", res.Warnings)
	}
}

// An address that known_hosts would read as a pattern ("db,*" means db and every host)
// skips its block, and a jump through it is not linked.
func TestImportSkipsPatternAddress(t *testing.T) {
	in := "Host a\n  HostName db.example.test,*\nHost b,c\nHost d\n  ProxyJump a\nHost e\n  HostName 10.0.0.5\n"
	res, err := ImportSSHConfig(strings.NewReader(in), "Imported")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hosts) != 2 || res.Hosts[0].Name != "d" || res.Hosts[1].Name != "e" || res.Hosts[0].Settings.JumpHostID != nil {
		t.Errorf("hosts = %+v", res.Hosts)
	}
	want := []Warning{{1, "Host a: "}, {3, "Host b,c: "}, {5, "Host d: ProxyJump a: no such host"}}
	if len(res.Warnings) != len(want) {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	for i, w := range want {
		if g := res.Warnings[i]; g.Line != w.Line || !strings.HasPrefix(g.Msg, w.Msg) {
			t.Errorf("warning %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestImportSSHConfigMalformed(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"port not a number", "Host a\n  Port abc\n", "line 2"},
		{"port out of range", "Host a\n  Port 70000\n", "line 2"},
		{"keyword without value", "Host a\n\n  User\n", "line 3"},
		{"host without alias", "Host\n", "line 1"},
		{"unterminated quote", "Host a\n  IdentityFile \"/fake/keys/x\n", "line 2"},
		{"missing keyword", "= value\n", "line 1"},
		{"control character in tag", "Host a\n  Tag \"\x1b[2J\"\n", "line 2"},
		{"control character in alias", "Host a\x1b[2J\n", "line 1"},
		{"control character in hostname", "Host a\n  HostName \"10.0.0.1\x07\"\n", "line 2"},
		{"control character in keyword", "Host a\n  Us\x1ber x\n", "line 2"},
		{"raw C1 byte in alias", "Host a\x9b2Jb\n", "line 1"},
		{"raw C1 byte in hostname", "Host a\n  HostName h\x9b31m\n", "line 2"},
		{"invalid UTF-8 in tag", "Host a\n  Tag t\xff\n", "line 2"},
		{"empty user", "Host a\n  User \"\"\n", "line 2"},
		{"empty identity file", "Host a\n  IdentityFile \"\"\n", "line 2"},
		{"line too long", "Host a\n  User " + strings.Repeat("x", 70000) + "\n", "line 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ImportSSHConfig(strings.NewReader(tt.in), "Imported")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want mention of %q", err, tt.want)
			}
		})
	}
	if _, err := ImportSSHConfig(strings.NewReader(""), ""); err == nil {
		t.Error("empty group name: want error")
	}
}

func TestSplit(t *testing.T) {
	tests := []struct {
		line, kw string
		args     []string
	}{
		{"", "", nil},
		{"   # comment", "", nil},
		{"HostName web.example.test", "HostName", []string{"web.example.test"}},
		{"HostName=web.example.test", "HostName", []string{"web.example.test"}},
		{"\tPort = 22  ", "Port", []string{"22"}},
		{`IdentityFile "/fake/keys/with space"`, "IdentityFile", []string{"/fake/keys/with space"}},
		{"ProxyCommand ssh -W %h:%p x # trailing", "ProxyCommand", []string{"ssh", "-W", "%h:%p", "x"}},
		{"HostName web.example.test\r", "HostName", []string{"web.example.test"}}, // CRLF files
		{"# comment with \x1b inside", "", nil},
	}
	for _, tt := range tests {
		kw, args, err := split(tt.line)
		if err != nil || kw != tt.kw || !reflect.DeepEqual(args, tt.args) {
			t.Errorf("split(%q) = %q, %q, %v; want %q, %q", tt.line, kw, args, err, tt.kw, tt.args)
		}
	}
}

func FuzzImportSSHConfig(f *testing.F) {
	for _, name := range []string{"simple.conf", "shared_identity.conf", "jump.conf", "jump_loop.conf", "skips.conf", "tags.conf", "bad_names.conf"} {
		b, err := fs.ReadFile(fixtures, name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(string(b))
	}
	f.Fuzz(func(t *testing.T, in string) {
		res, err := ImportSSHConfig(strings.NewReader(in), "Imported")
		if err != nil {
			return
		}
		for _, h := range res.Hosts {
			if h.Address == "" || h.Name == "" {
				t.Errorf("host with empty name or address: %+v", h)
			}
		}
		printable := func(v string) bool {
			return !strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsPrint(r) })
		}
		for _, h := range res.Hosts {
			if !printable(h.Name) || !printable(h.Address) {
				t.Errorf("non-printable name or address: %q %q", h.Name, h.Address)
			}
			for _, tag := range h.Tags {
				if tag == "" || len([]rune(tag)) > 64 || strings.ContainsAny(tag, ", \t") {
					t.Errorf("invalid tag %q on %s", tag, h.Name)
				}
			}
		}
		for _, w := range res.Warnings {
			if w.Line < 1 {
				t.Errorf("warning without line: %+v", w)
			}
		}
	})
}

func BenchmarkImportSSHConfig(b *testing.B) {
	var sb strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sb, "Host h%d\n  HostName 10.0.%d.%d\n  User deploy\n  Port 22\n  IdentityFile /fake/keys/k%d\n  ProxyJump h0\n\n",
			i, i/256, i%256, i%10)
	}
	in := sb.String()
	b.SetBytes(int64(len(in)))
	for b.Loop() {
		if _, err := ImportSSHConfig(strings.NewReader(in), "Imported"); err != nil {
			b.Fatal(err)
		}
	}
}

// Spec 004 tightened Validate (name rules, unique names per parent); every
// importer fixture must still merge into a valid catalog.
func TestFixturesStillValidAfterMerge(t *testing.T) {
	names, err := fs.Glob(fixtures, "*.conf")
	if err != nil || len(names) == 0 {
		t.Fatalf("fixtures: %v %v", names, err)
	}
	for _, name := range names {
		res := importFile(t, name)
		empty := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
		c, _, err := core.MergeImport(empty, res.Groups, res.Hosts, res.Identities, core.MergeOptions{GroupName: "Imported"})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := core.Validate(c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeyMaterialNeverEchoed(t *testing.T) {
	// A fake PEM body: shaped like a key line (no space, tab or '='), never a real key.
	body := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVpTRUNSRVQ", 2)[:64]
	for name, in := range map[string]string{
		"pem private key": "-----BEGIN PRIVATE KEY-----\n" + body + "\n-----END PRIVATE KEY-----\n",
		"body only":       body + "\n",
		"binary key":      "Host a\n  User " + body + "\x01\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ImportSSHConfig(strings.NewReader(in), "Imported")
			if err == nil {
				t.Fatal("want error")
			}
			if strings.Contains(err.Error(), body[:16]) || !strings.Contains(err.Error(), "line ") {
				t.Errorf("error echoes the input or lacks the line: %v", err)
			}
		})
	}
}

func TestBeginInCommentIsNotAKey(t *testing.T) {
	in := "# notes: never paste -----BEGIN lines here\nHost a\n  HostName a.example.test # not -----BEGIN either\n"
	res, err := ImportSSHConfig(strings.NewReader(in), "Imported")
	if err != nil || len(res.Hosts) != 1 || res.Hosts[0].Address != "a.example.test" {
		t.Fatalf("err = %v, hosts = %+v", err, res)
	}
}
