package core

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var (
	// ErrNotFound means no host, group or identity matches a reference.
	ErrNotFound = errors.New("not found")
	// ErrAmbiguous means a reference matches more than one entity; the error lists them.
	ErrAmbiguous = errors.New("ambiguous")
)

const pathSep = " / "

// GroupPath is the display path of a group from the top level, e.g. "acme / prod".
func GroupPath(c *Catalog, groupID string) string {
	var names []string
	// Bounded walk, so a broken catalog cannot loop; Validate keeps real ones within maxGroupDepth.
	for id, n := &groupID, 0; id != nil && n <= maxGroupDepth; n++ {
		g, ok := c.Groups[*id]
		if !ok {
			names = append(names, *id)
			break
		}
		names = append(names, g.Name)
		id = g.ParentID
	}
	slices.Reverse(names)
	return strings.Join(names, pathSep)
}

// HostPath is the display path of a host, e.g. "acme / prod / db-1".
func HostPath(c *Catalog, hostID string) string {
	h := c.Hosts[hostID]
	if h.GroupID == nil {
		return h.Name
	}
	return GroupPath(c, *h.GroupID) + pathSep + h.Name
}

// LookupHost finds a host by ID, by full path ("acme/prod/db-1") or by a bare name that matches one host.
func LookupHost(c *Catalog, ref string) (string, error) {
	return lookup("host", ref, c.Hosts, func(id string) string { return HostPath(c, id) },
		func(h Host) string { return h.Name })
}

// LookupGroup finds a group by ID, by full path ("acme/prod") or by a bare name that matches one group.
func LookupGroup(c *Catalog, ref string) (string, error) {
	return lookup("group", ref, c.Groups, func(id string) string { return GroupPath(c, id) },
		func(g Group) string { return g.Name })
}

// LookupIdentity finds an identity by ID or by a name that matches one identity.
// Identities have no path; an ambiguous name lists the IDs.
func LookupIdentity(c *Catalog, ref string) (string, error) {
	return lookup("identity", ref, c.Identities, func(id string) string { return id },
		func(i Identity) string { return i.Name })
}

// lookup matches ref against IDs first, then against names and display paths,
// exactly and case-sensitively.
func lookup[T any](kind, ref string, m map[string]T, path func(id string) string, name func(T) string) (string, error) {
	if _, ok := m[ref]; ok {
		return ref, nil
	}
	parts := strings.Split(ref, "/")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	want := strings.Join(parts, pathSep)

	var matches []string
	for _, id := range slices.Sorted(maps.Keys(m)) {
		// The whole ref as a name too: identity names may contain '/' (host and group names cannot).
		if name(m[id]) == strings.TrimSpace(ref) || (len(parts) > 1 && path(id) == want) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%s %q: %w", kind, ref, ErrNotFound)
	case 1:
		return matches[0], nil
	}
	paths := make([]string, len(matches))
	for i, id := range matches {
		paths[i] = path(id)
	}
	slices.Sort(paths)
	return "", &AmbiguousError{Kind: kind, Ref: ref, Candidates: paths}
}

// AmbiguousError is a reference that matches more than one entity. It wraps ErrAmbiguous.
type AmbiguousError struct {
	Kind, Ref  string
	Candidates []string // display paths (IDs for identities), sorted
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%s %q is %v, it matches: %s", e.Kind, e.Ref, ErrAmbiguous, strings.Join(e.Candidates, "; "))
}

func (e *AmbiguousError) Unwrap() error { return ErrAmbiguous }
