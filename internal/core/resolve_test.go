package core

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

var defaults = Defaults{User: "me", Port: 22}

// catalog builds a fresh catalog from hosts, groups and identities.
func catalog(hosts []Host, groups []Group, ids []Identity) *Catalog {
	c := &Catalog{Hosts: map[string]Host{}, Groups: map[string]Group{}, Identities: map[string]Identity{}}
	for _, h := range hosts {
		c.Hosts[h.ID] = h
	}
	for _, g := range groups {
		c.Groups[g.ID] = g
	}
	for _, i := range ids {
		c.Identities[i.ID] = i
	}
	return c
}

// tree: top (env prod) > mid > leaf; hosts in leaf.
func tree(top, mid, leaf Settings, host Settings) *Catalog {
	return catalog(
		[]Host{{ID: "h", Address: "10.0.0.1", GroupID: ptr("leaf"), Settings: host}},
		[]Group{
			{ID: "top", Settings: top},
			{ID: "mid", ParentID: ptr("top"), Settings: mid},
			{ID: "leaf", ParentID: ptr("mid"), Settings: leaf},
		},
		[]Identity{{ID: "id1", Username: ptr("deploy"), KeyRef: "/fake/keys/id1"}},
	)
}

// jumpLine builds hosts h0 -> h1 -> ... -> hN, each jumping through the next.
func jumpLine(n int) *Catalog {
	var hs []Host
	for i := 0; i <= n; i++ {
		h := Host{ID: fmt.Sprintf("h%d", i), Address: fmt.Sprintf("10.0.0.%d", i+1)}
		if i < n {
			h.Settings.JumpHostID = ptr(fmt.Sprintf("h%d", i+1))
		}
		hs = append(hs, h)
	}
	return catalog(hs, nil, nil)
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name  string
		c     *Catalog
		host  string
		check func(t *testing.T, got EffectiveConfig)
	}{
		{
			name: "nothing set gives defaults",
			c:    catalog([]Host{{ID: "h", Address: "10.0.0.1"}}, nil, nil),
			host: "h",
			check: func(t *testing.T, got EffectiveConfig) {
				want := EffectiveConfig{HostID: "h", Address: "10.0.0.1", User: "me", Port: 22,
					Sources: Sources{User: "default", Port: "default", Identity: "default", JumpHost: "default", Env: "default"}}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("got %+v, want %+v", got, want)
				}
			},
		},
		{
			name: "parent group port beats grandparent",
			c:    tree(Settings{Port: ptr(1)}, Settings{Port: ptr(2)}, Settings{}, Settings{}),
			host: "h",
			check: func(t *testing.T, got EffectiveConfig) {
				eq(t, got.Port, 2)
				eq(t, got.Sources.Port, "group:mid")
			},
		},
		{
			name: "host port beats every group",
			c:    tree(Settings{Port: ptr(1)}, Settings{Port: ptr(2)}, Settings{Port: ptr(3)}, Settings{Port: ptr(4)}),
			host: "h",
			check: func(t *testing.T, got EffectiveConfig) {
				eq(t, got.Port, 4)
				eq(t, got.Sources.Port, "host")
			},
		},
		{
			name: "identity on group gives user when none set",
			c:    tree(Settings{}, Settings{IdentityID: ptr("id1")}, Settings{}, Settings{}),
			host: "h",
			check: func(t *testing.T, got EffectiveConfig) {
				eq(t, got.User, "deploy")
				eq(t, got.Sources.User, "identity")
				eq(t, got.Sources.Identity, "group:mid")
				eq(t, got.Identity.KeyRef, "/fake/keys/id1")
			},
		},
		{
			name: "host user beats identity user",
			c:    tree(Settings{IdentityID: ptr("id1")}, Settings{}, Settings{}, Settings{User: ptr("root")}),
			host: "h",
			check: func(t *testing.T, got EffectiveConfig) {
				eq(t, got.User, "root")
				eq(t, got.Sources.User, "host")
			},
		},
		{
			name: "env prod on top group reaches host three levels down",
			c:    tree(Settings{Env: ptr(Env("prod"))}, Settings{}, Settings{}, Settings{}),
			host: "h",
			check: func(t *testing.T, got EffectiveConfig) {
				eq(t, got.Env, "prod")
				eq(t, got.Sources.Env, "group:top")
			},
		},
		{
			name: "two-hop chain is ordered outer then inner",
			c:    jumpLine(2),
			host: "h0",
			check: func(t *testing.T, got EffectiveConfig) {
				if len(got.JumpChain) != 2 {
					t.Fatalf("chain len %d, want 2", len(got.JumpChain))
				}
				eq(t, got.JumpChain[0].HostID, "h2")
				eq(t, got.JumpChain[1].HostID, "h1")
				eq(t, got.Sources.JumpHost, "host")
			},
		},
		{
			name:  "jump depth 5 is allowed",
			c:     jumpLine(5),
			host:  "h0",
			check: func(t *testing.T, got EffectiveConfig) { eq(t, len(got.JumpChain), 5) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Resolve(tt.c, tt.host, defaults)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			tt.check(t, got)
		})
	}
}

func TestResolveGroupJumpHostSharedByMembers(t *testing.T) {
	c := catalog(
		[]Host{
			{ID: "bastion", Address: "10.0.0.9"},
			{ID: "a", Address: "10.0.0.1", GroupID: ptr("g")},
			{ID: "b", Address: "10.0.0.2", GroupID: ptr("g")},
		},
		[]Group{{ID: "g", Settings: Settings{JumpHostID: ptr("bastion")}}},
		nil,
	)
	a, errA := Resolve(c, "a", defaults)
	b, errB := Resolve(c, "b", defaults)
	if errA != nil || errB != nil {
		t.Fatalf("Resolve: %v, %v", errA, errB)
	}
	if len(a.JumpChain) != 1 || a.JumpChain[0].HostID != "bastion" {
		t.Fatalf("a chain = %+v", a.JumpChain)
	}
	if !reflect.DeepEqual(a.JumpChain, b.JumpChain) {
		t.Errorf("chains differ: %+v vs %+v", a.JumpChain, b.JumpChain)
	}
	eq(t, a.Sources.JumpHost, "group:g")
}

func TestResolveBastionInsideItsJumpGroup(t *testing.T) {
	c := catalog(
		[]Host{
			{ID: "bastion", Address: "10.0.0.9", GroupID: ptr("g")},
			{ID: "a", Address: "10.0.0.1", GroupID: ptr("g")},
		},
		[]Group{{ID: "g", Settings: Settings{JumpHostID: ptr("bastion")}}},
		nil,
	)
	b, err := Resolve(c, "bastion", defaults)
	if err != nil {
		t.Fatalf("Resolve bastion: %v", err)
	}
	eq(t, len(b.JumpChain), 0)
	eq(t, b.Sources.JumpHost, "default")
	a, err := Resolve(c, "a", defaults)
	if err != nil {
		t.Fatalf("Resolve a: %v", err)
	}
	if len(a.JumpChain) != 1 || a.JumpChain[0].HostID != "bastion" {
		t.Errorf("a chain = %+v", a.JumpChain)
	}
}

func TestResolveErrors(t *testing.T) {
	deep := make([]Group, 11)
	for i := range deep {
		deep[i] = Group{ID: fmt.Sprintf("g%d", i)}
		if i > 0 {
			deep[i].ParentID = ptr(fmt.Sprintf("g%d", i-1))
		}
	}
	tests := []struct {
		name string
		c    *Catalog
		host string
		want []string // substrings the error must contain
	}{
		{"unknown host", catalog(nil, nil, nil), "nope", []string{`"nope"`}},
		{"empty address", catalog([]Host{{ID: "h"}}, nil, nil), "h", []string{`"h"`, "address"}},
		{"unknown group",
			catalog([]Host{{ID: "h", Address: "x", GroupID: ptr("ghost")}}, nil, nil), "h",
			[]string{`"ghost"`}},
		{"group cycle",
			catalog([]Host{{ID: "h", Address: "x", GroupID: ptr("A")}},
				[]Group{{ID: "A", ParentID: ptr("B")}, {ID: "B", ParentID: ptr("A")}}, nil), "h",
			[]string{"cycle", `"A"`, `"B"`}},
		{"group depth 11",
			catalog([]Host{{ID: "h", Address: "x", GroupID: ptr("g10")}}, deep, nil), "h",
			[]string{"depth"}},
		{"unknown identity",
			catalog([]Host{{ID: "h", Address: "x", Settings: Settings{IdentityID: ptr("ghost")}}}, nil, nil), "h",
			[]string{`"ghost"`, "identity"}},
		{"unknown jump host",
			catalog([]Host{{ID: "h", Address: "x", Settings: Settings{JumpHostID: ptr("ghost")}}}, nil, nil), "h",
			[]string{`"ghost"`}},
		{"jump to self", catalog([]Host{{ID: "h", Address: "x", Settings: Settings{JumpHostID: ptr("h")}}}, nil, nil),
			"h", []string{"cycle", `"h"`}},
		{"jump cycle",
			catalog([]Host{
				{ID: "a", Address: "x", Settings: Settings{JumpHostID: ptr("b")}},
				{ID: "b", Address: "y", Settings: Settings{JumpHostID: ptr("a")}},
			}, nil, nil), "a",
			[]string{"cycle", `"a"`, `"b"`}},
		{"jump depth 6", jumpLine(6), "h0", []string{"depth"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Resolve(tt.c, tt.host, defaults)
			if err == nil {
				t.Fatal("want error, got nil")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %s", err, w)
				}
			}
		})
	}
}

func TestResolveIsPure(t *testing.T) {
	build := func() *Catalog {
		c := tree(Settings{Env: ptr(Env("prod")), IdentityID: ptr("id1")}, Settings{Port: ptr(2)},
			Settings{JumpHostID: ptr("bastion")}, Settings{User: ptr("root")})
		c.Hosts["bastion"] = Host{ID: "bastion", Address: "10.0.0.9", Tags: []string{"edge"}}
		return c
	}
	c := build()
	first, err1 := Resolve(c, "h", defaults)
	second, err2 := Resolve(c, "h", defaults)
	if err1 != nil || err2 != nil {
		t.Fatalf("Resolve: %v, %v", err1, err2)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("results differ:\n%+v\n%+v", first, second)
	}
	if !reflect.DeepEqual(c, build()) {
		t.Error("catalog was mutated")
	}
	first.Identity.KeyRef = "changed"
	if c.Identities["id1"].KeyRef != "/fake/keys/id1" {
		t.Error("result shares identity with catalog")
	}
}

func eq[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}
