package app

import (
	"cmp"
	"math"
	"slices"
	"strings"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
)

var envs = map[core.Env]pb.Env{"": pb.Env_ENV_UNSPECIFIED, "dev": pb.Env_ENV_DEV, "staging": pb.Env_ENV_STAGING, "prod": pb.Env_ENV_PROD}

func toEnv(e core.Env) pb.Env { return envs[e] }

// fromEnv is the core Env of e; false for values this version does not know.
func fromEnv(e pb.Env) (core.Env, bool) {
	for k, v := range envs {
		if v == e {
			return k, true
		}
	}
	return "", false
}

func ptr[T any](v T) *T { return &v }

// i32 converts a port, line number or count. None come near the limit; past it, i32 clamps.
func i32(n int) int32 {
	switch {
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < math.MinInt32:
		return math.MinInt32
	}
	return int32(n)
}

// mapPtr converts an optional value.
func mapPtr[A, B any](a *A, f func(A) B) *B {
	if a == nil {
		return nil
	}
	return ptr(f(*a))
}

func toSettings(s core.Settings) *pb.Settings {
	return &pb.Settings{
		User:       s.User,
		Port:       mapPtr(s.Port, i32),
		IdentityId: s.IdentityID,
		JumpHostId: s.JumpHostID,
		Env:        mapPtr(s.Env, toEnv),
	}
}

func toHost(c *core.Catalog, h core.Host) *pb.Host {
	return &pb.Host{Id: h.ID, Name: h.Name, Address: h.Address, GroupId: h.GroupID, Tags: h.Tags,
		Settings: toSettings(h.Settings), Path: core.HostPath(c, h.ID)}
}

func toGroup(c *core.Catalog, g core.Group) *pb.Group {
	return &pb.Group{Id: g.ID, Name: g.Name, ParentId: g.ParentID, Settings: toSettings(g.Settings), Path: core.GroupPath(c, g.ID)}
}

func toIdentity(i core.Identity) *pb.Identity {
	return &pb.Identity{Id: i.ID, Name: i.Name, Username: i.Username, KeyRef: i.KeyRef}
}

// toCatalog lists hosts and groups by path, identities by name; IDs break ties.
func toCatalog(c *core.Catalog, d core.Defaults, rev int64) *pb.Catalog {
	out := &pb.Catalog{Defaults: &pb.Defaults{User: d.User, Port: i32(d.Port)}, Revision: rev}
	for _, h := range c.Hosts {
		out.Hosts = append(out.Hosts, toHost(c, h))
	}
	for _, g := range c.Groups {
		out.Groups = append(out.Groups, toGroup(c, g))
	}
	for _, i := range c.Identities {
		out.Identities = append(out.Identities, toIdentity(i))
	}
	slices.SortFunc(out.Hosts, func(a, b *pb.Host) int { return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Id, b.Id)) })
	slices.SortFunc(out.Groups, func(a, b *pb.Group) int { return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Id, b.Id)) })
	slices.SortFunc(out.Identities, func(a, b *pb.Identity) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Id, b.Id))
	})
	return out
}

func toSource(c *core.Catalog, s core.Source) *pb.Source {
	switch {
	case s == "host":
		return &pb.Source{Kind: pb.SourceKind_SOURCE_KIND_HOST}
	case s == "identity":
		return &pb.Source{Kind: pb.SourceKind_SOURCE_KIND_IDENTITY}
	case strings.HasPrefix(string(s), "group:"):
		id := strings.TrimPrefix(string(s), "group:")
		return &pb.Source{Kind: pb.SourceKind_SOURCE_KIND_GROUP, GroupId: id, GroupPath: core.GroupPath(c, id)}
	}
	return &pb.Source{Kind: pb.SourceKind_SOURCE_KIND_DEFAULT}
}

func toConfig(c *core.Catalog, cfg core.EffectiveConfig) *pb.EffectiveConfig {
	out := &pb.EffectiveConfig{
		HostId: cfg.HostID, Path: core.HostPath(c, cfg.HostID), Address: cfg.Address, User: cfg.User,
		Port: i32(cfg.Port), Env: toEnv(cfg.Env),
		Sources: &pb.Sources{
			User: toSource(c, cfg.Sources.User), Port: toSource(c, cfg.Sources.Port), Identity: toSource(c, cfg.Sources.Identity),
			JumpHost: toSource(c, cfg.Sources.JumpHost), Env: toSource(c, cfg.Sources.Env),
		},
	}
	if cfg.Identity != nil {
		out.Identity = toIdentity(*cfg.Identity)
	}
	for _, j := range cfg.JumpChain {
		out.JumpChain = append(out.JumpChain, toConfig(c, j))
	}
	return out
}

func fromSettings(s *pb.Settings) core.Settings {
	if s == nil {
		return core.Settings{}
	}
	out := core.Settings{User: s.User, IdentityID: s.IdentityId, JumpHostID: s.JumpHostId,
		Port: mapPtr(s.Port, func(p int32) int { return int(p) })}
	if s.Env != nil {
		e, _ := fromEnv(s.GetEnv()) // unknown: no env
		out.Env = &e
	}
	return out
}

// fromCatalog is c as the core sees it; paths in c are ignored.
func fromCatalog(c *pb.Catalog) (*core.Catalog, core.Defaults) {
	out := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	for _, h := range c.GetHosts() {
		out.Hosts[h.GetId()] = core.Host{ID: h.GetId(), Name: h.GetName(), Address: h.GetAddress(), GroupID: h.GroupId,
			Tags: h.GetTags(), Settings: fromSettings(h.GetSettings())}
	}
	for _, g := range c.GetGroups() {
		out.Groups[g.GetId()] = core.Group{ID: g.GetId(), Name: g.GetName(), ParentID: g.ParentId, Settings: fromSettings(g.GetSettings())}
	}
	for _, i := range c.GetIdentities() {
		out.Identities[i.GetId()] = core.Identity{ID: i.GetId(), Name: i.GetName(), Username: i.Username, KeyRef: i.GetKeyRef()}
	}
	return out, core.Defaults{User: c.GetDefaults().GetUser(), Port: int(c.GetDefaults().GetPort())}
}
