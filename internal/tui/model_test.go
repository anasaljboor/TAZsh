package tui

import (
	"image/color"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/exp/teatest/v2"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

func ptr[T any](v T) *T { return &v }

// fixture: nested groups, top-level hosts, all three envs, tags.
//
//	acme (prod)
//	  prod
//	    bastion
//	    db-1  #db #eu  via bastion
//	  staging (staging)
//	    web  #eu
//	  gateway  #edge
//	homelab (dev)
//	  lab
//	    box
//	  ci-runner  #ci
//	personal-vps
func fixture() *catalog {
	c := emptyCatalog()
	for _, g := range []*pb.Group{
		{Id: "g_acme", Name: "acme", Settings: &pb.Settings{Env: pb.Env_ENV_PROD.Enum()}},
		{Id: "g_prod", Name: "prod", ParentId: ptr("g_acme"), Settings: &pb.Settings{IdentityId: ptr("i_deploy"), User: ptr("deploy")}},
		{Id: "g_staging", Name: "staging", ParentId: ptr("g_acme"), Settings: &pb.Settings{Env: pb.Env_ENV_STAGING.Enum()}},
		{Id: "g_homelab", Name: "homelab", Settings: &pb.Settings{Env: pb.Env_ENV_DEV.Enum()}},
		{Id: "g_lab", Name: "lab", ParentId: ptr("g_homelab")},
	} {
		c.Groups[g.Id] = g
	}
	for _, h := range []*pb.Host{
		{Id: "h_bastion", Name: "bastion", Address: "10.0.0.1", GroupId: ptr("g_prod")},
		{Id: "h_db", Name: "db-1", Address: "10.0.0.5", GroupId: ptr("g_prod"), Tags: []string{"db", "eu"},
			Settings: &pb.Settings{JumpHostId: ptr("h_bastion")}},
		{Id: "h_web", Name: "web", Address: "web.example.test", GroupId: ptr("g_staging"), Tags: []string{"eu"}},
		{Id: "h_box", Name: "box", Address: "192.0.2.7", GroupId: ptr("g_lab")},
		{Id: "h_ci", Name: "ci-runner", Address: "192.0.2.8", GroupId: ptr("g_homelab"), Tags: []string{"ci"}},
		{Id: "h_gw", Name: "gateway", Address: "203.0.113.1", GroupId: ptr("g_acme"), Tags: []string{"edge"}},
		{Id: "h_vps", Name: "personal-vps", Address: "vps.example.test", Settings: &pb.Settings{Port: ptr(int32(2222))}},
	} {
		c.Hosts[h.Id] = h
	}
	c.Identities["i_deploy"] = &pb.Identity{Id: "i_deploy", Name: "deploy-key", KeyRef: "/fake/keys/deploy"}
	return c
}

func emptyCatalog() *catalog {
	return &catalog{Hosts: map[string]*pb.Host{}, Groups: map[string]*pb.Group{}, Identities: map[string]*pb.Identity{}}
}

// load is what catalog.get would answer for c: the app resolves it.
func (c *catalog) load() (*pb.GetCatalogResponse, error) {
	out := &pb.Catalog{Defaults: &pb.Defaults{User: "me", Port: 22}}
	for _, h := range c.Hosts {
		out.Hosts = append(out.Hosts, h)
	}
	for _, g := range c.Groups {
		out.Groups = append(out.Groups, g)
	}
	for _, i := range c.Identities {
		out.Identities = append(out.Identities, i)
	}
	return app.ResolveCatalog(out), nil
}

func failingLoad() (*pb.GetCatalogResponse, error) { return nil, io.ErrUnexpectedEOF }

// fakeConn records Connect calls. Its command runs during, then ends the session
// with code and errLine, as the real one reports `tazsh connect`.
type fakeConn struct {
	calls   []string
	code    int
	errLine string
	during  func() // runs inside the "session", e.g. to change the catalog
}

func (f *fakeConn) Connect(hostID string) tea.Cmd {
	f.calls = append(f.calls, hostID)
	return func() tea.Msg {
		if f.during != nil {
			f.during()
		}
		return SessionEnded{HostID: hostID, Code: f.code, Err: f.errLine}
	}
}

// newModel builds a sized model; conn nil means a fakeConn nobody looks at.
func newModel(t *testing.T, c *catalog, conn Connector, w, h int) Model {
	t.Helper()
	if conn == nil {
		conn = &fakeConn{}
	}
	m, err := New(c.load, conn)
	if err != nil {
		t.Fatal(err)
	}
	return update(m, tea.WindowSizeMsg{Width: w, Height: h})
}

func update(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model) //nolint:forcetypeassert // Update always returns a Model
}

var namedKeys = map[string]tea.KeyPressMsg{
	"up": {Code: tea.KeyUp}, "down": {Code: tea.KeyDown}, "left": {Code: tea.KeyLeft}, "right": {Code: tea.KeyRight},
	"enter": {Code: tea.KeyEnter}, "esc": {Code: tea.KeyEscape}, "backspace": {Code: tea.KeyBackspace},
	"ctrl+c": {Code: 'c', Mod: tea.ModCtrl},
}

// press sends keys: a named key, or text typed one rune at a time.
func press(m Model, keys ...string) Model {
	for _, k := range keys {
		if msg, ok := namedKeys[k]; ok {
			m = update(m, msg)
			continue
		}
		for _, r := range k {
			m = update(m, tea.KeyPressMsg{Text: string(r), Code: r})
		}
	}
	return m
}

// moveTo puts the cursor on the row with id, failing when it is not visible.
func moveTo(t *testing.T, m Model, id string) Model {
	t.Helper()
	for i, r := range m.rows {
		if r.id == id {
			m.cursor = i
			return m
		}
	}
	t.Fatalf("%s not in the tree", id)
	return m
}

func cursorID(m Model) string {
	r, _ := m.selected()
	return r.id
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;:]*m")

func plain(s string) string { return ansi.ReplaceAllString(s, "") }

// finalView runs m through teatest at w×h, quits, and returns the last screen.
func finalView(t *testing.T, m Model, w, h int) string {
	t.Helper()
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(w, h))
	tm.Send(tea.KeyPressMsg{Text: "q", Code: 'q'})
	return tm.FinalModel(t, teatest.WithFinalTimeout(5*time.Second)).(Model).render() //nolint:forcetypeassert // our model
}

// noColor writes s the way bubbletea does for a terminal with NO_COLOR set.
func noColor(t *testing.T, s string) string {
	t.Helper()
	var b strings.Builder
	w := colorprofile.NewWriter(&b, []string{"TERM=xterm-256color", "NO_COLOR=1"})
	if _, err := w.WriteString(s); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

var sgr = regexp.MustCompile("\x1b\\[([0-9;:]*)m")

// hasColour reports a colour in any SGR sequence of s (30-49, 90-107); bold and reverse are not colours.
func hasColour(s string) bool {
	for _, m := range sgr.FindAllStringSubmatch(s, -1) {
		for _, p := range strings.FieldsFunc(m[1], func(r rune) bool { return r == ';' || r == ':' }) {
			if n, err := strconv.Atoi(p); err == nil && (n >= 30 && n <= 49 || n >= 90 && n <= 107) {
				return true
			}
		}
	}
	return false
}

// Run `go test ./internal/tui -update` to rewrite the golden files in testdata/.
func TestGolden(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{{"120x30", 120, 30}, {"80x24", 80, 24}} {
		view := finalView(t, newModel(t, fixture(), nil, 0, 0), size.w, size.h)
		t.Run(size.name, func(t *testing.T) {
			if !hasColour(view) {
				t.Error("no colour in the coloured view")
			}
			teatest.RequireEqualOutput(t, []byte(view))
		})
		t.Run(size.name+"_NO_COLOR", func(t *testing.T) {
			out := noColor(t, view)
			if hasColour(out) || !strings.Contains(out, "PROD") || !strings.Contains(out, "staging") || !strings.Contains(out, "dev") {
				t.Errorf("NO_COLOR view has colour or lacks a badge:\n%s", out)
			}
			teatest.RequireEqualOutput(t, []byte(out))
		})
	}
}

func TestProdInheritedBadge(t *testing.T) {
	m := newModel(t, fixture(), nil, 120, 30)
	m = moveTo(t, press(moveTo(t, m, "g_prod"), "right"), "h_bastion") // bastion sets no env; acme does
	for _, l := range strings.Split(plain(m.render()), "\n") {
		if strings.Contains(l, "> ") && strings.Contains(l, "bastion") {
			if !strings.Contains(l, "PROD") {
				t.Errorf("bastion line lacks PROD: %q", l)
			}
			return
		}
	}
	t.Error("no cursor line for bastion")
}

func TestFold(t *testing.T) {
	m := newModel(t, fixture(), nil, 120, 30)
	ids := func(m Model) []string {
		var s []string
		for _, r := range m.rows {
			s = append(s, r.id)
		}
		return s
	}
	// Top level open, deeper closed; in each group its groups, then its hosts.
	if got := strings.Join(ids(m), " "); got != "g_acme g_prod g_staging h_gw g_homelab g_lab h_ci h_vps" {
		t.Fatalf("initial rows %s", got)
	}
	m = press(moveTo(t, m, "g_prod"), "right")
	if got := strings.Join(ids(m), " "); got != "g_acme g_prod h_bastion h_db g_staging h_gw g_homelab g_lab h_ci h_vps" {
		t.Fatalf("after → rows %s", got)
	}
	m = press(moveTo(t, m, "h_db"), "left")
	if cursorID(m) != "g_prod" {
		t.Fatalf("← on a host went to %s, want its group", cursorID(m))
	}
	m = press(m, "left")
	if strings.Contains(strings.Join(ids(m), " "), "h_db") || cursorID(m) != "g_prod" {
		t.Fatalf("← on an open group: rows %v, cursor %s", ids(m), cursorID(m))
	}
	m = press(m, "left")
	if cursorID(m) != "g_acme" {
		t.Errorf("← on a closed group went to %s, want its parent", cursorID(m))
	}
	m = press(m, "enter")
	if strings.Contains(strings.Join(ids(m), " "), "g_prod") {
		t.Errorf("enter on an open group did not close it: %v", ids(m))
	}
	m = press(m, "j", "k", "down", "up")
	if cursorID(m) != "g_acme" {
		t.Errorf("j k down up moved to %s", cursorID(m))
	}
}

func TestSearchKeys(t *testing.T) {
	m := newModel(t, fixture(), nil, 120, 30)
	m = moveTo(t, m, "h_vps")
	m = press(m, "/", "acme db")
	if len(m.results) == 0 || m.results[0].id != "h_db" || !strings.Contains(plain(m.render()), "> "+"  acme / prod / db-1") {
		t.Fatalf("acme db: %v\n%s", m.results, plain(m.render()))
	}
	m = press(m, "backspace", "backspace", "backspace", "backspace", "backspace", "backspace", "backspace", "#eu")
	if got := resultIDs(m); got != "h_db h_web" {
		t.Errorf("#eu = %s", got)
	}
	m = press(m, "backspace", "backspace", "backspace", "env:prod")
	if got := resultIDs(m); got != "h_gw h_bastion h_db" { // gateway and bastion inherit prod; path order on a tie
		t.Errorf("env:prod = %s", got)
	}
	m = press(m, "down", "down", "esc")
	if m.searching || cursorID(m) != "h_db" {
		t.Errorf("esc: searching %v, cursor on %s, want the tree on h_db", m.searching, cursorID(m))
	}
	// db-1 was in a closed group: esc opened it to show the cursor.
	if m.find(hostRow, "h_db") < 0 {
		t.Error("db-1 not visible after esc")
	}
	m = press(m, "/", "zzz", "ctrl+c")
	if m.searching || cursorID(m) != "h_db" {
		t.Errorf("ctrl+c did not cancel the search")
	}
}

func resultIDs(m Model) string {
	var s []string
	for _, r := range m.results {
		s = append(s, r.id)
	}
	return strings.Join(s, " ")
}

func TestEnterConnects(t *testing.T) {
	conn := &fakeConn{}
	m := newModel(t, fixture(), conn, 120, 30)
	if _, cmd := moveTo(t, m, "g_acme").Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil || len(conn.calls) != 0 {
		t.Errorf("enter on a group connected: %v", conn.calls)
	}
	m = moveTo(t, m, "h_vps")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd == nil || len(conn.calls) != 1 || conn.calls[0] != "h_vps" {
		t.Errorf("enter on a host: calls %v", conn.calls)
	}
	m = press(m, "/", "web")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd == nil || len(conn.calls) != 2 || conn.calls[1] != "h_web" {
		t.Errorf("enter on a search result: calls %v", conn.calls)
	}
}

// session presses enter on hostID and feeds the session's end back, as bubbletea would.
func session(t *testing.T, m Model, hostID string) Model {
	t.Helper()
	next, cmd := moveTo(t, m, hostID).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("enter on %s started no session", hostID)
	}
	return update(next.(Model), cmd()) //nolint:forcetypeassert // our model
}

func TestSessionResult(t *testing.T) {
	for _, tt := range []struct {
		code    int
		errLine string
		want    string
		isErr   bool
	}{
		{0, "", "personal-vps: session ended", false},
		{3, "", "personal-vps: exit 3", false},
		{255, "connection to personal-vps lost", "personal-vps: connection lost", true},
		{1, "connect personal-vps: target (...): authentication failed for me (tried: ssh-agent)",
			"personal-vps: connect personal-vps: target (...): authentication failed for me (tried: ssh-agent)", true},
		{1, "", "personal-vps: exit 1", true},
		{-1, "start tazsh connect: no such file", "personal-vps: start tazsh connect: no such file", true},
		// The line comes from the child, partly from the server: no control characters reach the screen.
		{1, "disconnect: \x1b]0;pwned\x07evil\u202e", "personal-vps: disconnect: ]0;pwnedevil", true},
	} {
		conn := &fakeConn{code: tt.code, errLine: tt.errLine}
		m := session(t, newModel(t, fixture(), conn, 120, 30), "h_vps")
		if m.status != tt.want || m.statusErr != tt.isErr || cursorID(m) != "h_vps" {
			t.Errorf("code %d: status %q (error %v), cursor %s; want %q (error %v)", tt.code, m.status, m.statusErr, cursorID(m), tt.want, tt.isErr)
		}
	}
}

func TestSessionReloadsCatalog(t *testing.T) {
	c := fixture()
	conn := &fakeConn{code: 3, during: func() {
		c.Hosts["h_new"] = &pb.Host{Id: "h_new", Name: "new", Address: "192.0.2.9"}
	}}
	m := press(moveTo(t, newModel(t, c, conn, 120, 30), "g_prod"), "right") // db-1 sits in a closed group
	m = session(t, m, "h_db")
	if m.find(hostRow, "h_new") < 0 || cursorID(m) != "h_db" || !strings.Contains(m.status, "db-1: exit 3") {
		t.Errorf("after the session: new host visible %v, cursor on %s, status %q", m.find(hostRow, "h_new") >= 0, cursorID(m), m.status)
	}
	// From a search result: back in the results, on the same host.
	m = press(m, "/", "env:prod", "down", "down") // h_gw h_bastion h_db
	if m = update(m, conn.Connect("h_db")()); !m.searching || cursorID(m) != "h_db" {
		t.Errorf("after a session from search: searching %v, cursor on %s", m.searching, cursorID(m))
	}
	// The host was deleted meanwhile: the result still names it.
	delete(c.Hosts, "h_db")
	if m = update(m, conn.Connect("h_db")()); !strings.HasPrefix(m.status, "h_db: exit 3") {
		t.Errorf("deleted host: status %q", m.status)
	}
}

func TestSessionReloadFails(t *testing.T) {
	conn := &fakeConn{}
	m := newModel(t, fixture(), conn, 120, 30)
	m.load = failingLoad
	if m = session(t, m, "h_vps"); !m.statusErr || !strings.Contains(m.status, "reload") {
		t.Errorf("status %q", m.status)
	}
}

func TestUnresolvableHost(t *testing.T) {
	c := fixture()
	c.Hosts["h_loop"] = &pb.Host{Id: "h_loop", Name: "loop", Address: "x", Settings: &pb.Settings{JumpHostId: ptr("h_loop")}}
	conn := &fakeConn{}
	m := moveTo(t, newModel(t, c, conn, 120, 30), "h_loop")
	view := plain(m.render())
	if !strings.Contains(view, "error:") || !strings.Contains(view, "ERROR") {
		t.Errorf("no error in details or tree:\n%s", view)
	}
	m = press(m, "enter")
	if len(conn.calls) != 0 || !m.statusErr || !strings.Contains(m.status, "loop") {
		t.Errorf("enter: calls %v, status %q", conn.calls, m.status)
	}
}

func TestEmptyCatalog(t *testing.T) {
	c := emptyCatalog()
	m := newModel(t, c, nil, 80, 24)
	view := m.render()
	for _, want := range []string{"tazsh host add NAME --address ADDR", "tazsh import FILE", "0 hosts"} {
		if !strings.Contains(view, want) {
			t.Errorf("empty view lacks %q:\n%s", want, view)
		}
	}
	press(m, "down", "left", "right", "enter", "up") // nothing to select: no panic
}

func TestReloadKey(t *testing.T) {
	c := fixture()
	m := newModel(t, c, nil, 120, 30)
	c.Hosts["h_new"] = &pb.Host{Id: "h_new", Name: "new", Address: "192.0.2.9"}
	m = press(m, "r")
	if m.find(hostRow, "h_new") < 0 || m.status != "catalog reloaded" {
		t.Errorf("reload: status %q", m.status)
	}
	failing := m
	failing.load = failingLoad
	if failing = press(failing, "r"); !failing.statusErr {
		t.Errorf("failed reload: status %q", failing.status)
	}
}

func TestNarrowAndHelp(t *testing.T) {
	m := moveTo(t, newModel(t, fixture(), nil, 80, 24), "h_vps")
	if strings.Contains(m.render(), "vps.example.test") {
		t.Error("details shown on a narrow terminal")
	}
	if m = press(m, "i"); !strings.Contains(m.render(), "vps.example.test") {
		t.Errorf("i did not show details:\n%s", m.render())
	}
	if m = press(m, "?"); !strings.Contains(m.render(), "reload the catalog") {
		t.Error("? did not show help")
	}
	if m = press(m, "x"); m.help {
		t.Error("a key did not close help")
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Text: "q", Code: 'q'}); cmd == nil {
		t.Error("q did not quit")
	}
	if (Model{}).render() != "" {
		t.Error("view before the first size is not empty")
	}
}

func TestGroupDetails(t *testing.T) {
	m := moveTo(t, newModel(t, fixture(), nil, 120, 30), "g_acme")
	view := plain(m.render())
	for _, want := range []string{"group acme", "env       prod", "hosts     1", "groups    prod, staging"} {
		if !strings.Contains(view, want) {
			t.Errorf("group details lack %q:\n%s", want, view)
		}
	}
	m = press(moveTo(t, m, "g_acme"), "right", "down")
	view = plain(m.render())
	for _, want := range []string{"group acme / prod", "user      deploy", "identity  deploy-key", "hosts     2"} {
		if !strings.Contains(view, want) {
			t.Errorf("prod group details lack %q:\n%s", want, view)
		}
	}
}

// Fast typing and pastes arrive as one key with several runes.
func TestMultiRuneKey(t *testing.T) {
	m := update(newModel(t, fixture(), nil, 120, 30), tea.KeyPressMsg{Text: "/acme db"})
	if !m.searching || m.query != "acme db" || len(m.results) == 0 || m.results[0].id != "h_db" {
		t.Errorf("searching %v, query %q, results %v", m.searching, m.query, m.results)
	}
}

func TestHelpStillQuits(t *testing.T) {
	for _, k := range []tea.KeyPressMsg{{Text: "q", Code: 'q'}, {Code: 'c', Mod: tea.ModCtrl}} {
		m := press(newModel(t, fixture(), nil, 120, 30), "?")
		if _, cmd := m.Update(k); cmd == nil {
			t.Errorf("%s with help open did not quit", k)
		}
	}
}

func TestPaste(t *testing.T) {
	m := newModel(t, fixture(), nil, 120, 30)
	before := cursorID(m)
	if m = update(m, tea.PasteMsg{Content: "jjq"}); m.searching || cursorID(m) != before {
		t.Errorf("a paste in the tree acted as keys: cursor on %s", cursorID(m))
	}
	m = update(press(m, "/"), tea.PasteMsg{Content: "acme db"})
	if m.query != "acme db" || len(m.results) == 0 || m.results[0].id != "h_db" {
		t.Errorf("paste in search: query %q, results %v", m.query, m.results)
	}
}

func TestReloadInSearchKeepsCursor(t *testing.T) {
	c := fixture()
	m := press(newModel(t, c, nil, 120, 30), "/", "env:prod", "down", "down") // h_gw h_bastion h_db
	if cursorID(m) != "h_db" {
		t.Fatalf("cursor on %s", cursorID(m))
	}
	c.Hosts["h_new"] = &pb.Host{Id: "h_new", Name: "aaa", Address: "192.0.2.9", GroupId: ptr("g_acme")}
	if err := m.reload(); err != nil {
		t.Fatal(err)
	}
	if cursorID(m) != "h_db" || resultIDs(m) != "h_new h_gw h_bastion h_db" { // aaa sorts first and moved the index
		t.Errorf("after reload: cursor on %s, results %s", cursorID(m), resultIDs(m))
	}
}

func TestBackgroundColour(t *testing.T) {
	m := newModel(t, fixture(), nil, 120, 30)
	if m.Init() == nil {
		t.Error("Init does not ask for the background colour")
	}
	light := update(m, tea.BackgroundColorMsg{Color: color.White})
	if light.st.err.GetForeground() == m.st.err.GetForeground() {
		t.Error("a light background kept the dark colours")
	}
}
