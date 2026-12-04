package core

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// MergeOptions controls MergeImport.
type MergeOptions struct {
	GroupName string // target top-level group, e.g. "Imported"
	Update    bool   // overwrite changed hosts instead of skipping them
}

// MergeReport says what MergeImport did. Host lists hold names, identity lists hold KeyRefs.
type MergeReport struct {
	Added, Updated, Unchanged, Skipped []string
	IdentitiesAdded, IdentitiesReused  []string
	TagsAdded                          map[string][]string // host name -> tags the import added
	Warnings                           []string
}

// MergeImport merges an import (importer.ImportResult's fields) into a copy of base.
// It never mutates base. Every imported host lands in the top-level group named
// opt.GroupName, so the imported groups themselves are not used.
//
// Hosts are matched by name inside that group. Only the fields an ssh config can
// carry (Address, User, Port, IdentityID, JumpHostID) are compared and updated.
// Tags are only ever added, never removed; Env belongs to the user and is never touched.
func MergeImport(base *Catalog, _ []Group, hosts []Host, ids []Identity, opt MergeOptions) (*Catalog, MergeReport, error) {
	var r MergeReport
	if opt.GroupName == "" {
		return nil, MergeReport{}, errors.New("merge import: empty group name")
	}
	c := &Catalog{Hosts: clone(base.Hosts), Groups: clone(base.Groups), Identities: clone(base.Identities)}

	groupID, err := targetGroup(c, opt.GroupName)
	if err != nil {
		return nil, MergeReport{}, err
	}

	// Identities: same KeyRef anywhere in the catalog → reuse.
	byKey := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(c.Identities)) {
		if k := c.Identities[id].KeyRef; byKey[k] == "" {
			byKey[k] = id
		}
	}
	idMap := map[string]string{} // importer ID -> catalog ID
	for _, i := range ids {
		if id, ok := byKey[i.KeyRef]; ok {
			idMap[i.ID] = id
			r.IdentitiesReused = append(r.IdentitiesReused, i.KeyRef)
			continue
		}
		tmp := i.ID
		i.ID = NewID("i")
		c.Identities[i.ID], byKey[i.KeyRef], idMap[tmp] = i, i.ID, i.ID
		r.IdentitiesAdded = append(r.IdentitiesAdded, i.KeyRef)
	}

	// Hosts: map every importer ID first, so jumps to hosts further down resolve.
	// ponytail: hosts the user moved to another group are not matched and get re-added; upgrade by matching on an import fingerprint.
	existing := map[string][]string{} // name -> host IDs in the target group
	for _, id := range slices.Sorted(maps.Keys(c.Hosts)) {
		if h := c.Hosts[id]; h.GroupID != nil && *h.GroupID == groupID {
			existing[h.Name] = append(existing[h.Name], id)
		}
	}
	hostMap := map[string]string{} // importer ID -> catalog ID
	for _, h := range hosts {
		if m := existing[h.Name]; len(m) > 0 {
			hostMap[h.ID] = m[0]
		} else {
			hostMap[h.ID] = NewID("h")
		}
	}

	for _, h := range hosts {
		s := h.Settings
		if s.IdentityID, err = remap(s.IdentityID, idMap, h.Name, "identity"); err != nil {
			return nil, MergeReport{}, err
		}
		if s.JumpHostID, err = remap(s.JumpHostID, hostMap, h.Name, "jump host"); err != nil {
			return nil, MergeReport{}, err
		}
		id := hostMap[h.ID]
		old, found := c.Hosts[id]
		var newTags []string // imported tags the host does not have yet
		for _, tag := range h.Tags {
			if !slices.Contains(old.Tags, tag) {
				newTags = append(newTags, tag)
			}
		}
		switch {
		case !found:
			gid := groupID
			c.Hosts[id] = Host{ID: id, Name: h.Name, Address: h.Address, GroupID: &gid, Tags: newTags, Settings: s}
			r.Added = append(r.Added, h.Name)
			r.addTags(h.Name, newTags)
		case len(existing[h.Name]) > 1:
			r.Skipped = append(r.Skipped, h.Name)
			r.Warnings = append(r.Warnings, fmt.Sprintf("%d hosts named %q in group %q; none was changed", len(existing[h.Name]), h.Name, opt.GroupName))
		case old.Address == h.Address && same(old.Settings.User, s.User) && same(old.Settings.Port, s.Port) &&
			same(old.Settings.IdentityID, s.IdentityID) && same(old.Settings.JumpHostID, s.JumpHostID) && len(newTags) == 0:
			r.Unchanged = append(r.Unchanged, h.Name)
		case !opt.Update:
			r.Skipped = append(r.Skipped, h.Name)
		default:
			old.Address = h.Address
			old.Settings.User, old.Settings.Port = s.User, s.Port
			old.Settings.IdentityID, old.Settings.JumpHostID = s.IdentityID, s.JumpHostID
			// ponytail: tags are only added; upgrade by remembering which tags came from the file, so removed ones can go.
			old.Tags = append(slices.Clip(old.Tags), newTags...) // Clip: never append into base's array
			c.Hosts[id] = old
			r.Updated = append(r.Updated, h.Name)
			r.addTags(h.Name, newTags)
		}
	}

	if err := Validate(c); err != nil {
		return nil, MergeReport{}, fmt.Errorf("merge import: result is invalid: %w", err)
	}
	return c, r, nil
}

func (r *MergeReport) addTags(host string, tags []string) {
	if len(tags) == 0 {
		return
	}
	if r.TagsAdded == nil {
		r.TagsAdded = map[string][]string{}
	}
	r.TagsAdded[host] = tags
}

// targetGroup returns the ID of the top-level group named name, creating it if there is none.
func targetGroup(c *Catalog, name string) (string, error) {
	var found []string
	for _, id := range slices.Sorted(maps.Keys(c.Groups)) {
		if g := c.Groups[id]; g.ParentID == nil && g.Name == name {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		id := NewID("g")
		c.Groups[id] = Group{ID: id, Name: name}
		return id, nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("merge import: %d top-level groups named %q (%s); rename one first", len(found), name, strings.Join(found, ", "))
	}
}

// remap rewrites an importer ID reference to its catalog ID.
func remap(id *string, m map[string]string, host, what string) (*string, error) {
	if id == nil {
		return nil, nil
	}
	v, ok := m[*id]
	if !ok {
		return nil, fmt.Errorf("merge import: host %q: unknown %s %q in import", host, what, *id)
	}
	return &v, nil
}

func same[T comparable](a, b *T) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// clone copies a map; values are copied, never written through.
func clone[V any](m map[string]V) map[string]V {
	out := make(map[string]V, len(m))
	maps.Copy(out, m)
	return out
}
