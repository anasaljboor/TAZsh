package app

import (
	"context"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
)

// GetCatalog returns the whole catalog and every host's resolution (catalog.get).
func (a *App) GetCatalog(ctx context.Context, _ *pb.GetCatalogRequest) (*pb.GetCatalogResponse, error) {
	s, err := a.load(ctx, false)
	if err != nil {
		return nil, err
	}
	return resolveAll(s.c, s.d, int64(s.rev)), nil
}

// ResolveCatalog is the catalog.get response for a catalog held as data (one a front end
// built or received), without the store: paths and resolutions are worked out from c alone.
// Hosts that do not resolve carry their error, as in catalog.get.
func ResolveCatalog(c *pb.Catalog) *pb.GetCatalogResponse {
	cc, d := fromCatalog(c)
	return resolveAll(cc, d, c.GetRevision())
}

func resolveAll(c *core.Catalog, d core.Defaults, rev int64) *pb.GetCatalogResponse {
	out := &pb.GetCatalogResponse{Catalog: toCatalog(c, d, rev)}
	for _, h := range out.Catalog.Hosts {
		r := &pb.Resolution{HostId: h.Id}
		if cfg, err := core.Resolve(c, h.Id, d); err != nil {
			r.Error = invalid("host_ref", "%v", err).Proto()
		} else {
			r.Config = toConfig(c, cfg)
		}
		out.Resolutions = append(out.Resolutions, r)
	}
	return out
}

// ResolveHost works out a host's effective settings and where each comes from (host.resolve).
func (a *App) ResolveHost(ctx context.Context, req *pb.ResolveHostRequest) (*pb.ResolveHostResponse, error) {
	s, err := a.load(ctx, false)
	if err != nil {
		return nil, err
	}
	cfg, err := resolve(s, req.GetHostRef())
	if err != nil {
		return nil, err
	}
	return &pb.ResolveHostResponse{Config: toConfig(s.c, cfg), Host: toHost(s.c, s.c.Hosts[cfg.HostID])}, nil
}

func resolve(s snapshot, ref string) (core.EffectiveConfig, error) {
	id, err := core.LookupHost(s.c, ref)
	if err != nil {
		return core.EffectiveConfig{}, lookupError("host_ref", err)
	}
	cfg, err := core.Resolve(s.c, id, s.d)
	if err != nil {
		return core.EffectiveConfig{}, invalid("host_ref", "%v", err)
	}
	return cfg, nil
}

// LookupHost turns a host ref into its ID (host.lookup).
func (a *App) LookupHost(ctx context.Context, req *pb.LookupRequest) (*pb.LookupResponse, error) {
	return a.lookup(ctx, req, core.LookupHost, core.HostPath)
}

// LookupGroup turns a group ref into its ID (group.lookup).
func (a *App) LookupGroup(ctx context.Context, req *pb.LookupRequest) (*pb.LookupResponse, error) {
	return a.lookup(ctx, req, core.LookupGroup, core.GroupPath)
}

// LookupIdentity turns an identity ref into its ID; path is its name (identity.lookup).
func (a *App) LookupIdentity(ctx context.Context, req *pb.LookupRequest) (*pb.LookupResponse, error) {
	return a.lookup(ctx, req, core.LookupIdentity, func(c *core.Catalog, id string) string { return c.Identities[id].Name })
}

func (a *App) lookup(ctx context.Context, req *pb.LookupRequest, find func(*core.Catalog, string) (string, error),
	path func(*core.Catalog, string) string) (*pb.LookupResponse, error) {
	s, err := a.load(ctx, false)
	if err != nil {
		return nil, err
	}
	id, err := find(s.c, req.GetRef())
	if err != nil {
		return nil, lookupError("ref", err)
	}
	return &pb.LookupResponse{Id: id, Path: path(s.c, id)}, nil
}
