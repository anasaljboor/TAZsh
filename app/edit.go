package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
)

var settingNames = map[pb.SettingField]string{
	pb.SettingField_SETTING_FIELD_USER: "user", pb.SettingField_SETTING_FIELD_PORT: "port",
	pb.SettingField_SETTING_FIELD_IDENTITY: "identity", pb.SettingField_SETTING_FIELD_JUMP_HOST: "jump host",
	pb.SettingField_SETTING_FIELD_ENV: "env",
}

// applySettings writes p into s, refs looked up in c; field names p in the request.
func applySettings(c *core.Catalog, s *core.Settings, p *pb.SettingsPatch, field string) error {
	if p == nil {
		return nil
	}
	set := map[pb.SettingField]bool{
		pb.SettingField_SETTING_FIELD_USER: p.User != nil, pb.SettingField_SETTING_FIELD_PORT: p.Port != nil,
		pb.SettingField_SETTING_FIELD_IDENTITY: p.IdentityRef != nil, pb.SettingField_SETTING_FIELD_JUMP_HOST: p.JumpHostRef != nil,
		pb.SettingField_SETTING_FIELD_ENV: p.Env != nil,
	}
	for _, f := range p.GetUnset() {
		name, ok := settingNames[f]
		switch {
		case !ok:
			return invalid(field+".unset", "unknown setting field %v", f)
		case set[f]:
			return invalid(field+".unset", "%s is both set and unset", name)
		}
	}
	if p.User != nil {
		if p.GetUser() == "" {
			return invalid(field+".user", "user needs a value (unset it to inherit)")
		}
		s.User = ptr(p.GetUser())
	}
	if p.Port != nil {
		if p.GetPort() < 1 || p.GetPort() > 65535 {
			return invalid(field+".port", "port must be 1-65535, got %d", p.GetPort())
		}
		s.Port = ptr(int(p.GetPort()))
	}
	if p.Env != nil {
		e, ok := fromEnv(p.GetEnv())
		if !ok || e == "" {
			return invalid(field+".env", "env must be dev, staging or prod (unset it to inherit)")
		}
		s.Env = &e
	}
	if p.IdentityRef != nil {
		id, err := core.LookupIdentity(c, p.GetIdentityRef())
		if err != nil {
			return lookupError(field+".identity_ref", err)
		}
		s.IdentityID = &id
	}
	if p.JumpHostRef != nil {
		id, err := core.LookupHost(c, p.GetJumpHostRef())
		if err != nil {
			return lookupError(field+".jump_host_ref", err)
		}
		s.JumpHostID = &id
	}
	for _, f := range p.GetUnset() {
		switch f {
		case pb.SettingField_SETTING_FIELD_USER:
			s.User = nil
		case pb.SettingField_SETTING_FIELD_PORT:
			s.Port = nil
		case pb.SettingField_SETTING_FIELD_IDENTITY:
			s.IdentityID = nil
		case pb.SettingField_SETTING_FIELD_JUMP_HOST:
			s.JumpHostID = nil
		case pb.SettingField_SETTING_FIELD_ENV:
			s.Env = nil
		}
	}
	return nil
}

func checkTags(field string, tags []string) error {
	for _, t := range tags {
		if err := core.CheckTag(t); err != nil {
			return invalid(field, "%v", err)
		}
	}
	return nil
}

// addTags appends the tags that are not there yet, keeping order.
func addTags(have, add []string) []string {
	for _, t := range add {
		if !slices.Contains(have, t) {
			have = append(have, t)
		}
	}
	return have
}

// AddHost adds a host (host.add).
func (a *App) AddHost(ctx context.Context, req *pb.AddHostRequest) (*pb.ChangeResponse, error) {
	p := cmp.Or(req.GetHost(), &pb.HostPatch{})
	switch {
	case p.GetAddress() == "":
		return nil, invalid("host.address", "address is required")
	case len(p.GetTagsRemove()) > 0:
		return nil, invalid("host.tags_remove", "a new host has no tags to remove")
	case len(p.GetSettings().GetUnset()) > 0:
		return nil, invalid("host.settings.unset", "a new host has nothing to unset")
	}
	if err := checkTags("host.tags_add", p.GetTagsAdd()); err != nil {
		return nil, err
	}
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		h := core.Host{ID: core.NewID("h"), Name: p.GetName(), Address: p.GetAddress(), Tags: addTags(nil, p.GetTagsAdd())}
		if req.GetGroupRef() != "" {
			gid, err := core.LookupGroup(c, req.GetGroupRef())
			if err != nil {
				return nil, lookupError("group_ref", err)
			}
			h.GroupID = &gid
		}
		if err := applySettings(c, &h.Settings, p.GetSettings(), "host.settings"); err != nil {
			return nil, err
		}
		c.Hosts[h.ID] = h
		return &pb.ChangeResponse{Id: h.ID, Path: core.HostPath(c, h.ID)}, nil
	})
}

// EditHost changes a host (host.edit).
func (a *App) EditHost(ctx context.Context, req *pb.EditHostRequest) (*pb.ChangeResponse, error) {
	p := cmp.Or(req.GetPatch(), &pb.HostPatch{})
	if p.Address != nil && p.GetAddress() == "" {
		return nil, invalid("patch.address", "address needs a value")
	}
	if err := checkTags("patch.tags_add", p.GetTagsAdd()); err != nil {
		return nil, err
	}
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupHost(c, req.GetHostRef())
		if err != nil {
			return nil, lookupError("host_ref", err)
		}
		h := c.Hosts[id]
		if p.Name != nil {
			h.Name = p.GetName()
		}
		if p.Address != nil {
			h.Address = p.GetAddress()
		}
		h.Tags = slices.DeleteFunc(addTags(h.Tags, p.GetTagsAdd()), func(t string) bool { return slices.Contains(p.GetTagsRemove(), t) })
		if err := applySettings(c, &h.Settings, p.GetSettings(), "patch.settings"); err != nil {
			return nil, err
		}
		c.Hosts[id] = h
		return &pb.ChangeResponse{Id: id, Path: core.HostPath(c, id)}, nil
	})
}

// MoveHost moves a host into a group, or to the top level for group_ref "" (host.move).
func (a *App) MoveHost(ctx context.Context, req *pb.MoveHostRequest) (*pb.ChangeResponse, error) {
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupHost(c, req.GetHostRef())
		if err != nil {
			return nil, lookupError("host_ref", err)
		}
		from := core.HostPath(c, id)
		h := c.Hosts[id]
		h.GroupID = nil
		if req.GetGroupRef() != "" {
			gid, err := core.LookupGroup(c, req.GetGroupRef())
			if err != nil {
				return nil, lookupError("group_ref", err)
			}
			h.GroupID = &gid
		}
		c.Hosts[id] = h
		return &pb.ChangeResponse{Id: id, Path: core.HostPath(c, id), PreviousPath: from}, nil
	})
}

// RemoveHost removes a host; IN_USE while another host or a group jumps through it (host.remove).
func (a *App) RemoveHost(ctx context.Context, req *pb.RemoveHostRequest) (*pb.ChangeResponse, error) {
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupHost(c, req.GetHostRef())
		if err != nil {
			return nil, lookupError("host_ref", err)
		}
		// ponytail: no recursive remove; upgrade path is a recursive flag the front end confirms.
		users := users(c, func(s core.Settings) *string { return s.JumpHostID }, id)
		if len(users) > 0 {
			return nil, inUse(users, "host %s is still the jump host of: %s", core.HostPath(c, id), strings.Join(users, ", "))
		}
		path := core.HostPath(c, id)
		delete(c.Hosts, id)
		return &pb.ChangeResponse{Id: id, Path: path}, nil
	})
}

// users lists the hosts, then the groups, whose own settings point at id through field,
// as "host PATH" / "group PATH" in ID order. A host is not its own user.
func users(c *core.Catalog, field func(core.Settings) *string, id string) []string {
	var out []string
	for _, hid := range slices.Sorted(maps.Keys(c.Hosts)) {
		if v := field(c.Hosts[hid].Settings); v != nil && *v == id && hid != id {
			out = append(out, "host "+core.HostPath(c, hid))
		}
	}
	for _, gid := range slices.Sorted(maps.Keys(c.Groups)) {
		if v := field(c.Groups[gid].Settings); v != nil && *v == id {
			out = append(out, "group "+core.GroupPath(c, gid))
		}
	}
	return out
}

func inUse(dependants []string, format string, a ...any) *Error {
	e := errorf(pb.ErrorCode_ERROR_CODE_IN_USE, format, a...)
	e.Dependants = dependants
	return e
}

// AddGroup adds a group, under group.parent_ref when it is set and not "" (group.add).
func (a *App) AddGroup(ctx context.Context, req *pb.AddGroupRequest) (*pb.ChangeResponse, error) {
	p := cmp.Or(req.GetGroup(), &pb.GroupPatch{})
	if len(p.GetSettings().GetUnset()) > 0 {
		return nil, invalid("group.settings.unset", "a new group has nothing to unset")
	}
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		g := core.Group{ID: core.NewID("g"), Name: p.GetName()}
		if p.GetParentRef() != "" {
			pid, err := core.LookupGroup(c, p.GetParentRef())
			if err != nil {
				return nil, lookupError("group.parent_ref", err)
			}
			g.ParentID = &pid
		}
		if err := applySettings(c, &g.Settings, p.GetSettings(), "group.settings"); err != nil {
			return nil, err
		}
		c.Groups[g.ID] = g
		return &pb.ChangeResponse{Id: g.ID, Path: core.GroupPath(c, g.ID)}, nil
	})
}

// EditGroup changes a group; patch.parent_ref "" moves it to the top level (group.edit).
func (a *App) EditGroup(ctx context.Context, req *pb.EditGroupRequest) (*pb.ChangeResponse, error) {
	p := cmp.Or(req.GetPatch(), &pb.GroupPatch{})
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupGroup(c, req.GetGroupRef())
		if err != nil {
			return nil, lookupError("group_ref", err)
		}
		g := c.Groups[id]
		if p.Name != nil {
			g.Name = p.GetName()
		}
		switch {
		case p.ParentRef == nil:
		case p.GetParentRef() == "":
			g.ParentID = nil
		default:
			pid, err := core.LookupGroup(c, p.GetParentRef())
			if err != nil {
				return nil, lookupError("patch.parent_ref", err)
			}
			// Validate would report a cycle too; this says it in the user's terms. Load validated c, so the walk ends.
			for q := &pid; q != nil; q = c.Groups[*q].ParentID {
				if *q == id {
					return nil, invalid("patch.parent_ref", "cannot move group %s under %s: that group is inside it",
						core.GroupPath(c, id), core.GroupPath(c, pid))
				}
			}
			g.ParentID = &pid
		}
		if err := applySettings(c, &g.Settings, p.GetSettings(), "patch.settings"); err != nil {
			return nil, err
		}
		c.Groups[id] = g
		return &pb.ChangeResponse{Id: id, Path: core.GroupPath(c, id)}, nil
	})
}

// RemoveGroup removes an empty group; IN_USE while it holds groups or hosts (group.remove).
func (a *App) RemoveGroup(ctx context.Context, req *pb.RemoveGroupRequest) (*pb.ChangeResponse, error) {
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupGroup(c, req.GetGroupRef())
		if err != nil {
			return nil, lookupError("group_ref", err)
		}
		// ponytail: no recursive remove; upgrade path is a recursive flag the front end confirms.
		var inside []string
		for _, gid := range slices.Sorted(maps.Keys(c.Groups)) {
			if p := c.Groups[gid].ParentID; p != nil && *p == id {
				inside = append(inside, "group "+core.GroupPath(c, gid))
			}
		}
		for _, hid := range slices.Sorted(maps.Keys(c.Hosts)) {
			if g := c.Hosts[hid].GroupID; g != nil && *g == id {
				inside = append(inside, "host "+core.HostPath(c, hid))
			}
		}
		if len(inside) > 0 {
			return nil, inUse(inside, "group %s is not empty: %s", core.GroupPath(c, id), strings.Join(inside, ", "))
		}
		path := core.GroupPath(c, id)
		delete(c.Groups, id)
		return &pb.ChangeResponse{Id: id, Path: path}, nil
	})
}

// AddIdentity adds an identity (identity.add). It warns about the key path without reading the file.
func (a *App) AddIdentity(ctx context.Context, req *pb.AddIdentityRequest) (*pb.ChangeResponse, error) {
	p := cmp.Or(req.GetIdentity(), &pb.IdentityPatch{})
	switch {
	case p.GetKeyRef() == "":
		return nil, invalid("identity.key_ref", "key_ref is required")
	case p.Username != nil && p.GetUsername() == "":
		return nil, invalid("identity.username", "username needs a value")
	case len(p.GetUnset()) > 0:
		return nil, invalid("identity.unset", "a new identity has nothing to unset")
	}
	if err := core.CheckKeyRef(p.GetKeyRef()); err != nil {
		return nil, invalid("identity.key_ref", "%v", err) // the message never holds the value
	}
	warnings := a.keyWarnings(p.GetKeyRef())
	resp, err := a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		if err := nameFree(c, p.GetName(), "", "identity.name"); err != nil {
			return nil, err
		}
		i := core.Identity{ID: core.NewID("i"), Name: p.GetName(), KeyRef: p.GetKeyRef(), Username: p.Username}
		c.Identities[i.ID] = i
		return &pb.ChangeResponse{Id: i.ID, Path: i.Name}, nil
	})
	return withWarnings(resp, err, warnings)
}

// EditIdentity changes an identity (identity.edit).
func (a *App) EditIdentity(ctx context.Context, req *pb.EditIdentityRequest) (*pb.ChangeResponse, error) {
	p := cmp.Or(req.GetPatch(), &pb.IdentityPatch{})
	for _, f := range p.GetUnset() {
		switch {
		case f != pb.IdentityField_IDENTITY_FIELD_USERNAME:
			return nil, invalid("patch.unset", "identities can only unset username")
		case p.Username != nil:
			return nil, invalid("patch.unset", "username is both set and unset")
		}
	}
	switch {
	case p.Username != nil && p.GetUsername() == "":
		return nil, invalid("patch.username", "username needs a value (unset it instead)")
	case p.KeyRef != nil && p.GetKeyRef() == "":
		return nil, invalid("patch.key_ref", "key_ref needs a value")
	}
	if p.KeyRef != nil {
		if err := core.CheckKeyRef(p.GetKeyRef()); err != nil {
			return nil, invalid("patch.key_ref", "%v", err)
		}
	}
	var warnings []*pb.Warning
	if p.KeyRef != nil {
		warnings = a.keyWarnings(p.GetKeyRef())
	}
	resp, err := a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupIdentity(c, req.GetIdentityRef())
		if err != nil {
			return nil, lookupError("identity_ref", err)
		}
		i := c.Identities[id]
		if p.Name != nil {
			if err := nameFree(c, p.GetName(), id, "patch.name"); err != nil {
				return nil, err
			}
			i.Name = p.GetName()
		}
		if p.KeyRef != nil {
			i.KeyRef = p.GetKeyRef()
		}
		if p.Username != nil {
			i.Username = p.Username
		}
		if len(p.GetUnset()) > 0 {
			i.Username = nil
		}
		c.Identities[id] = i
		return &pb.ChangeResponse{Id: id, Path: i.Name}, nil
	})
	return withWarnings(resp, err, warnings)
}

// RemoveIdentity removes an identity; IN_USE while a host or group uses it (identity.remove).
func (a *App) RemoveIdentity(ctx context.Context, req *pb.RemoveIdentityRequest) (*pb.ChangeResponse, error) {
	return a.change(ctx, req.BaseRevision, func(c *core.Catalog) (*pb.ChangeResponse, error) {
		id, err := core.LookupIdentity(c, req.GetIdentityRef())
		if err != nil {
			return nil, lookupError("identity_ref", err)
		}
		// ponytail: no recursive remove; upgrade path is a recursive flag the front end confirms.
		if users := users(c, func(s core.Settings) *string { return s.IdentityID }, id); len(users) > 0 {
			return nil, inUse(users, "identity %s is still used by: %s", c.Identities[id].Name, strings.Join(users, ", "))
		}
		name := c.Identities[id].Name
		delete(c.Identities, id)
		return &pb.ChangeResponse{Id: id, Path: name}, nil
	})
}

// withWarnings puts ws on the response, or on the error when the change failed:
// a warning about a key path is worth showing either way.
func withWarnings(resp *pb.ChangeResponse, err error, ws []*pb.Warning) (*pb.ChangeResponse, error) {
	if err != nil {
		e := *asError(err)
		e.Warnings = ws
		return nil, &e
	}
	resp.Warnings = ws
	return resp, nil
}

// nameFree refuses an identity name another identity (other than self) already uses.
func nameFree(c *core.Catalog, name, self, field string) error {
	for id, i := range c.Identities {
		if i.Name == name && id != self {
			return invalid(field, "identity name %q is already used by %s", name, id)
		}
	}
	return nil
}

// keyWarnings checks a key path without reading the file: it only stats it.
// KeyRef is stored as written; "~/" ("~\" on Windows) is expanded here only for the check.
func (a *App) keyWarnings(key string) []*pb.Warning {
	var ws []*pb.Warning
	if strings.HasSuffix(key, ".pub") {
		ws = append(ws, &pb.Warning{Code: pb.WarningCode_WARNING_CODE_KEY_IS_PUBLIC, Subject: key,
			Message: key + ": this is the public key; use the private key path"})
	}
	path := key
	if rest, ok := core.HomeRelative(key); ok {
		home, err := a.opt.Paths.Home()
		if err != nil {
			return ws
		}
		path = filepath.Join(home, rest)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		ws = append(ws, &pb.Warning{Code: pb.WarningCode_WARNING_CODE_KEY_NOT_FOUND, Subject: key,
			Message: fmt.Sprintf("%s does not exist (saved anyway)", key)})
	}
	return ws
}

// CheckTag says why tag is not a valid tag, for front ends that check input as it is typed.
func CheckTag(tag string) error { return core.CheckTag(tag) } //nolint:wrapcheck // says what is wrong with tag

// CheckKeyRef says why ref cannot be a key reference (e.g. it holds key material). The error never contains ref.
func CheckKeyRef(ref string) error { return core.CheckKeyRef(ref) } //nolint:wrapcheck // says what is wrong with ref
