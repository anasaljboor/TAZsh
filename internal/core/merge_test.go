package core

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// imp is one imported host in importer shape: temporary IDs, identity by KeyRef, jump by alias.
type imp struct {
	name, addr, user, key, jump string
	tags                        []string
}

// importOf builds what importer.ImportSSHConfig would return for these hosts.
func importOf(hs ...imp) ([]Group, []Host, []Identity) {
	g := Group{ID: "group:Imported", Name: "Imported"}
	var hosts []Host
	var ids []Identity
	for _, h := range hs {
		host := Host{ID: "host:" + h.name, Name: h.name, Address: h.addr, GroupID: ptr(g.ID), Tags: h.tags}
		if h.user != "" {
			host.Settings.User = ptr(h.user)
		}
		if h.key != "" {
			id := "identity:" + h.key
			host.Settings.IdentityID = ptr(id)
			if !slices.ContainsFunc(ids, func(i Identity) bool { return i.ID == id }) {
				ids = append(ids, Identity{ID: id, Name: h.key, KeyRef: h.key})
			}
		}
		if h.jump != "" {
			host.Settings.JumpHostID = ptr("host:" + h.jump)
		}
		hosts = append(hosts, host)
	}
	return []Group{g}, hosts, ids
}

func empty() *Catalog {
	return &Catalog{Hosts: map[string]Host{}, Groups: map[string]Group{}, Identities: map[string]Identity{}}
}

var opt = MergeOptions{GroupName: "Imported"}

func merge(t *testing.T, base *Catalog, o MergeOptions, hs ...imp) (*Catalog, MergeReport) {
	t.Helper()
	g, h, i := importOf(hs...)
	c, r, err := MergeImport(base, g, h, i, o)
	if err != nil {
		t.Fatalf("MergeImport: %v", err)
	}
	return c, r
}

// hostNamed returns the only host with that name.
func hostNamed(t *testing.T, c *Catalog, name string) Host {
	t.Helper()
	var found []Host
	for _, h := range c.Hosts {
		if h.Name == name {
			found = append(found, h)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d hosts named %q, want 1", len(found), name)
	}
	return found[0]
}

var sample = []imp{
	{name: "bastion", addr: "bastion.example.test"},
	{name: "web", addr: "10.0.0.1", user: "deploy", key: "/fake/keys/a", jump: "bastion"},
	{name: "db", addr: "10.0.0.2", key: "/fake/keys/a"},
}

func TestMergeIntoEmpty(t *testing.T) {
	c, r := merge(t, empty(), opt, sample...)
	if want := []string{"bastion", "web", "db"}; !reflect.DeepEqual(r.Added, want) {
		t.Errorf("Added = %v, want %v", r.Added, want)
	}
	if !reflect.DeepEqual(r.IdentitiesAdded, []string{"/fake/keys/a"}) || len(c.Identities) != 1 {
		t.Errorf("identities: report %v, catalog %d", r.IdentitiesAdded, len(c.Identities))
	}
	for id := range c.Hosts {
		if !strings.HasPrefix(id, "h_") {
			t.Errorf("host ID %q is not a NewID", id)
		}
	}
	for id := range c.Groups {
		if !strings.HasPrefix(id, "g_") {
			t.Errorf("group ID %q is not a NewID", id)
		}
	}
	for id := range c.Identities {
		if !strings.HasPrefix(id, "i_") {
			t.Errorf("identity ID %q is not a NewID", id)
		}
	}

	web := hostNamed(t, c, "web")
	if *web.Settings.JumpHostID != hostNamed(t, c, "bastion").ID {
		t.Errorf("web jumps via %q, want bastion's new ID", *web.Settings.JumpHostID)
	}
	cfg, err := Resolve(c, web.ID, Defaults{User: "me", Port: 22})
	if err != nil || len(cfg.JumpChain) != 1 || cfg.JumpChain[0].Address != "bastion.example.test" || cfg.Identity.KeyRef != "/fake/keys/a" {
		t.Errorf("Resolve web = %+v, %v", cfg, err)
	}
}

func TestMergeTwiceIsUnchanged(t *testing.T) {
	c1, _ := merge(t, empty(), opt, sample...)
	c2, r := merge(t, c1, opt, sample...)
	if len(r.Added)+len(r.Updated)+len(r.Skipped) != 0 || len(r.Unchanged) != 3 {
		t.Errorf("second merge report = %+v", r)
	}
	if !reflect.DeepEqual(r.IdentitiesReused, []string{"/fake/keys/a"}) {
		t.Errorf("IdentitiesReused = %v", r.IdentitiesReused)
	}
	if !reflect.DeepEqual(c1, c2) {
		t.Error("catalog changed on an identical re-import")
	}
}

func TestMergeChangedHost(t *testing.T) {
	c1, _ := merge(t, empty(), opt, sample...)
	old := hostNamed(t, c1, "db")
	changed := slices.Clone(sample)
	changed[2].addr = "10.0.0.99"

	c2, r := merge(t, c1, opt, changed...)
	if !reflect.DeepEqual(r.Skipped, []string{"db"}) || len(r.Updated) != 0 {
		t.Errorf("Update=false report = %+v", r)
	}
	if got := hostNamed(t, c2, "db"); !reflect.DeepEqual(got, old) {
		t.Errorf("skipped host changed: %+v", got)
	}

	c3, r := merge(t, c1, MergeOptions{GroupName: "Imported", Update: true}, changed...)
	if !reflect.DeepEqual(r.Updated, []string{"db"}) {
		t.Errorf("Update=true report = %+v", r)
	}
	if got := hostNamed(t, c3, "db"); got.ID != old.ID || got.Address != "10.0.0.99" {
		t.Errorf("updated host = %+v", got)
	}
}

func TestMergeKeepsEnvAndTags(t *testing.T) {
	c1, _ := merge(t, empty(), opt, sample...)
	db := hostNamed(t, c1, "db")
	db.Settings.Env = ptr(Env("prod"))
	db.Tags = []string{"critical"}
	c1.Hosts[db.ID] = db

	_, r := merge(t, c1, opt, sample...)
	if !slices.Contains(r.Unchanged, "db") {
		t.Errorf("host with manual Env/tags not unchanged: %+v", r)
	}

	changed := slices.Clone(sample)
	changed[2].addr = "10.0.0.99"
	c2, _ := merge(t, c1, MergeOptions{GroupName: "Imported", Update: true}, changed...)
	got := hostNamed(t, c2, "db")
	if got.Settings.Env == nil || *got.Settings.Env != "prod" || !reflect.DeepEqual(got.Tags, []string{"critical"}) {
		t.Errorf("update lost manual Env/tags: %+v", got)
	}
}

func TestMergeReusesIdentityByKeyRef(t *testing.T) {
	base := empty()
	base.Identities["i_mine"] = Identity{ID: "i_mine", Name: "my key", KeyRef: "/fake/keys/a"}
	c, r := merge(t, base, opt, sample...)
	if len(c.Identities) != 1 || !reflect.DeepEqual(r.IdentitiesReused, []string{"/fake/keys/a"}) || len(r.IdentitiesAdded) != 0 {
		t.Errorf("identities %v, report %+v", c.Identities, r)
	}
	if id := hostNamed(t, c, "db").Settings.IdentityID; id == nil || *id != "i_mine" {
		t.Errorf("db identity = %v, want i_mine", id)
	}
}

func TestMergeTargetGroup(t *testing.T) {
	base := empty()
	base.Groups["g_top"] = Group{ID: "g_top", Name: "Imported"}
	base.Groups["g_other"] = Group{ID: "g_other", Name: "Other"}
	base.Groups["g_nested"] = Group{ID: "g_nested", Name: "Imported", ParentID: ptr("g_other")}
	c, _ := merge(t, base, opt, sample...)
	if len(c.Groups) != 3 || *hostNamed(t, c, "web").GroupID != "g_top" {
		t.Errorf("did not reuse top-level group: groups %v", c.Groups)
	}

	base = empty()
	base.Groups["g_a"] = Group{ID: "g_a", Name: "Imported"}
	base.Groups["g_b"] = Group{ID: "g_b", Name: "Imported"}
	g, h, i := importOf(sample...)
	if _, _, err := MergeImport(base, g, h, i, opt); err == nil {
		t.Error("two top-level groups with the target name: want error")
	}
}

func TestMergeHostsOnlyMatchedInTargetGroup(t *testing.T) {
	base := empty()
	base.Groups["g_mine"] = Group{ID: "g_mine", Name: "Mine"}
	base.Hosts["h_web"] = Host{ID: "h_web", Name: "web", Address: "10.0.0.1", GroupID: ptr("g_mine")}
	c, r := merge(t, base, opt, imp{name: "web", addr: "10.0.0.1"})
	if !reflect.DeepEqual(r.Added, []string{"web"}) || len(c.Hosts) != 2 {
		t.Errorf("host outside target group was matched: %+v", r)
	}
}

func TestMergeDoesNotMutateBase(t *testing.T) {
	// Built twice from fixed IDs, so the comparison is deep: a write through any pointer shows up.
	build := func() *Catalog {
		return &Catalog{
			Groups:     map[string]Group{"g_imp": {ID: "g_imp", Name: "Imported", Settings: Settings{Port: ptr(22)}}},
			Identities: map[string]Identity{"i_a": {ID: "i_a", Name: "a", KeyRef: "/fake/keys/a"}},
			Hosts: map[string]Host{
				"h_bastion": {ID: "h_bastion", Name: "bastion", Address: "bastion.example.test", GroupID: ptr("g_imp")},
				"h_web": {ID: "h_web", Name: "web", Address: "10.0.0.1", GroupID: ptr("g_imp"), Tags: []string{"x"},
					Settings: Settings{User: ptr("deploy"), IdentityID: ptr("i_a"), JumpHostID: ptr("h_bastion"), Env: ptr(Env("prod"))}},
			},
		}
	}
	base := build()
	changed := slices.Clone(sample)
	changed[1].addr = "10.0.0.50"
	changed[1].user = "root"
	changed = append(changed, imp{name: "new", addr: "10.0.0.3", key: "/fake/keys/b"})
	merge(t, base, MergeOptions{GroupName: "Imported", Update: true}, changed...)
	if !reflect.DeepEqual(base, build()) {
		t.Error("base was mutated")
	}
}

func TestMergeErrors(t *testing.T) {
	g, h, i := importOf(sample...)
	if _, _, err := MergeImport(empty(), g, h, i, MergeOptions{}); err == nil {
		t.Error("empty group name: want error")
	}
	h[1].Settings.JumpHostID = ptr("host:ghost")
	c, _, err := MergeImport(empty(), g, h, i, opt)
	if err == nil || c != nil || !strings.Contains(err.Error(), "host:ghost") {
		t.Errorf("unknown jump: catalog %v, err %v", c, err)
	}
}

func TestMergeTags(t *testing.T) {
	upd := MergeOptions{GroupName: "Imported", Update: true}
	file := []imp{{name: "web", addr: "10.0.0.1", tags: []string{"prod", "eu"}}}
	withTag := func(tags ...string) []imp { return []imp{{name: "web", addr: "10.0.0.1", tags: tags}} }

	c1, r := merge(t, empty(), opt, file...)
	if got := hostNamed(t, c1, "web").Tags; !reflect.DeepEqual(got, []string{"prod", "eu"}) {
		t.Fatalf("added host tags = %v", got)
	}
	if !reflect.DeepEqual(r.TagsAdded, map[string][]string{"web": {"prod", "eu"}}) {
		t.Errorf("TagsAdded on add = %v", r.TagsAdded)
	}

	// Re-import of the same file: unchanged, nothing duplicated.
	c2, r := merge(t, c1, upd, file...)
	if !reflect.DeepEqual(r.Unchanged, []string{"web"}) || len(r.TagsAdded) != 0 ||
		!reflect.DeepEqual(hostNamed(t, c2, "web").Tags, []string{"prod", "eu"}) {
		t.Errorf("same file again: report %+v tags %v", r, hostNamed(t, c2, "web").Tags)
	}

	// The user adds a tag in TAZsh; the unchanged file leaves it alone.
	web := hostNamed(t, c1, "web")
	web.Tags = []string{"prod", "eu", "mine"}
	web.Settings.Env = ptr(Env("dev"))
	c1.Hosts[web.ID] = web
	c3, r := merge(t, c1, upd, file...)
	if !reflect.DeepEqual(r.Unchanged, []string{"web"}) || !reflect.DeepEqual(hostNamed(t, c3, "web"), web) {
		t.Errorf("user tag: report %+v host %+v", r, hostNamed(t, c3, "web"))
	}

	// The file gains a tag. Update=false: skipped and untouched.
	more := withTag("prod", "eu", "new")
	c4, r := merge(t, c1, opt, more...)
	if !reflect.DeepEqual(r.Skipped, []string{"web"}) || !reflect.DeepEqual(hostNamed(t, c4, "web"), web) {
		t.Errorf("new tag, no update: report %+v host %+v", r, hostNamed(t, c4, "web"))
	}
	// Update=true: appended after the user's tags, reported; Env untouched.
	c5, r := merge(t, c1, upd, more...)
	got := hostNamed(t, c5, "web")
	if !reflect.DeepEqual(got.Tags, []string{"prod", "eu", "mine", "new"}) || *got.Settings.Env != "dev" {
		t.Errorf("new tag, update: host %+v", got)
	}
	if !reflect.DeepEqual(r.Updated, []string{"web"}) || !reflect.DeepEqual(r.TagsAdded, map[string][]string{"web": {"new"}}) {
		t.Errorf("new tag, update: report %+v", r)
	}
	if !reflect.DeepEqual(hostNamed(t, c1, "web").Tags, []string{"prod", "eu", "mine"}) {
		t.Error("base tags changed")
	}

	// The file drops a tag it added earlier: it stays, and the host is unchanged.
	c6, r := merge(t, c1, upd, withTag("prod")...)
	if !reflect.DeepEqual(r.Unchanged, []string{"web"}) || !reflect.DeepEqual(hostNamed(t, c6, "web").Tags, []string{"prod", "eu", "mine"}) {
		t.Errorf("dropped tag: report %+v tags %v", r, hostNamed(t, c6, "web").Tags)
	}

	// Tag prod never sets Env.
	if env := hostNamed(t, c1, "web"); env.Settings.Env == nil || *env.Settings.Env != "dev" {
		t.Errorf("env changed: %+v", env.Settings.Env)
	}
	if hostNamed(t, c2, "web").Settings.Env != nil {
		t.Error("Tag prod set Env")
	}
}
