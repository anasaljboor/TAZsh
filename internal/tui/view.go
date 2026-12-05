package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

const (
	narrow = 90 // below this many columns the details pane is hidden
	badgeW = len("staging")
)

type styles struct {
	title, cursor, dim, err, prod, staging, dev lipgloss.Style
}

// newStyles picks colours that read on a dark or a light background. Without
// colour (NO_COLOR, or a terminal without it) bubbletea drops the colours and
// the badges stay as text: PROD is still there to see.
func newStyles(dark bool) styles {
	c := lipgloss.LightDark(dark)
	return styles{
		title:   lipgloss.NewStyle().Bold(true),
		cursor:  lipgloss.NewStyle().Reverse(true),
		dim:     lipgloss.NewStyle().Faint(true),
		err:     lipgloss.NewStyle().Foreground(c(lipgloss.Color("#B00000"), lipgloss.Color("#FF5F5F"))),
		prod:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(c(lipgloss.Color("#C00000"), lipgloss.Color("#D70000"))),
		staging: lipgloss.NewStyle().Foreground(c(lipgloss.Color("#8A6D00"), lipgloss.Color("#E5C07B"))),
		dev:     lipgloss.NewStyle().Faint(true),
	}
}

func (s styles) badge(e pb.Env) string {
	env := envName(e)
	switch env {
	case "":
		return ""
	case "prod":
		return s.prod.Render("PROD")
	case "staging":
		return s.staging.Render("staging")
	case "dev":
		return s.dev.Render("dev")
	}
	return env
}

// View implements tea.Model: the browser, full screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	bodyH := max(1, m.height-3) // header, status, key hints
	var body []string
	switch {
	case m.help:
		body = helpLines()
	case len(m.c.Hosts)+len(m.c.Groups) == 0:
		body = []string{"", "  No hosts yet. Start with one of:", "",
			"    tazsh host add NAME --address ADDR", "    tazsh import FILE      (e.g. ~/.ssh/config)"}
	case m.width < narrow && m.details:
		body = m.detailLines(m.width)
	case m.width < narrow:
		body = m.listLines(m.width, bodyH)
	default:
		leftW := m.width * 2 / 5
		rightW := m.width - leftW - 3
		left, right := m.listLines(leftW, bodyH), m.detailLines(rightW)
		body = make([]string, bodyH)
		for i := range body {
			body[i] = fit(at(left, i), leftW) + " │ " + fit(at(right, i), rightW)
		}
	}
	lines := []string{m.header()}
	for i := range bodyH {
		lines = append(lines, fit(at(body, i), m.width))
	}
	status := m.status
	if m.statusErr {
		status = m.st.err.Render(cut(status, m.width))
	}
	lines = append(lines, fit(status, m.width), fit(m.st.dim.Render(cut(m.hints(), m.width)), m.width))
	return strings.Join(lines, "\n")
}

func (m Model) header() string {
	right := strconv.Itoa(len(m.c.Hosts)) + " hosts"
	if len(m.c.Hosts) == 1 {
		right = "1 host"
	}
	gap := max(1, m.width-len("TAZsh")-len(right))
	return m.st.title.Render("TAZsh") + strings.Repeat(" ", gap) + right
}

func (m Model) hints() string {
	switch {
	case m.help:
		return "any key closes help"
	case m.searching:
		return "type to search  ↑↓ move  enter connect  esc back"
	case m.width < narrow:
		return "↑↓ move  ←→ fold  enter connect  / search  i details  ? help  q quit"
	}
	return "↑↓ move  ←→ fold  enter connect  / search  ? help  q quit"
}

func helpLines() []string {
	return []string{
		"", "  Keys", "",
		"    ↑ ↓  k j      move",
		"    ← →  h l      collapse / expand a group (← on a host: go to its group)",
		"    enter         host: connect · group: open or close",
		"    /             search (#tag, env:prod); esc goes back",
		"    i             details on narrow terminals",
		"    r             reload the catalog",
		"    ?             this help",
		"    q  ctrl+c     quit",
	}
}

// listLines is the tree, or the search line and its results, scrolled to keep the cursor in view.
func (m Model) listLines(w, h int) []string {
	rows, cursor := m.rows, m.cursor
	var lines []string
	if m.searching {
		rows, cursor = m.results, m.rcursor
		lines = append(lines, cut("/ "+m.query+"▏", w))
		if len(rows) == 0 {
			lines = append(lines, m.st.dim.Render("  no host matches"))
		}
		h--
	}
	off := max(0, cursor-h+1)
	for i := off; i < len(rows) && i < off+h; i++ {
		lines = append(lines, m.rowLine(rows[i], i == cursor, w))
	}
	return lines
}

// rowLine is "> ▾ group" or ">   host #tags" with the env badge at the right edge.
func (m Model) rowLine(r row, isCursor bool, w int) string {
	text := "  "
	if isCursor {
		text = "> "
	}
	var badge string
	broken := false
	if r.kind == groupRow {
		g := m.c.Groups[r.id]
		marker := "▸ "
		if m.isOpen(g) {
			marker = "▾ "
		}
		text += strings.Repeat("  ", r.depth) + marker + g.Name
		badge = m.st.badge(g.GetSettings().GetEnv())
	} else {
		h := m.c.Hosts[r.id]
		name := h.Name
		if m.searching {
			name = h.GetPath()
		}
		text += strings.Repeat("  ", r.depth) + "  " + name
		if res := m.res[r.id]; res.err != nil {
			broken, badge = true, m.st.err.Render("ERROR")
		} else {
			badge = m.st.badge(res.cfg.GetEnv())
		}
		if len(h.Tags) > 0 {
			if withTags := text + "  #" + strings.Join(h.Tags, " #"); lipgloss.Width(withTags) <= w-badgeW-1 {
				text = withTags
			}
		}
	}
	text = fit(cut(text, w-badgeW-1), w-badgeW-1)
	switch {
	case isCursor:
		text = m.st.cursor.Render(text)
	case broken:
		text = m.st.err.Render(text)
	}
	return text + " " + strings.Repeat(" ", badgeW-lipgloss.Width(badge)) + badge
}

// detailLines describes the selected host (as `tazsh host show` does) or group.
func (m Model) detailLines(w int) []string {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	if r.kind == groupRow {
		return m.groupDetails(r.id, w)
	}
	h := m.c.Hosts[r.id]
	where := "top level"
	if h.GroupId != nil {
		where = m.c.Groups[*h.GroupId].GetPath()
	}
	res := m.res[r.id]
	lines := []string{m.st.title.Render(h.Name) + "  " + m.st.badge(res.cfg.GetEnv()), where, ""}
	if err := res.err; err != nil {
		wrapped := lipgloss.NewStyle().Width(w).Render("error: " + err.Error())
		for _, l := range strings.Split(wrapped, "\n") {
			lines = append(lines, m.st.err.Render(l))
		}
		return lines
	}
	for _, d := range Details(res.cfg, h.GetTags()) {
		lines = append(lines, cut(strings.TrimRight(fmt.Sprintf("%-9s %-16s %s", d.Label, d.Value, d.From), " "), w))
	}
	return lines
}

func (m Model) groupDetails(id string, w int) []string {
	g := m.c.Groups[id]
	lines := []string{m.st.title.Render(g.Name) + "  " + m.st.badge(g.GetSettings().GetEnv()), "group " + g.GetPath(), ""}
	add := func(label, value string) {
		lines = append(lines, cut(fmt.Sprintf("%-9s %s", label, value), w))
	}
	s := g.GetSettings()
	if s.User != nil {
		add("user", s.GetUser())
	}
	if s.Port != nil {
		add("port", strconv.Itoa(int(s.GetPort())))
	}
	if s.IdentityId != nil {
		add("identity", m.c.Identities[s.GetIdentityId()].GetName())
	}
	if s.Env != nil {
		add("env", envName(s.GetEnv()))
	}
	if s.JumpHostId != nil {
		add("via", m.c.Hosts[s.GetJumpHostId()].GetPath())
	}
	hosts := 0
	for _, h := range m.c.Hosts {
		if deref(h.GroupId) == id {
			hosts++
		}
	}
	add("hosts", strconv.Itoa(hosts))
	var children []string
	for _, c := range m.c.Groups {
		if deref(c.ParentId) == id {
			children = append(children, c.Name)
		}
	}
	if len(children) > 0 {
		slices.Sort(children)
		add("groups", strings.Join(children, ", "))
	}
	return lines
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

// fit pads s with spaces to w columns; s may hold styling.
func fit(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

// cut shortens plain text to w columns, ending in "…" when it had to cut.
func cut(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r)) > w-1 {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}
