// Package importer turns an OpenSSH client config into TAZsh hosts, groups and identities.
//
// It parses the text it is given and nothing else: it never follows Include,
// never expands paths and never opens key files.
package importer

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anasaljboor/tazsh/internal/core"
)

// Warning is a part of the config that was not imported.
type Warning struct {
	Line int
	Msg  string
}

// ImportResult is what one config file imports to. It is not merged into any catalog.
type ImportResult struct {
	Groups     []core.Group
	Hosts      []core.Host
	Identities []core.Identity
	Warnings   []Warning // sorted by line
}

type pendingJump struct {
	host  int // index in Hosts
	alias string
	line  int
}

// ImportSSHConfig reads an ssh config and puts every literal Host block into
// one new group named groupName. Anything it cannot map is skipped with a warning;
// a malformed line is an error.
func ImportSSHConfig(r io.Reader, groupName string) (*ImportResult, error) {
	if groupName == "" {
		return nil, errors.New("import ssh config: empty group name")
	}
	// IDs here (group:, host:, identity:) are temporary by design: core.MergeImport
	// replaces every one with a core.NewID before anything is stored.
	group := core.Group{ID: "group:" + groupName, Name: groupName}
	res := &ImportResult{Groups: []core.Group{group}}
	warn := func(line int, format string, a ...any) {
		res.Warnings = append(res.Warnings, Warning{line, fmt.Sprintf(format, a...)})
	}

	var (
		cur      = -1                  // index of the host being read, -1 outside a literal Host block
		skipping bool                  // inside a block that is not imported
		seenKW   = map[string]bool{}   // keywords already handled in this block: first wins, as in OpenSSH
		aliases  = map[string]int{}    // alias -> line of its Host block
		idents   = map[string]string{} // IdentityFile path -> Identity ID
		jumps    []pendingJump
	)

	sc := bufio.NewScanner(r)
	n := 1
	for ; sc.Scan(); n++ {
		kw, args, err := split(sc.Text()) // its errors never quote the line
		if err != nil {
			return nil, fmt.Errorf("import ssh config: line %d: %w", n, err)
		}
		if kw == "" {
			continue
		}
		// A key file passed by mistake is refused before any of it can reach a message.
		// split dropped comments, so a comment that mentions -----BEGIN is fine.
		if strings.Contains(kw+" "+strings.Join(args, " "), "-----BEGIN") {
			return nil, fmt.Errorf("import ssh config: line %d: looks like a private key, not an ssh config", n)
		}
		key := strings.ToLower(kw)
		if len(args) == 0 && key != "tag" { // an empty Tag is only a warning (spec 003)
			// The keyword is not echoed: on a key file passed by mistake it is a line of the key.
			return nil, fmt.Errorf("import ssh config: line %d: keyword without a value", n)
		}

		switch key {
		case "include":
			// ponytail: Include is never followed (it would read other files); upgrade by letting the user pick the included files to import.
			warn(n, "Include %s: not followed, import those files separately", strings.Join(args, " "))
			continue
		case "match":
			// ponytail: Match blocks are skipped; upgrade when conditional settings exist in the model.
			cur, skipping, seenKW = -1, true, map[string]bool{}
			warn(n, "Match %s: block skipped", strings.Join(args, " "))
			continue
		case "host":
			cur, skipping, seenKW = -1, true, map[string]bool{}
			alias := args[0]
			if alias == "" {
				return nil, fmt.Errorf("import ssh config: line %d: empty Host alias", n)
			}
			nameErr := core.CheckName(alias) // a name the catalog cannot hold is skipped, not fatal
			switch {
			case len(args) > 1 || strings.ContainsAny(alias, "*?!"):
				// ponytail: pattern blocks are skipped; upgrade with the "Host * defaults" spec.
				warn(n, "Host %s: patterns are not imported", strings.Join(args, " "))
			case nameErr != nil:
				warn(n, "Host %s: %v; block skipped", alias, nameErr)
			case aliases[alias] > 0:
				warn(n, "Host %s: already defined on line %d, block skipped", alias, aliases[alias])
			default:
				aliases[alias], skipping = n, false
				gid := group.ID
				res.Hosts = append(res.Hosts, core.Host{ID: hostID(alias), Name: alias, Address: alias, GroupID: &gid})
				cur = len(res.Hosts) - 1
			}
			continue
		}

		if skipping {
			continue
		}
		if key == "tag" && cur >= 0 { // several Tag lines are all kept, so not first-wins
			addTag(&res.Hosts[cur], args, n, warn)
			continue
		}
		if seenKW[key] {
			if key == "identityfile" && cur >= 0 {
				// ponytail: one identity per host; upgrade when hosts can try several identities.
				warn(n, "Host %s: only the first IdentityFile is imported", res.Hosts[cur].Name)
			}
			continue
		}
		seenKW[key] = true
		if cur < 0 {
			warn(n, "%s: settings outside a Host block are not imported", kw)
			continue
		}

		h, v := &res.Hosts[cur], args[0]
		if v == "" {
			return nil, fmt.Errorf("import ssh config: line %d: empty %s", n, kw)
		}
		switch key {
		case "hostname":
			if strings.Contains(v, "%") {
				// ponytail: %-tokens are not expanded; upgrade if users import configs that rely on them.
				warn(n, "Host %s: HostName %s: %%-tokens are not expanded", h.Name, v)
			}
			h.Address = v
		case "port":
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 {
				return nil, fmt.Errorf("import ssh config: line %d: invalid port %q", n, v)
			}
			h.Settings.Port = &p
		case "user":
			h.Settings.User = &v
		case "identityfile":
			id, ok := idents[v]
			if !ok {
				id = "identity:" + v
				idents[v] = id
				res.Identities = append(res.Identities, core.Identity{ID: id, Name: v, KeyRef: v})
			}
			h.Settings.IdentityID = &id
		case "proxyjump":
			switch {
			case strings.EqualFold(v, "none"):
			case strings.Contains(v, ","):
				// ponytail: multi-hop ProxyJump is skipped; upgrade by importing each hop as a jump host.
				warn(n, "Host %s: ProxyJump %s: several hops are not imported", h.Name, v)
			case strings.ContainsAny(v, "@:"):
				// ponytail: user@host:port jumps are skipped; upgrade by creating a host for the jump target.
				warn(n, "Host %s: ProxyJump %s: only an alias from this file is imported", h.Name, v)
			default:
				jumps = append(jumps, pendingJump{cur, v, n})
			}
		case "proxycommand":
			// ponytail: ProxyCommand is skipped (it runs a command); upgrade only with an explicit spec.
			warn(n, "Host %s: ProxyCommand is not imported", h.Name)
		default:
			// ponytail: only HostName, Port, User, IdentityFile, ProxyJump and Tag map to the model; add keywords as the model grows.
			warn(n, "Host %s: %s is not imported", h.Name, kw)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("import ssh config: line %d: %w", n, err)
	}

	// A host whose address known_hosts would read as a pattern is dropped, after the
	// scan so pending jumps still index res.Hosts; jumps through it are not linked.
	// ponytail: an identity only such a host used stays in the import; upgrade if that confuses users.
	bad := map[int]bool{}
	for i, h := range res.Hosts {
		if err := core.CheckAddress(h.Address); err != nil {
			warn(aliases[h.Name], "Host %s: %v; block skipped", h.Name, err)
			delete(aliases, h.Name)
			bad[i] = true
		}
	}
	jumps = slices.DeleteFunc(jumps, func(j pendingJump) bool { return bad[j.host] })

	// Jumps are linked last, so a host may jump through one defined further down.
	for _, j := range jumps {
		h := &res.Hosts[j.host]
		if aliases[j.alias] == 0 {
			warn(j.line, "Host %s: ProxyJump %s: no such host in this file", h.Name, j.alias)
			continue
		}
		id := hostID(j.alias)
		h.Settings.JumpHostID = &id
	}
	dropJumpLoops(res, jumps, warn)
	for i := len(res.Hosts) - 1; i >= 0; i-- {
		if bad[i] {
			res.Hosts = slices.Delete(res.Hosts, i, i+1)
		}
	}
	sort.SliceStable(res.Warnings, func(i, k int) bool { return res.Warnings[i].Line < res.Warnings[k].Line })
	return res, nil
}

// dropJumpLoops removes linked jumps that could never resolve, each with a warning:
// first every jump on a loop (a -> b -> a), then jumps whose chain core.Resolve rejects
// as too deep. Hosts that merely jump through a loop keep their jump once the loop is cut.
func dropJumpLoops(res *ImportResult, jumps []pendingJump, warn func(int, string, ...any)) {
	next := map[string]string{} // host ID -> jump host ID
	for _, h := range res.Hosts {
		if h.Settings.JumpHostID != nil {
			next[h.ID] = *h.Settings.JumpHostID
		}
	}
	onLoop := func(id string) bool {
		for cur, i := next[id], 0; cur != "" && i < len(next); cur, i = next[cur], i+1 {
			if cur == id {
				return true
			}
		}
		return false
	}
	var loops []pendingJump
	for _, j := range jumps {
		if h := res.Hosts[j.host]; h.Settings.JumpHostID != nil && onLoop(h.ID) {
			warn(j.line, "Host %s: ProxyJump %s: jump loop, not imported", h.Name, j.alias)
			loops = append(loops, j)
		}
	}
	for _, j := range loops { // cut after the scan, so every host on a loop is reported
		res.Hosts[j.host].Settings.JumpHostID = nil
	}

	c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	for _, h := range res.Hosts {
		c.Hosts[h.ID] = h
	}
	for _, g := range res.Groups {
		c.Groups[g.ID] = g
	}
	for _, id := range res.Identities {
		c.Identities[id.ID] = id
	}
	for _, j := range jumps {
		h := &res.Hosts[j.host]
		if h.Settings.JumpHostID == nil {
			continue
		}
		// Only depth can fail here: loops are gone, and every ID came from this import.
		if _, err := core.Resolve(c, h.ID, core.Defaults{}); err != nil {
			warn(j.line, "Host %s: ProxyJump %s: not imported: %v", h.Name, j.alias, err)
			h.Settings.JumpHostID = nil
		}
	}
}

// addTag appends the value of a Tag line to h.Tags, once. An invalid value is
// warned about and dropped; the host is still imported.
func addTag(h *core.Host, args []string, line int, warn func(int, string, ...any)) {
	if len(args) > 1 {
		// ponytail: lists are not parsed (OpenSSH's Tag takes one value); upgrade if real configs need it.
		warn(line, "Host %s: Tag takes one value, got %d; not imported", h.Name, len(args))
		return
	}
	var tag string
	if len(args) == 1 {
		tag = strings.TrimSpace(args[0])
	}
	if err := core.CheckTag(tag); err != nil {
		warn(line, "Host %s: %v; not imported", h.Name, err)
		return
	}
	if !slices.Contains(h.Tags, tag) {
		h.Tags = append(h.Tags, tag)
	}
}

func hostID(alias string) string { return "host:" + alias }

// split parses one config line the way OpenSSH does: a keyword, optional
// whitespace or '=', then arguments separated by whitespace. Double quotes
// group an argument and an unquoted '#' starts a comment.
// It returns an empty keyword for blank and comment lines, and no args for a bare keyword.
func split(line string) (kw string, args []string, err error) {
	s := strings.TrimSpace(line)
	if s == "" || s[0] == '#' {
		return "", nil, nil
	}
	end := strings.IndexAny(s, " \t=")
	if end < 0 {
		end = len(s)
	}
	kw, s = s[:end], strings.TrimLeft(s[end:], " \t")
	if kw == "" {
		return "", nil, errors.New("missing keyword")
	}
	s = strings.TrimLeft(strings.TrimPrefix(s, "="), " \t")

	// ponytail: a quote inside a word (a"b c") is taken literally; upgrade if real configs need it.
	for i := 0; i < len(s); {
		switch s[i] {
		case ' ', '\t':
			i++
		case '#':
			i = len(s)
		case '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				return "", nil, errors.New("unterminated quote")
			}
			args = append(args, s[i+1:i+1+j])
			i += j + 2
		default:
			j := strings.IndexAny(s[i:], " \t")
			if j < 0 {
				j = len(s) - i
			}
			args = append(args, s[i:i+j])
			i += j
		}
	}
	// Values end up in the database and on the terminal (ls, warnings); a control
	// character there could clear the screen or worse. Comments are never printed.
	// The error does not quote the value: binary input may be key material.
	for _, v := range append([]string{kw}, args...) {
		// Invalid UTF-8 decodes to U+FFFD, which IsPrint accepts; raw 8-bit control bytes (0x9B CSI) hide there.
		if !utf8.ValidString(v) || strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return "", nil, errors.New("control or other non-printable character")
		}
	}
	return kw, args, nil
}
