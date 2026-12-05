package tui

import (
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/exp/teatest"
	"github.com/muesli/termenv"

	"github.com/anasaljboor/tazsh/internal/core"
)

func ptr[T any](v T) *T { return &v }

// fixture: nested groups, top-level hosts, all three envs, tags.
//
//	homelab (dev)
//	  lab
//	    box
//	  ci-runner  #ci
//	acme (prod)
//	  prod
//	    bastion
//	    db-1  #db #eu  via bastion
//	  staging (staging)
//	    web  #eu
//	  gateway  #edge
//	personal-vps
func fixture() *core.Catalog {
	c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	for _, g := range []core.Group{
		{ID: "g_acme", Name: "acme", Settings: core.Settings{Env: ptr(core.Env("prod"))}},
		{ID: "g_prod", Name: "prod", ParentID: ptr("g_acme"), Settings: core.Settings{IdentityID: ptr("i_deploy"), User: ptr("deploy")}},
		{ID: "g_staging", Name: "staging", ParentID: ptr("g_acme"), Settings: core.Settings{Env: ptr(core.Env("staging"))}},
		{ID: "g_homelab", Name: "homelab", Settings: core.Settings{Env: ptr(core.Env("dev"))}},
		{ID: "g_lab", Name: "lab", ParentID: ptr("g_homelab")},
	} {
		c.Groups[g.ID] = g
	}
	for _, h := range []core.Host{
		{ID: "h_bastion", Name: "bastion", Address: "10.0.0.1", GroupID: ptr("g_prod")},
		{ID: "h_db", Name: "db-1", Address: "10.0.0.5", GroupID: ptr("g_prod"), Tags: []string{"db", "eu"},
			Settings: core.Settings{JumpHostID: ptr("h_bastion")}},
		{ID: "h_web", Name: "web", Address: "web.example.test", GroupID: ptr("g_staging"), Tags: []string{"eu"}},
		{ID: "h_box", Name: "box", Address: "192.0.2.7", GroupID: ptr("g_lab")},
		{ID: "h_ci", Name: "ci-runner", Address: "192.0.2.8", GroupID: ptr("g_homelab"), Tags: []string{"ci"}},
		{ID: "h_gw", Name: "gateway", Address: "203.0.113.1", GroupID: ptr("g_acme"), Tags: []string{"edge"}},
		{ID: "h_vps", Name: "personal-vps", Address: "vps.example.test", Settings: core.Settings{Port: ptr(2222)}},
	} {
		c.Hosts[h.ID] = h
	}
	c.Identities["i_deploy"] = core.Identity{ID: "i_deploy", Name: "deploy-key", KeyRef: "/fake/keys/deploy"}
	return c
}

var testDefaults = core.Defaults{User: "me", Port: 22}

// fakeConn records Connect calls; its command reports nothing.
type fakeConn struct{ calls []string }

func (f *fakeConn) Connect(hostID string) tea.Cmd {
	f.calls = append(f.calls, hostID)
	return func() tea.Msg { return nil }
}

func colourRenderer() *lipgloss.Renderer {
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.ANSI256)
	r.SetHasDarkBackground(true)
	return r
}

func newModel(t *testing.T, c *core.Catalog, conn Connector, w, h int) Model {
	t.Helper()
	m, err := New(func() (*core.Catalog, core.Defaults, error) { return c, testDefaults, nil }, conn, colourRenderer())
	if err != nil {
		t.Fatal(err)
	}
	return update(m, tea.WindowSizeMsg{Width: w, Height: h})
}

func update(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model) //nolint:forcetypeassert // Update always returns a Model
}

var namedKeys = map[string]tea.KeyType{
	"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	"enter": tea.KeyEnter, "esc": tea.KeyEsc, "backspace": tea.KeyBackspace, "ctrl+c": tea.KeyCtrlC,
}

// press sends keys: a named key, or text typed one rune at a time.
func press(m Model, keys ...string) Model {
	for _, k := range keys {
		if t, ok := namedKeys[k]; ok {
			m = update(m, tea.KeyMsg{Type: t})
			continue
		}
		for _, r := range k {
			if r == ' ' {
				m = update(m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{r}})
			} else {
				m = update(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			}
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

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

func plain(s string) string { return ansi.ReplaceAllString(s, "") }

// golden renders m through teatest at w×h and compares the final view with testdata/<test>.golden.
// Run `go test ./internal/tui -update` to rewrite the golden files.
func golden(t *testing.T, m Model, w, h int) {
	t.Helper()
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(w, h))
	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	final := tm.FinalModel(t, teatest.WithFinalTimeout(5*time.Second))
	teatest.RequireEqualOutput(t, []byte(final.View()))
}

func TestGolden(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{{"120x30", 120, 30}, {"80x24", 80, 24}} {
		t.Run(size.name, func(t *testing.T) {
			golden(t, newModel(t, fixture(), nil, 0, 0), size.w, size.h)
		})
		t.Run(size.name+"_NO_COLOR", func(t *testing.T) {
			t.Setenv("NO_COLOR", "1")
			m, err := New(func() (*core.Catalog, core.Defaults, error) { return fixture(), testDefaults, nil }, nil, lipgloss.NewRenderer(io.Discard))
			if err != nil {
				t.Fatal(err)
			}
			v := update(m, tea.WindowSizeMsg{Width: size.w, Height: size.h}).View()
			if strings.Contains(v, "\x1b[") || !strings.Contains(v, "PROD") {
				t.Errorf("NO_COLOR view has colour codes or lacks PROD:\n%s", v)
			}
			golden(t, m, size.w, size.h)
		})
	}
}

func TestProdInheritedBadge(t *testing.T) {
	m := newModel(t, fixture(), nil, 120, 30)
	m = moveTo(t, press(moveTo(t, m, "g_prod"), "right"), "h_bastion") // bastion sets no env; acme does
	for _, l := range strings.Split(plain(m.View()), "\n") {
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
	if got := strings.Join(ids(m), " "); got != "g_homelab g_lab h_ci g_acme g_prod g_staging h_gw h_vps" {
		t.Fatalf("initial rows %s", got)
	}
	m = press(moveTo(t, m, "g_prod"), "right")
	if got := strings.Join(ids(m), " "); got != "g_homelab g_lab h_ci g_acme g_prod h_bastion h_db g_staging h_gw h_vps" {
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
	m = press(m, "/", "mark db")
	if len(m.results) == 0 || m.results[0].id != "h_db" || !strings.Contains(plain(m.View()), "> "+"  acme / prod / db-1") {
		t.Fatalf("mark db: %v\n%s", m.results, plain(m.View()))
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
	if _, cmd := moveTo(t, m, "g_acme").Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || len(conn.calls) != 0 {
		t.Errorf("enter on a group connected: %v", conn.calls)
	}
	m = moveTo(t, m, "h_vps")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil || len(conn.calls) != 1 || conn.calls[0] != "h_vps" {
		t.Errorf("enter on a host: calls %v", conn.calls)
	}
	m = press(m, "/", "web")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil || len(conn.calls) != 2 || conn.calls[1] != "h_web" {
		t.Errorf("enter on a search result: calls %v", conn.calls)
	}
}

func TestNoConnectorSaysHowToConnect(t *testing.T) {
	m := press(moveTo(t, newModel(t, fixture(), nil, 120, 30), "h_vps"), "enter")
	if !strings.Contains(m.status, `tazsh connect "personal-vps"`) {
		t.Errorf("status %q", m.status)
	}
}

func TestUnresolvableHost(t *testing.T) {
	c := fixture()
	c.Hosts["h_loop"] = core.Host{ID: "h_loop", Name: "loop", Address: "x", Settings: core.Settings{JumpHostID: ptr("h_loop")}}
	conn := &fakeConn{}
	m := moveTo(t, newModel(t, c, conn, 120, 30), "h_loop")
	view := plain(m.View())
	if !strings.Contains(view, "error:") || !strings.Contains(view, "ERROR") {
		t.Errorf("no error in details or tree:\n%s", view)
	}
	m = press(m, "enter")
	if len(conn.calls) != 0 || !m.statusErr || !strings.Contains(m.status, "loop") {
		t.Errorf("enter: calls %v, status %q", conn.calls, m.status)
	}
}

func TestEmptyCatalog(t *testing.T) {
	c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
	m := newModel(t, c, nil, 80, 24)
	view := m.View()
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
	c.Hosts["h_new"] = core.Host{ID: "h_new", Name: "new", Address: "192.0.2.9"}
	m = press(m, "r")
	if m.find(hostRow, "h_new") < 0 || m.status != "catalog reloaded" {
		t.Errorf("reload: status %q", m.status)
	}
	failing := m
	failing.load = func() (*core.Catalog, core.Defaults, error) { return nil, core.Defaults{}, io.ErrUnexpectedEOF }
	if failing = press(failing, "r"); !failing.statusErr {
		t.Errorf("failed reload: status %q", failing.status)
	}
}

func TestNarrowAndHelp(t *testing.T) {
	m := moveTo(t, newModel(t, fixture(), nil, 80, 24), "h_vps")
	if strings.Contains(m.View(), "vps.example.test") {
		t.Error("details shown on a narrow terminal")
	}
	if m = press(m, "i"); !strings.Contains(m.View(), "vps.example.test") {
		t.Errorf("i did not show details:\n%s", m.View())
	}
	if m = press(m, "?"); !strings.Contains(m.View(), "reload the catalog") {
		t.Error("? did not show help")
	}
	if m = press(m, "x"); m.help {
		t.Error("a key did not close help")
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")}); cmd == nil {
		t.Error("q did not quit")
	}
	if (Model{}).View() != "" {
		t.Error("view before the first size is not empty")
	}
}

func TestGroupDetails(t *testing.T) {
	m := moveTo(t, newModel(t, fixture(), nil, 120, 30), "g_acme")
	view := plain(m.View())
	for _, want := range []string{"group acme", "env       prod", "hosts     1", "groups    prod, staging"} {
		if !strings.Contains(view, want) {
			t.Errorf("group details lack %q:\n%s", want, view)
		}
	}
	m = press(moveTo(t, m, "g_acme"), "right", "down")
	view = plain(m.View())
	for _, want := range []string{"group acme / prod", "user      deploy", "identity  deploy-key", "hosts     2"} {
		if !strings.Contains(view, want) {
			t.Errorf("prod group details lack %q:\n%s", want, view)
		}
	}
}

// Fast typing and pastes arrive as one key with several runes.
func TestMultiRuneKey(t *testing.T) {
	m := update(newModel(t, fixture(), nil, 120, 30), tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/mark db")})
	if !m.searching || m.query != "mark db" || len(m.results) == 0 || m.results[0].id != "h_db" {
		t.Errorf("searching %v, query %q, results %v", m.searching, m.query, m.results)
	}
}
