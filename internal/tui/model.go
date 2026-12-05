// Package tui is the terminal host browser: the group tree, details, search and
// connect. It only shows the catalog; resolution and paths come from the app API.
package tui

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// Loader reads the catalog and every host's resolution (catalog.get); the TUI
// calls it at start and on reload.
type Loader func() (*pb.GetCatalogResponse, error)

// Connector starts a session to a host. The command it returns runs the
// session and ends with a SessionEnded.
type Connector interface {
	Connect(hostID string) tea.Cmd
}

// SessionEnded is how a session ended: `tazsh connect`'s exit code and its last
// error line ("" when there is none). Code -1: the session could not start.
// Err comes from the child, partly from the server: it is shown without control characters.
type SessionEnded struct {
	HostID string
	Code   int
	Err    string
}

type kind int

const (
	groupRow kind = iota
	hostRow
)

// row is one line of the tree or the search results.
type row struct {
	kind  kind
	id    string
	depth int
}

type resolved struct {
	cfg *pb.EffectiveConfig
	err error
}

// catalog is a catalog.get response indexed by ID.
type catalog struct {
	Hosts      map[string]*pb.Host
	Groups     map[string]*pb.Group
	Identities map[string]*pb.Identity
}

// Model is the bubbletea model of the host browser.
type Model struct {
	load Loader
	conn Connector
	st   styles

	c   *catalog
	res map[string]resolved // host ID -> resolution

	open    map[string]bool // group ID -> expanded; missing = the default (top level open)
	rows    []row           // visible tree
	cursor  int
	selHost string // last host the cursor was on, kept across reloads and search

	searching bool
	query     string
	results   []row
	rcursor   int

	width, height int
	details, help bool
	status        string
	statusErr     bool
}

// New loads the catalog and returns the browser; Enter on a host connects through conn.
func New(load Loader, conn Connector) (Model, error) {
	m := Model{load: load, conn: conn, st: newStyles(true), open: map[string]bool{}}
	if err := m.reload(); err != nil {
		return m, err
	}
	return m, nil
}

// Init asks the terminal for its background, to pick colours that read on it.
func (m Model) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (m *Model) reload() error {
	resp, err := m.load()
	if err != nil {
		return err
	}
	c := &catalog{Hosts: map[string]*pb.Host{}, Groups: map[string]*pb.Group{}, Identities: map[string]*pb.Identity{}}
	for _, h := range resp.GetCatalog().GetHosts() {
		c.Hosts[h.GetId()] = h
	}
	for _, g := range resp.GetCatalog().GetGroups() {
		c.Groups[g.GetId()] = g
	}
	for _, i := range resp.GetCatalog().GetIdentities() {
		c.Identities[i.GetId()] = i
	}
	m.c = c
	m.res = make(map[string]resolved, len(c.Hosts))
	for _, r := range resp.GetResolutions() {
		res := resolved{cfg: r.GetConfig()}
		if r.GetError() != nil {
			res.err = errors.New(r.GetError().GetMessage())
		}
		m.res[r.GetHostId()] = res
	}
	if _, ok := c.Hosts[m.selHost]; !ok {
		m.selHost = ""
	}
	m.reveal(m.selHost)
	if m.searching {
		m.runSearch()
		if i := slices.IndexFunc(m.results, func(r row) bool { return r.id == m.selHost }); i >= 0 {
			m.rcursor = i // a reload keeps the cursor on the host, as in the tree
		}
	}
	return nil
}

func (m *Model) isOpen(g *pb.Group) bool {
	if v, ok := m.open[g.GetId()]; ok {
		return v
	}
	return g.ParentId == nil
}

// rebuild lays out the visible tree: groups first, then hosts, each by name.
// It keeps the cursor on the same row when that row is still there.
func (m *Model) rebuild() {
	var cur row
	if m.cursor < len(m.rows) {
		cur = m.rows[m.cursor]
	}
	groups := map[string][]*pb.Group{}
	for _, g := range m.c.Groups {
		groups[deref(g.ParentId)] = append(groups[deref(g.ParentId)], g)
	}
	hosts := map[string][]*pb.Host{}
	for _, h := range m.c.Hosts {
		hosts[deref(h.GroupId)] = append(hosts[deref(h.GroupId)], h)
	}
	m.rows = m.rows[:0]
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		gs := groups[parent]
		slices.SortFunc(gs, func(a, b *pb.Group) int { return cmp.Compare(a.Name, b.Name) })
		for _, g := range gs {
			m.rows = append(m.rows, row{groupRow, g.Id, depth})
			if m.isOpen(g) {
				walk(g.Id, depth+1) // the store validates the catalog, so groups have no cycles
			}
		}
		hs := hosts[parent]
		slices.SortFunc(hs, func(a, b *pb.Host) int { return cmp.Compare(a.Name, b.Name) })
		for _, h := range hs {
			m.rows = append(m.rows, row{hostRow, h.Id, depth})
		}
	}
	walk("", 0)
	m.cursor = max(0, min(m.cursor, len(m.rows)-1))
	if i := m.find(cur.kind, cur.id); i >= 0 {
		m.cursor = i
	}
}

func (m *Model) find(k kind, id string) int {
	return slices.IndexFunc(m.rows, func(r row) bool { return r.kind == k && r.id == id })
}

// reveal opens the groups above hostID and puts the cursor on it.
func (m *Model) reveal(hostID string) {
	if h, ok := m.c.Hosts[hostID]; ok {
		for id := h.GroupId; id != nil; {
			m.open[*id] = true
			g, ok := m.c.Groups[*id]
			if !ok {
				break
			}
			id = g.ParentId
		}
	}
	m.rebuild()
	if i := m.find(hostRow, hostID); i >= 0 {
		m.cursor = i
	}
}

// selected is the row under the cursor, in the search results while searching.
func (m *Model) selected() (row, bool) {
	if m.searching {
		if m.rcursor < len(m.results) {
			return m.results[m.rcursor], true
		}
		return row{}, false
	}
	if m.cursor < len(m.rows) {
		return m.rows[m.cursor], true
	}
	return row{}, false
}

func (m *Model) runSearch() {
	cands := make([]candidate, 0, len(m.c.Hosts))
	for id, h := range m.c.Hosts {
		cands = append(cands, candidate{id: id, path: h.GetPath(), address: h.GetAddress(),
			tags: h.GetTags(), env: envName(m.res[id].cfg.GetEnv())})
	}
	m.results = m.results[:0]
	for _, id := range search(cands, m.query) {
		m.results = append(m.results, row{hostRow, id, 0})
	}
	m.rcursor = 0
}

func (m *Model) setStatus(msg string, isErr bool) { m.status, m.statusErr = msg, isErr }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case SessionEnded:
		m.endSession(msg)
	case tea.BackgroundColorMsg:
		m.st = newStyles(msg.IsDark())
	case tea.PasteMsg:
		if m.searching { // a paste in the tree is ignored: its letters are not commands
			m.query += msg.Content
			m.runSearch()
			m.selectResult()
		}
	case tea.KeyPressMsg:
		if m.help {
			m.help = false // any key closes help; q and ctrl+c still quit
			if k := msg.String(); k == "q" || k == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}
		if m.searching {
			return m.searchKey(msg)
		}
		if r := []rune(msg.Text); len(r) > 1 { // fast typing can arrive as one key: one key per rune
			var next tea.Model = m
			cmds := make([]tea.Cmd, len(r))
			for i, c := range r {
				next, cmds[i] = next.Update(tea.KeyPressMsg{Text: string(c), Code: c})
			}
			return next, tea.Batch(cmds...)
		}
		return m.treeKey(msg)
	}
	return m, nil
}

func (m Model) treeKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	r, ok := m.selected()
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.cursor = max(0, m.cursor-1)
	case "down", "j":
		m.cursor = max(0, min(len(m.rows)-1, m.cursor+1))
	case "left", "h":
		switch {
		case !ok:
		case r.kind == groupRow && m.isOpen(m.c.Groups[r.id]):
			m.open[r.id] = false
			m.rebuild()
		default:
			m.toParent(r)
		}
	case "right", "l":
		if ok && r.kind == groupRow {
			m.open[r.id] = true
			m.rebuild()
		}
	case "enter":
		if ok && r.kind == groupRow {
			m.open[r.id] = !m.isOpen(m.c.Groups[r.id])
			m.rebuild()
		} else if ok {
			return m, m.connect(r.id)
		}
	case "/":
		m.searching, m.query = true, ""
		m.runSearch()
	case "i":
		m.details = !m.details
	case "?":
		m.help = true
	case "r":
		if err := m.reload(); err != nil {
			m.setStatus("reload: "+err.Error(), true)
		} else {
			m.setStatus("catalog reloaded", false)
		}
	}
	if r, ok := m.selected(); ok && r.kind == hostRow && !m.searching { // opening search keeps the host
		m.selHost = r.id
	}
	return m, nil
}

// toParent moves the cursor to the group that holds r.
func (m *Model) toParent(r row) {
	var parent *string
	if r.kind == hostRow {
		parent = m.c.Hosts[r.id].GroupId
	} else {
		parent = m.c.Groups[r.id].ParentId
	}
	if parent != nil {
		if i := m.find(groupRow, *parent); i >= 0 {
			m.cursor = i
		}
	}
}

func (m Model) searchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		m.searching = false
		m.reveal(m.selHost)
		return m, nil
	case "up":
		m.rcursor = max(0, m.rcursor-1)
	case "down":
		m.rcursor = max(0, min(len(m.results)-1, m.rcursor+1))
	case "enter":
		if r, ok := m.selected(); ok {
			return m, m.connect(r.id)
		}
	case "backspace":
		if q := []rune(m.query); len(q) > 0 {
			m.query = string(q[:len(q)-1])
			m.runSearch()
		}
	default:
		if msg.Text != "" {
			m.query += msg.Text
			m.runSearch()
		}
	}
	m.selectResult()
	return m, nil
}

// selectResult remembers the result under the cursor, for esc and reloads.
func (m *Model) selectResult() {
	if r, ok := m.selected(); ok {
		m.selHost = r.id
	}
}

// connect starts a session, or says why it cannot.
func (m *Model) connect(hostID string) tea.Cmd {
	m.selHost = hostID
	if err := m.res[hostID].err; err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	// ponytail: no confirmation step for PROD hosts; upgrade path is an opt-in confirm_prod setting.
	// ponytail: no "recent hosts" list; upgrade path is a small table in the store (own spec).
	return m.conn.Connect(hostID)
}

// endSession reloads the catalog (it may have changed meanwhile), keeps the
// cursor on the host and shows how the session ended.
func (m *Model) endSession(s SessionEnded) {
	m.selHost = s.HostID
	if err := m.reload(); err != nil {
		m.setStatus("reload: "+err.Error(), true)
		return
	}
	name := s.HostID
	if h, ok := m.c.Hosts[s.HostID]; ok {
		name = h.Name
	}
	text, isErr := sessionText(s)
	m.setStatus(name+": "+printable(text), isErr)
}

func sessionText(s SessionEnded) (string, bool) {
	switch {
	case s.Code == 0:
		return "session ended", false
	case s.Code == 255: // ssh's code for a lost connection
		return "connection lost", true
	case (s.Code == 1 || s.Code < 0) && s.Err != "": // could not connect: auth, host key, network
		return s.Err, true
	case s.Code == 1 || s.Code < 0:
		return "exit " + strconv.Itoa(s.Code), true
	}
	return "exit " + strconv.Itoa(s.Code), false // the remote shell's own status
}

// printable drops control and format characters, so text from the child cannot drive the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
