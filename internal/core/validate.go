package core

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxKeyRefLen = 4096
	maxNameLen   = 128
)

// NewID returns a new opaque ID: kind ("h", "g" or "i"), "_", then 26 random
// lowercase base32 characters (128 bits from crypto/rand).
func NewID(kind string) string {
	return kind + "_" + strings.ToLower(rand.Text())
}

// Validate checks the whole catalog, so nothing is stored that Resolve would
// reject. It returns every problem at once, each naming the IDs involved.
func Validate(c *Catalog) error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	name := func(kind, id, n string) {
		if err := CheckName(n); err != nil {
			add("%s %q: %w", kind, id, err)
		}
	}
	// Names are unique per parent (top level counts as one parent); first ID seen per parent+name.
	type slot struct{ parent, name string }
	unique := func(kind, id string, parent *string, n string, seen map[slot]string) {
		k := slot{name: n}
		if parent != nil {
			k.parent = *parent
		}
		if other, ok := seen[k]; ok {
			add("%s %q: name %q already used by %s %q in the same group", kind, id, n, kind, other)
			return
		}
		seen[k] = id
	}
	groupNames, hostNames := map[slot]string{}, map[slot]string{}

	text := func(kind, id, field, v string) {
		if err := CheckText(v); err != nil {
			add("%s %q: %s %w", kind, id, field, err)
		}
	}
	refs := func(kind, id string, s Settings) {
		if s.User != nil {
			text(kind, id, "user", *s.User)
		}
		if s.Env != nil && !slices.Contains([]Env{"", "dev", "staging", "prod"}, *s.Env) {
			add("%s %q: unknown env %q", kind, id, *s.Env)
		}
		if s.IdentityID != nil {
			if _, ok := c.Identities[*s.IdentityID]; !ok {
				add("%s %q: unknown identity %q", kind, id, *s.IdentityID)
			}
		}
		if s.JumpHostID != nil {
			if _, ok := c.Hosts[*s.JumpHostID]; !ok {
				add("%s %q: unknown jump host %q", kind, id, *s.JumpHostID)
			}
		}
	}

	for _, id := range slices.Sorted(maps.Keys(c.Identities)) {
		ident := c.Identities[id]
		if ident.ID != id {
			add("identity %q: stored under key %q", ident.ID, id)
		}
		if ident.Name == "" {
			add("identity %q: empty name", id)
		}
		text("identity", id, "name", ident.Name)
		if ident.Username != nil {
			text("identity", id, "user", *ident.Username)
		}
		if err := CheckKeyRef(ident.KeyRef); err != nil {
			add("identity %q: %w", id, err)
		} else {
			text("identity", id, "key", ident.KeyRef)
		}
	}

	for _, id := range slices.Sorted(maps.Keys(c.Groups)) {
		g := c.Groups[id]
		if g.ID != id {
			add("group %q: stored under key %q", g.ID, id)
		}
		name("group", id, g.Name)
		unique("group", id, g.ParentID, g.Name, groupNames)
		if g.ParentID != nil {
			if _, ok := c.Groups[*g.ParentID]; !ok {
				add("group %q: unknown parent group %q", id, *g.ParentID)
			} else if _, err := chain(c, Host{GroupID: &id}); err != nil {
				// Walked from every group, not only from hosts, so cycles in empty groups are found too.
				add("group %q: %w", id, err)
			}
		}
		refs("group", id, g.Settings)
	}

	for _, id := range slices.Sorted(maps.Keys(c.Hosts)) {
		h := c.Hosts[id]
		if h.ID != id {
			add("host %q: stored under key %q", h.ID, id)
		}
		name("host", id, h.Name)
		unique("host", id, h.GroupID, h.Name, hostNames)
		if err := CheckAddress(h.Address); err != nil {
			add("host %q: %w", id, err)
		}
		for _, tag := range h.Tags {
			if err := CheckTag(tag); err != nil {
				add("host %q: %w", id, err)
			}
		}
		if h.GroupID != nil {
			if _, ok := c.Groups[*h.GroupID]; !ok {
				add("host %q: unknown group %q", id, *h.GroupID)
			}
		}
		refs("host", id, h.Settings)
	}

	// Resolve finds what the checks above cannot (jump cycles and depth); run it
	// only on a structurally sound catalog so each problem is reported once.
	if len(errs) == 0 {
		for _, id := range slices.Sorted(maps.Keys(c.Hosts)) {
			if _, err := Resolve(c, id, Defaults{}); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// isBidi reports whether r is a bidi control: it reorders the text after it, so a name
// could display as another (e.g. in a prompt or error). Other format characters, such as
// the zero-width joiner in emoji, are allowed.
func isBidi(r rune) bool {
	return r == '\u061c' || r == '\u200e' || r == '\u200f' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
}

// CheckName reports whether n can name a host or group: 1-128 characters, not
// blank, no '/' (the path separator), no control characters and no bidi controls.
func CheckName(n string) error {
	switch {
	case strings.TrimSpace(n) == "":
		return errors.New("empty name")
	case utf8.RuneCountInString(n) > maxNameLen:
		return fmt.Errorf("name longer than %d characters", maxNameLen)
	case strings.Contains(n, "/"):
		return fmt.Errorf("name %q contains '/'", n)
	case !utf8.ValidString(n): // invalid bytes decode to U+FFFD and would pass the control check
		return fmt.Errorf("name %q is not valid UTF-8", n)
	case strings.ContainsFunc(n, unicode.IsControl):
		return fmt.Errorf("name %q contains a control character", n)
	case strings.ContainsFunc(n, isBidi):
		return fmt.Errorf("name %q contains a bidi control character", n)
	}
	return nil
}

// CheckText reports whether s can be stored and printed: valid UTF-8, no control
// characters (a terminal could act on them) and no bidi controls. Its error never contains s.
func CheckText(s string) error {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return errors.New("contains invalid UTF-8 or a control character")
	}
	if strings.ContainsFunc(s, isBidi) {
		return errors.New("contains a bidi control character")
	}
	return nil
}

// CheckAddress reports whether a is a hostname or IP address: ASCII letters, digits and
// - . _ : % only, so a look-alike Unicode name cannot appear in a trust prompt
// (internationalised names are entered in punycode, xn--...). TAZsh records the address in known_hosts, where ',' '*' '?' '!'
// '@' '[' and spaces are patterns and markers: "db,*" would trust db's key for every host.
// A ':' is allowed only in an IPv6 address: known_hosts reads "10.0.0.9:2222" as host:port.
func CheckAddress(a string) error {
	if a == "" {
		return errors.New("empty address")
	}
	if strings.ContainsFunc(a, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("-._:%", r)
	}) {
		return fmt.Errorf("address %q: only ASCII letters, digits and - . _ : %% are allowed; "+
			"enter an internationalised name in punycode (xn--...)", a)
	}
	if ip, err := netip.ParseAddr(a); strings.Contains(a, ":") && (err != nil || !ip.Is6()) {
		return fmt.Errorf("address %q: ':' is only allowed in an IPv6 address; put the port in the port field", a)
	}
	return nil
}

const maxTagLen = 64

// CheckTag reports whether tag is a valid host tag: 1-64 characters, valid UTF-8,
// no whitespace, no comma, no control or bidi control characters.
// The importer and the CLI share these rules.
func CheckTag(tag string) error {
	switch {
	case tag == "":
		return errors.New("empty tag")
	case utf8.RuneCountInString(tag) > maxTagLen:
		return fmt.Errorf("tag longer than %d characters", maxTagLen)
	case strings.Contains(tag, ","):
		return fmt.Errorf("tag %q contains a comma", tag)
	case strings.ContainsFunc(tag, unicode.IsSpace):
		return fmt.Errorf("tag %q contains whitespace", tag)
	case !utf8.ValidString(tag):
		return fmt.Errorf("tag %q is not valid UTF-8", tag)
	case strings.ContainsFunc(tag, unicode.IsControl):
		return fmt.Errorf("tag %q contains a control character", tag)
	case strings.ContainsFunc(tag, isBidi):
		return fmt.Errorf("tag %q contains a bidi control character", tag)
	}
	return nil
}

// CheckKeyRef rejects a KeyRef that holds key material instead of a path or
// reference. Its errors never contain the value: it may be a private key.
func CheckKeyRef(ref string) error {
	switch {
	case strings.Contains(ref, "-----BEGIN"):
		return errors.New("KeyRef holds key material, only a path or reference is allowed")
	case len(ref) > maxKeyRefLen:
		return fmt.Errorf("KeyRef longer than %d bytes", maxKeyRefLen)
	case strings.ContainsFunc(ref, isBidi): // shown in passphrase prompts
		return errors.New("KeyRef contains a bidi control character")
	}
	return nil
}

// HomeRelative reports whether a KeyRef starts in the user's home ("~", "~/", and "~\" on Windows),
// and the rest of the path after it. The home itself is looked up where the key is used.
func HomeRelative(ref string) (rest string, ok bool) {
	if ref == "~" {
		return "", true
	}
	if rest, ok := strings.CutPrefix(ref, "~/"); ok {
		return rest, true
	}
	if filepath.Separator == '\\' {
		return strings.CutPrefix(ref, `~\`)
	}
	return "", false
}
