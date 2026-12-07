package core

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// valid returns a small catalog that passes Validate; tests break one thing each.
func valid() *Catalog {
	return catalog(
		[]Host{
			{ID: "bastion", Name: "bastion", Address: "10.0.0.9", GroupID: ptr("prod")},
			{ID: "web", Name: "web", Address: "10.0.0.1", GroupID: ptr("prod"), Tags: []string{"edge"}},
		},
		[]Group{
			{ID: "top", Name: "Top"},
			{ID: "prod", Name: "Prod", ParentID: ptr("top"),
				Settings: Settings{JumpHostID: ptr("bastion"), IdentityID: ptr("id1"), Env: ptr(Env("prod"))}},
		},
		[]Identity{{ID: "id1", Name: "deploy key", KeyRef: "/fake/keys/id1"}},
	)
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(c *Catalog)
		want   []string // substrings the error must contain; nil = valid
	}{
		{"valid catalog", func(*Catalog) {}, nil},
		{"same names under different parents are fine", func(c *Catalog) {
			c.Groups["other"] = Group{ID: "other", Name: "Other"}
			c.Groups["oprod"] = Group{ID: "oprod", Name: "Prod", ParentID: ptr("other")}
			c.Hosts["web2"] = Host{ID: "web2", Name: "web", Address: "10.0.0.2", GroupID: ptr("oprod")}
			c.Hosts["web3"] = Host{ID: "web3", Name: "web", Address: "10.0.0.3"}
			c.Identities["id2"] = Identity{ID: "id2", Name: "deploy key", KeyRef: "/fake/keys/id2"} // identity names may repeat
		}, nil},
		{"128-character name is fine", func(c *Catalog) {
			c.Hosts["long"] = Host{ID: "long", Name: strings.Repeat("é", 128), Address: "x"}
		}, nil},
		{"missing identity, missing jump host and group cycle in one call", func(c *Catalog) {
			h := c.Hosts["web"]
			h.Settings.IdentityID = ptr("ghost-id")
			h.Settings.JumpHostID = ptr("ghost-host")
			c.Hosts["web"] = h
			c.Groups["a"] = Group{ID: "a", Name: "A", ParentID: ptr("b")}
			c.Groups["b"] = Group{ID: "b", Name: "B", ParentID: ptr("a")}
		}, []string{`"ghost-id"`, `"ghost-host"`, "cycle", `"a"`, `"b"`}},
		{"private key in KeyRef", func(c *Catalog) {
			c.Identities["id1"] = Identity{ID: "id1", Name: "k", KeyRef: "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA"}
		}, []string{`"id1"`, "key material"}},
		{"KeyRef too long", func(c *Catalog) {
			c.Identities["id1"] = Identity{ID: "id1", Name: "k", KeyRef: strings.Repeat("a", 4097)}
		}, []string{`"id1"`, "4096"}},
		{"map key does not match ID", func(c *Catalog) {
			h := c.Hosts["web"]
			delete(c.Hosts, "web")
			c.Hosts["other"] = h
		}, []string{`"other"`, `"web"`}},
		{"empty names and address", func(c *Catalog) {
			c.Hosts["web"] = Host{ID: "web"}
			c.Groups["top"] = Group{ID: "top"}
			c.Identities["id1"] = Identity{ID: "id1", KeyRef: "/fake/keys/id1"}
		}, []string{`host "web": empty name`, `host "web": empty address`, `group "top": empty name`, `identity "id1": empty name`}},
		{"address with known_hosts pattern characters", func(c *Catalog) {
			h := c.Hosts["web"]
			h.Address = "db.example.com,*"
			c.Hosts["web"] = h
		}, []string{`host "web": address`}},
		{"unknown group and parent", func(c *Catalog) {
			h := c.Hosts["web"]
			h.GroupID = ptr("nowhere")
			c.Hosts["web"] = h
			g := c.Groups["top"]
			g.ParentID = ptr("void")
			c.Groups["top"] = g
		}, []string{`"nowhere"`, `"void"`}},
		{"group refs checked too", func(c *Catalog) {
			g := c.Groups["prod"]
			g.Settings.IdentityID = ptr("gid")
			g.Settings.JumpHostID = ptr("gjump")
			c.Groups["prod"] = g
		}, []string{`"gid"`, `"gjump"`}},
		{"group depth over 10 without hosts", func(c *Catalog) {
			for i := range 11 {
				g := Group{ID: string(rune('A' + i)), Name: "g"}
				if i > 0 {
					g.ParentID = ptr(string(rune('A' + i - 1)))
				}
				c.Groups[g.ID] = g
			}
		}, []string{"depth"}},
		{"same group name under one parent", func(c *Catalog) {
			c.Groups["dup"] = Group{ID: "dup", Name: "Prod", ParentID: ptr("top")}
		}, []string{"Prod", `"dup"`, `"prod"`}},
		{"same top-level group name", func(c *Catalog) {
			c.Groups["top2"] = Group{ID: "top2", Name: "Top"}
		}, []string{`"top"`, `"top2"`}},
		{"same host name in one group", func(c *Catalog) {
			c.Hosts["web2"] = Host{ID: "web2", Name: "web", Address: "10.0.0.2", GroupID: ptr("prod")}
		}, []string{`"web"`, `"web2"`}},
		{"bad names", func(c *Catalog) {
			c.Hosts["slash"] = Host{ID: "slash", Name: "a/b", Address: "x"}
			c.Hosts["blank"] = Host{ID: "blank", Name: "   ", Address: "x"}
			c.Hosts["long"] = Host{ID: "long", Name: strings.Repeat("é", 129), Address: "x"}
			c.Groups["ctl"] = Group{ID: "ctl", Name: "a\x1bb"}
			c.Groups["c1"] = Group{ID: "c1", Name: "a\x9b2Jb"} // raw 8-bit CSI: invalid UTF-8
		}, []string{`host "slash"`, `host "blank"`, `host "long"`, `group "ctl"`, `group "c1"`}},
		{"control characters or invalid UTF-8 in stored text", func(c *Catalog) {
			c.Hosts["addr"] = Host{ID: "addr", Name: "addr", Address: "10.0.0.1\x1b[2J"}
			c.Hosts["tag"] = Host{ID: "tag", Name: "tag", Address: "x", Tags: []string{"t\xff"}}
			c.Hosts["env"] = Host{ID: "env", Name: "env", Address: "x", Settings: Settings{Env: ptr(Env("live"))}}
			c.Groups["user"] = Group{ID: "user", Name: "user", Settings: Settings{User: ptr("u\x9b0m")}}
			c.Identities["iname"] = Identity{ID: "iname", Name: "k\x07", KeyRef: "/fake/k"}
			c.Identities["iuser"] = Identity{ID: "iuser", Name: "k2", Username: ptr("u\x1b"), KeyRef: "/fake/k2"}
			c.Identities["iref"] = Identity{ID: "iref", Name: "k3", KeyRef: "/fake/k\x1b]52;c;x\x07"}
		}, []string{`host "addr"`, `host "tag"`, `host "env"`, `group "user"`, `identity "iname"`, `identity "iuser"`, `identity "iref"`}},
		{"jump cycle only Resolve can see", func(c *Catalog) {
			b := c.Hosts["bastion"]
			b.Settings.JumpHostID = ptr("web")
			c.Hosts["bastion"] = b
		}, []string{"cycle", `"web"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := valid()
			tt.mutate(c)
			err := Validate(c)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("want error, got nil")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %s:\n%v", w, err)
				}
			}
			if strings.Contains(err.Error(), "BEGIN") {
				t.Errorf("error leaks key material: %v", err)
			}
		})
	}
}

func TestNewID(t *testing.T) {
	shape := regexp.MustCompile(`^[hgi]_[a-z2-7]{26}$`)
	seen := map[string]bool{}
	for _, kind := range []string{"h", "g", "i"} {
		for range 1000 {
			id := NewID(kind)
			if !strings.HasPrefix(id, kind+"_") || !shape.MatchString(id) {
				t.Fatalf("bad id %q for kind %q", id, kind)
			}
			if seen[id] {
				t.Fatalf("duplicate id %q", id)
			}
			seen[id] = true
		}
	}
}

func TestCheckAddress(t *testing.T) {
	for _, a := range []string{"db.example.com", "10.0.0.1", "fe80::1", "fe80::1%en0", "my_host-1", "xn--bcher-kva.example"} {
		if err := CheckAddress(a); err != nil {
			t.Errorf("CheckAddress(%q) = %v", a, err)
		}
	}
	// Each of these would turn into a pattern or marker in a known_hosts line.
	for _, a := range []string{"", "db.example.com,*", "x,bank.test", "*", "db?", "!db", "@cert-authority *", "[db]:22", "a b", "a|b", "a#b", "a\tb", "h\x9b31m",
		"bücher.example", "\u0435xample.test", "ab\xff", // non-ASCII; the second is a Cyrillic look-alike of example.test
		// One colon is not IPv6: on port 22 known_hosts would read "10.0.0.9:2222" as host 10.0.0.9, port 2222.
		"10.0.0.9:2222", "db.example.test:2222", "fe80:1", ":"} {
		if err := CheckAddress(a); err == nil {
			t.Errorf("CheckAddress(%q) = nil, want error", a)
		}
	}
}

// Bidi controls reorder the text shown after them (e.g. in a prompt or error naming the host),
// so catalog text cannot hold them. Other format characters, such as the joiner in emoji, stay allowed.
func TestBidiControlsRejected(t *testing.T) {
	for _, r := range []rune{0x061c, 0x200e, 0x200f, 0x202a, 0x202e, 0x2066, 0x2069} {
		s := "db" + string(r) + "1"
		if CheckName(s) == nil || CheckText(s) == nil || CheckTag(s) == nil || CheckKeyRef("~/.ssh/"+s) == nil {
			t.Errorf("U+%04X accepted", r)
		}
	}
	for _, s := range []string{"\U0001F468" + string(rune(0x200d)) + "\U0001F4BB dev", "caf\u00e9"} {
		if err := CheckName(s); err != nil {
			t.Errorf("CheckName(%q) = %v", s, err)
		}
	}
}

func TestHomeRelative(t *testing.T) {
	windows := filepath.Separator == '\\'
	for _, tt := range []struct {
		ref, rest string
		ok        bool
	}{
		{"~", "", true},
		{"~/.ssh/id_ed25519", ".ssh/id_ed25519", true},
		{`~\.ssh\id_ed25519`, `.ssh\id_ed25519`, windows}, // a file name on unix
		{"~deploy/.ssh/id", "", false},                    // another user's home is not expanded
		{"/keys/id", "", false},
		{"keys/~/id", "", false},
	} {
		rest, ok := HomeRelative(tt.ref)
		if ok != tt.ok || (ok && rest != tt.rest) {
			t.Errorf("HomeRelative(%q) = %q, %v; want %q, %v", tt.ref, rest, ok, tt.rest, tt.ok)
		}
	}
}
