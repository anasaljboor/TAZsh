package core

import (
	"fmt"
	"slices"
	"strings"
)

const (
	maxGroupDepth = 10
	maxJumpDepth  = 5
)

// Source says where a resolved value came from: "host", "group:<GroupID>",
// "identity" or "default".
type Source string

// Sources records the Source of every inherited field.
type Sources struct {
	User     Source
	Port     Source
	Identity Source
	JumpHost Source
	Env      Source
}

// EffectiveConfig is a host's final settings after inheritance.
type EffectiveConfig struct {
	HostID    string
	Address   string
	User      string
	Port      int
	Identity  *Identity // nil when no identity applies; a copy, not the catalog's
	Env       Env
	JumpChain []EffectiveConfig // outermost jump first
	Sources   Sources
}

// layer is one level of the lookup chain: the host, then each group upwards.
type layer struct {
	src Source
	s   Settings
}

// Resolve works out the effective settings of a host: host overrides its
// group, a group overrides its parent, and defaults fill in the rest.
// It never mutates c.
func Resolve(c *Catalog, hostID string, d Defaults) (EffectiveConfig, error) {
	return resolve(c, hostID, d, nil)
}

// resolve does the work; path holds the hosts that jump through hostID, target first.
func resolve(c *Catalog, hostID string, d Defaults, path []string) (EffectiveConfig, error) {
	h, ok := c.Hosts[hostID]
	if !ok {
		return EffectiveConfig{}, fmt.Errorf("resolve host %q: unknown host", hostID)
	}
	if h.Address == "" {
		return EffectiveConfig{}, fmt.Errorf("resolve host %q: empty address", hostID)
	}
	layers, err := chain(c, h)
	if err != nil {
		return EffectiveConfig{}, fmt.Errorf("resolve host %q: %w", hostID, err)
	}

	cfg := EffectiveConfig{HostID: hostID, Address: h.Address}

	port, src := pick(layers, func(s Settings) *int { return s.Port })
	cfg.Port, cfg.Sources.Port = valueOr(port, d.Port), src

	env, src := pick(layers, func(s Settings) *Env { return s.Env })
	cfg.Env, cfg.Sources.Env = valueOr(env, ""), src

	idID, src := pick(layers, func(s Settings) *string { return s.IdentityID })
	cfg.Sources.Identity = src
	if idID != nil {
		ident, ok := c.Identities[*idID]
		if !ok {
			return EffectiveConfig{}, fmt.Errorf("resolve host %q: unknown identity %q (set on %s)", hostID, *idID, src)
		}
		cfg.Identity = &ident
	}

	user, src := pick(layers, func(s Settings) *string { return s.User })
	switch {
	case user != nil:
		cfg.User, cfg.Sources.User = *user, src
	case cfg.Identity != nil && cfg.Identity.Username != nil:
		cfg.User, cfg.Sources.User = *cfg.Identity.Username, "identity"
	default:
		cfg.User, cfg.Sources.User = d.User, "default"
	}

	jumpID, src := pick(layers, func(s Settings) *string { return s.JumpHostID })
	if jumpID != nil && *jumpID == hostID && src != "host" {
		jumpID, src = nil, "default" // a bastion inside the group it serves does not jump through itself
	}
	cfg.Sources.JumpHost = src
	if jumpID != nil {
		path = append(slices.Clip(path), hostID)
		if slices.Contains(path, *jumpID) {
			return EffectiveConfig{}, fmt.Errorf("resolve host %q: jump cycle %s -> %q", path[0], quoteJoin(path), *jumpID)
		}
		if len(path) > maxJumpDepth {
			return EffectiveConfig{}, fmt.Errorf("resolve host %q: jump depth exceeds %d", path[0], maxJumpDepth)
		}
		jump, err := resolve(c, *jumpID, d, path)
		if err != nil {
			return EffectiveConfig{}, fmt.Errorf("jump host of %q: %w", hostID, err)
		}
		cfg.JumpChain = append(slices.Clip(jump.JumpChain), jump)
	}
	return cfg, nil
}

// chain returns the host's own settings followed by each group's, nearest first.
func chain(c *Catalog, h Host) ([]layer, error) {
	layers := []layer{{"host", h.Settings}}
	var seen []string
	for id := h.GroupID; id != nil; {
		if slices.Contains(seen, *id) {
			return nil, fmt.Errorf("group cycle %s -> %q", quoteJoin(seen), *id)
		}
		if len(seen) == maxGroupDepth {
			return nil, fmt.Errorf("group depth exceeds %d at %q", maxGroupDepth, *id)
		}
		g, ok := c.Groups[*id]
		if !ok {
			return nil, fmt.Errorf("unknown group %q", *id)
		}
		seen = append(seen, *id)
		layers = append(layers, layer{Source("group:" + *id), g.Settings})
		id = g.ParentID
	}
	return layers, nil
}

// pick returns the first value set in layers and where it came from, or (nil, "default").
func pick[T any](layers []layer, get func(Settings) *T) (*T, Source) {
	for _, l := range layers {
		if v := get(l.s); v != nil {
			return v, l.src
		}
	}
	return nil, "default"
}

func valueOr[T any](v *T, def T) T {
	if v == nil {
		return def
	}
	return *v
}

func quoteJoin(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = fmt.Sprintf("%q", id)
	}
	return strings.Join(q, " -> ")
}
