package app

import (
	"bytes"
	"context"
	"maps"
	"slices"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/importer"
)

// Import merges an OpenSSH client config into the catalog (catalog.import). It parses only
// req.config: it never follows Include and never opens key files. An import that finds no
// hosts saves nothing and, unless it is a dry run, does not even open the database.
func (a *App) Import(ctx context.Context, req *pb.ImportRequest) (*pb.ImportReport, error) {
	if req.GetGroup() == "" {
		return nil, invalid("group", "group is required")
	}
	res, err := importer.ImportSSHConfig(bytes.NewReader(req.GetConfig()), req.GetGroup())
	if err != nil {
		return nil, invalid("config", "%v", err)
	}
	rep := &pb.ImportReport{HostsFound: i32(len(res.Hosts))}
	for _, w := range res.Warnings {
		rep.Warnings = append(rep.Warnings, &pb.Warning{Code: pb.WarningCode_WARNING_CODE_IMPORT_LINE, Line: i32(w.Line), Message: w.Msg})
	}
	if len(res.Hosts) == 0 && !req.GetDryRun() {
		return rep, nil
	}
	s, err := a.load(ctx, !req.GetDryRun())
	if err != nil {
		return nil, err
	}
	if req.BaseRevision != nil && *req.BaseRevision != int64(s.rev) {
		return nil, errorf(pb.ErrorCode_ERROR_CODE_CONFLICT, "catalog changed since revision %d (now %d)", req.GetBaseRevision(), s.rev)
	}
	merged, m, err := core.MergeImport(s.c, res.Groups, res.Hosts, res.Identities, core.MergeOptions{GroupName: req.GetGroup(), Update: req.GetUpdate()})
	if err != nil {
		return nil, invalid("group", "%v", err)
	}
	rep.Added, rep.Updated, rep.Unchanged, rep.Skipped = m.Added, m.Updated, m.Unchanged, m.Skipped
	rep.IdentitiesAdded, rep.IdentitiesReused = m.IdentitiesAdded, m.IdentitiesReused
	for _, host := range slices.Sorted(maps.Keys(m.TagsAdded)) {
		rep.TagsAdded = append(rep.TagsAdded, &pb.TagsAdded{Host: host, Tags: m.TagsAdded[host]})
	}
	for _, w := range m.Warnings {
		rep.Warnings = append(rep.Warnings, &pb.Warning{Code: pb.WarningCode_WARNING_CODE_IMPORT_MERGE, Message: w})
	}
	rep.Revision = int64(s.rev)
	if req.GetDryRun() {
		return rep, nil
	}
	rev, err := s.st.Save(ctx, merged, s.d, s.rev)
	if err != nil {
		return nil, saveError("", err)
	}
	rep.Saved, rep.Revision = true, int64(rev)
	return rep, nil
}
