package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/khanhtd36/lazdo/internal/ado"
)

var (
	styleTitle       = lipgloss.NewStyle().Bold(true)
	styleHeader      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	styleCursor      = lipgloss.NewStyle().Bold(true).Foreground(accent)
	styleDim         = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleGreen       = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	styleYellow      = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	styleRed         = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	styleCyan        = lipgloss.NewStyle().Foreground(lipgloss.Color("14"))
	styleDraft       = lipgloss.NewStyle().Foreground(lipgloss.Color("244")) // grayed: a draft isn't asking for review yet
	styleActive      = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	styleDraftStatus = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)

// cursorRow is the tint behind the row the cursor is on: dark neutral enough
// that status, icon, and draft colors on top of it still read.
var cursorRow = lipgloss.Color("237")

// Fixed widths of the right-hand columns; the title takes what's left.
const (
	colAuthor        = 16
	colAuthorCompact = 4
	colID            = 7
	colRepo          = 28
	colComments      = 6
	colBuild         = 8
	colBuildNarrow   = 2
	colUpdated       = 9
)

// compactWidth is the width below which badges and author names shorten.
// narrowCIWidth is the width below which CI/CD cells shrink.
const (
	compactWidth  = 150
	narrowCIWidth = 110
)

type column int

const (
	columnAuthor column = iota
	columnID
	columnRepo
	columnComments
	columnBuild
	columnUpdated
	columnCount
)

// columnPriority is which columns get room first when the title would
// otherwise get squeezed; one that doesn't fit gives way to smaller ones
// after it. The ID always stays.
var columnPriority = []column{columnID, columnBuild, columnRepo, columnComments, columnAuthor, columnUpdated}

// rowLayout is how dashboard rows fit the current width.
type rowLayout struct {
	compact  bool
	narrowCI bool
	shown    [columnCount]bool
}

func (l rowLayout) width(c column) int {
	switch c {
	case columnAuthor:
		if l.compact {
			return colAuthorCompact
		}
		return colAuthor
	case columnID:
		return colID
	case columnRepo:
		return colRepo
	case columnComments:
		return colComments
	case columnBuild:
		if l.narrowCI {
			return colBuildNarrow
		}
		return colBuild
	case columnUpdated:
		return colUpdated
	case columnCount:
	}
	return 0
}

func (m Model) rowLayout() rowLayout {
	l := rowLayout{compact: m.width < compactWidth, narrowCI: m.width < narrowCIWidth}
	badges := 15 // room for typical badges like "[2 new pushes]"
	if l.compact {
		badges = 5 // "[+8p]"
	}
	// What's left once the title has its third, after frame, cursor, indent, status icon, gaps.
	room := m.width - 8 - badges - max(24, m.width/3)
	for _, c := range columnPriority {
		if need := l.width(c) + 1; need <= room || c == columnID {
			l.shown[c] = true
			room -= need
		}
	}
	return l
}

func (m Model) View() string {
	if m.sel != nil && m.sel.dragged {
		return m.sel.highlight(m.render())
	}
	return m.render()
}

// render draws the screen without the mouse selection over it.
func (m Model) render() string {
	if m.width == 0 {
		return ""
	}
	base := m.baseView()
	if m.modal != nil {
		base = overlayCenter(base, m.modal.view(m.width), m.width, m.height)
	}
	if m.help != nil {
		return overlayCenter(base, m.help.view(), m.width, m.height)
	}
	return base
}

func (m Model) baseView() string {
	if m.detail != nil {
		return m.detail.view()
	}
	if m.dashRun != nil {
		return m.dashRun.view(m.width, m.height, m.helpGroups())
	}
	if m.project != nil {
		return m.project.view()
	}
	var b strings.Builder
	b.WriteString(m.titleLine() + "\n")
	if m.page == pageProjects {
		for _, line := range padLines(m.projects.view(m.width, m.listHeight()), m.listHeight()) {
			b.WriteString(truncate(line, m.width) + "\n")
		}
		b.WriteString(m.statusLine() + "\n")
		b.WriteString(styleDim.Render(truncate(footer(m.helpGroups()), m.width)))
		return b.String()
	}

	rows := m.rows()
	focused := -1 // the Section the cursor is in
	if m.cursor >= 0 && m.cursor < len(rows) {
		focused = rows[m.cursor].section
	}
	lines := dashLines(rows)
	lh := m.prListHeight()
	end := min(len(lines), m.offset+lh)
	for i := m.offset; i < end; i++ {
		l := lines[i]
		b.WriteString(truncate(m.dashboardLine(rows, l, l.row == m.cursor && !l.bottom, l.section == focused), m.width) + "\n")
	}
	for i := end - m.offset; i < lh; i++ {
		b.WriteString("\n")
	}
	if m.height >= 5 {
		b.WriteString(truncate(m.ciSummaryLine(), m.width) + "\n")
	}
	b.WriteString(m.statusLine() + "\n")
	b.WriteString(styleDim.Render(truncate(footer(m.helpGroups()), m.width)))
	return b.String()
}

const titlePrefix = "lazdo  "

// pageLabels are the page switchers after the "lazdo" prefix.
func (m Model) pageLabels() []string {
	labels := make([]string, 0, pageCount)
	for p := range pageCount {
		labels = append(labels, fmt.Sprintf("%d %s", p+1, p.title()))
	}
	return labels
}

func (m Model) pageAt(x int) (page, bool) {
	p, ok := tabAt(m.pageLabels(), x-len(titlePrefix), m.width-len(titlePrefix))
	return page(p), ok
}

func (m Model) titleLine() string {
	s := styleTitle.Render(strings.TrimSpace(titlePrefix)) + "  "
	s += tabBar(m.pageLabels(), int(m.page), m.width-len(titlePrefix)) + styleDim.Render("   "+m.client.Org)
	if who := m.whoAmI(); who != "" {
		s += styleDim.Render(" · " + who)
	}
	if m.page == pageProjects {
		if m.projects.loading {
			s += styleYellow.Render("  refreshing…")
		}
		return truncate(s+m.updateNote(), m.width)
	}
	switch {
	case m.loading:
		s += styleYellow.Render("  refreshing…")
	case !m.fetchedAt.IsZero():
		s += styleDim.Render("  updated " + m.fetchedAt.Format("15:04:05"))
	}
	return truncate(s+m.updateNote(), m.width)
}

func (m Model) statusLine() string {
	if m.page == pageProjects && m.err == nil && m.status == "" {
		if hint, ok := m.projects.list.filterHint(); ok {
			return hint
		}
	}
	switch {
	case m.filterTyping:
		return styleSelected.Render("/"+m.filter+"▏") + styleDim.Render("  enter open · esc clear")
	case m.filter != "":
		return styleDim.Render("/" + m.filter + "  · / edit · esc clear")
	case m.err != nil:
		return styleRed.Render(truncate("error: "+m.err.Error(), m.width))
	case m.status != "":
		return truncate(m.status, m.width)
	}
	return ""
}

// dashLine is a screen line of the Pull requests page: a row, or the
// bottom edge that closes its Section's pane.
type dashLine struct {
	row, section int
	bottom       bool
}

// dashLines lays the rows out as stacked panes, one per Section, all under
// one scroll: each Section's last row is followed by its pane's bottom edge.
func dashLines(rows []row) []dashLine {
	lines := make([]dashLine, 0, len(rows)+8)
	for i, r := range rows {
		lines = append(lines, dashLine{row: i, section: r.section})
		if i+1 == len(rows) || rows[i+1].section != r.section {
			lines = append(lines, dashLine{row: i, section: r.section, bottom: true})
		}
	}
	return lines
}

// dashboardLine draws a line of the Pull requests page. Each Section is a
// framed pane, its header the top edge; the focused Section, the one the
// cursor is in, is framed in the accent color like any focused pane. The
// cursor's line is tinted edge to edge, header or pull request.
func (m Model) dashboardLine(rows []row, l dashLine, cursor, focused bool) string {
	r := rows[l.row]
	edge, title := styleFrame, styleDim
	if focused {
		edge, title = styleAccent, styleCursor
	}
	inner := max(1, m.width-2)
	switch {
	case l.bottom:
		pos := ""
		if focused {
			pos = m.sectionPosition(rows, l.section)
		}
		return bottomEdge(edge, inner, pos)
	case r.pr == nil:
		s := m.sections[r.section]
		arrow := "▾"
		if m.collapsed[s.Kind] {
			arrow = "▸"
		}
		lead := edge.Render("─")
		if cursor {
			lead = styleCursor.Render("▌")
		}
		count := strconv.Itoa(len(s.PRs))
		if m.filter != "" { // how many the filter leaves
			count += " → " + strconv.Itoa(m.sectionRows(rows, r.section))
		}
		name := title.Render(truncate(fmt.Sprintf(" %s %s (%s) ", arrow, s.Kind.Title(), count), max(1, inner-2)))
		fill := max(0, inner-1-ansi.StringWidth(name))
		if cursor {
			// A solid bar, not this pane's dashed top edge.
			return edge.Render("┌") + tint(lead+name+strings.Repeat(" ", fill), cursorRow) + edge.Render("┐")
		}
		return edge.Render("┌") + lead + name + edge.Render(strings.Repeat("─", fill)+"┐")
	}
	mark := " "
	if cursor {
		mark = styleCursor.Render("▌")
	}
	line := padRight(truncate(mark+m.renderPR(r.pr, cursor), inner), inner)
	if cursor {
		line = tint(line, cursorRow)
	}
	return edge.Render("│") + line + edge.Render("│")
}

func (m Model) renderPR(pr *ado.PullRequest, selected bool) string {
	stats, hasStats := m.stats[pr.ID]
	buildRes, hasBuild := m.builds[pr.ID]

	layout := m.rowLayout()

	var badges []string
	if hasStats {
		badges = append(badges, sinceLastVisit(stats, layout.compact)...)
	}
	badgeText := strings.Join(badges, " ")

	author := pr.CreatedBy.DisplayName
	if layout.compact {
		author = nameInitials(author)
	}
	cells := [columnCount]string{
		columnAuthor:   styleDim.Render(fit(author, layout.width(columnAuthor))),
		columnID:       fit(fmt.Sprintf("!%d", pr.ID), colID),
		columnRepo:     styleDim.Render(fit(pr.Repository.Name+" → "+pr.TargetBranch(), colRepo)),
		columnComments: fitStyled(m.comments(stats, hasStats), colComments),
		columnBuild:    fitStyled(ciCell(buildRes, hasBuild, layout.narrowCI), layout.width(columnBuild)),
		columnUpdated:  styleDim.Render(fit(updated(stats, pr), colUpdated)),
	}
	var shown []string
	for c, s := range cells {
		if layout.shown[c] {
			shown = append(shown, s)
		}
	}
	right := strings.Join(shown, " ")

	icon := prStatusIcon(pr.IsDraft)
	iconW := ansi.StringWidth(icon) + 1
	// 2 frame + 1 cursor + 1 indent + status icon + 1 gap before right.
	titleWidth := m.width - 5 - iconW - ansi.StringWidth(right) - ansi.StringWidth(badgeText)
	if badgeText != "" {
		titleWidth--
	}
	// Badges follow the title text, like the web list; the padding goes
	// after them so the right-hand columns still line up.
	title := truncate(pr.Title, max(titleWidth, 10))
	style := lipgloss.NewStyle()
	if pr.IsDraft {
		c := lipgloss.Color("240") // grayer than the dim columns: not up for review yet
		if selected {
			c = lipgloss.Color("250") // but readable on the cursor's tint
		}
		style = style.Foreground(c)
	}
	if hasStats && hasNews(stats, pr.IsDraft) {
		style = style.Bold(true)
	}
	title = style.Render(title)
	cellWidth := max(titleWidth, 10)
	if badgeText != "" {
		title += " " + badgeText
		cellWidth += 1 + ansi.StringWidth(badgeText)
	}
	return " " + icon + " " + padRight(title, cellWidth) + " " + right
}

// hasNews is whether a PR has something to look at: pushes or comments since
// my last visit, or, when it's ready for review, no visit at all yet.
func hasNews(s ado.Stats, draft bool) bool {
	if !s.Visited {
		return !draft
	}
	return s.NewPushes > 0 || s.NewComments > 0
}

func votes(reviewers []ado.Reviewer) string {
	parts := make([]string, 0, len(reviewers))
	for _, r := range reviewers {
		in := initials(r.DisplayName)
		switch {
		case r.Vote >= ado.VoteApproved:
			parts = append(parts, styleGreen.Render(in+"✓"))
		case r.Vote >= ado.VoteApprovedWithSuggests:
			parts = append(parts, styleGreen.Render(in+"~"))
		case r.Vote <= ado.VoteRejected:
			parts = append(parts, styleRed.Render(in+"×"))
		case r.Vote <= ado.VoteWaitingForAuthor:
			parts = append(parts, styleYellow.Render(in+"!"))
		default:
			parts = append(parts, styleDim.Render(in))
		}
	}
	return strings.Join(parts, " ")
}

func pick2(compact bool, short, long string) string {
	if compact {
		return short
	}
	return long
}

// nameInitials turns "Truong Duy Khanh" into "TDK" (at most four letters).
func nameInitials(name string) string {
	var b strings.Builder
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if b.Len() < 4 {
			b.WriteRune(unicode.ToUpper([]rune(w)[0]))
		}
	}
	return b.String()
}

func (m Model) comments(s ado.Stats, ok bool) string {
	switch {
	case m.statsErr != nil:
		return styleRed.Render("err")
	case !ok:
		return styleDim.Render("…")
	case s.Comments == 0:
		return styleDim.Render("0")
	case s.ActiveComments > 0:
		// Like Azure DevOps: unresolved/total while any thread is open.
		return styleYellow.Render(fmt.Sprintf("%d/%d", s.ActiveComments, s.Comments))
	}
	return fmt.Sprint(s.Comments)
}

// prStatusIcon renders the compact PR state marker placed before a PR title:
// ● (blue) for Active and ○ (amber) for Draft, falling back to A / D under --ascii.
func prStatusIcon(draft bool) string {
	if useASCII {
		if draft {
			return styleDraftStatus.Render("D")
		}
		return styleActive.Render("A")
	}
	if draft {
		return styleDraftStatus.Render("○")
	}
	return styleActive.Render("●")
}

func updated(s ado.Stats, pr *ado.PullRequest) string {
	t := pr.CreationDate
	if s.LastUpdated.After(t) {
		t = s.LastUpdated
	}
	return relTime(time.Since(t), t)
}

func relTime(d time.Duration, t time.Time) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Local().Format("Jan 2")
}

// initials turns "Truong Duy Khanh" into "TK"; a single word gives its first
// two letters. Group names like "[Demo]\Reviewers" lose their brackets.
func initials(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	switch len(words) {
	case 0:
		return "?"
	case 1:
		r := []rune(words[0])
		return strings.ToUpper(string(r[:min(2, len(r))]))
	}
	first, last := []rune(words[0]), []rune(words[len(words)-1])
	return strings.ToUpper(string(first[0]) + string(last[0]))
}

// fit truncates or pads plain text to exactly w cells.
func fit(s string, w int) string { return padRight(truncate(s, w), w) }

// fitStyled is fit for strings that already carry ANSI styling.
func fitStyled(s string, w int) string { return padRight(truncate(s, w), w) }

func truncate(s string, w int) string { return ansi.Truncate(screenSafe(s), w, "…") }

// screenSafe keeps text from Azure DevOps, such as a step name or a log
// line, from drawing wider than it is counted: ansi counts a tab and other
// control characters as no width, but a terminal moves on a tab, and a
// row drawn wider wraps and pushes the whole screen down. Tabs become
// spaces, other control characters "?"; escape sequences (styling) and
// newlines stay.
func screenSafe(s string) string {
	if !strings.ContainsFunc(s, isUnsafeControl) {
		return s
	}
	s = strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
	return strings.Map(func(r rune) rune {
		if isUnsafeControl(r) {
			return '?'
		}
		return r
	}, s)
}

func isUnsafeControl(r rune) bool {
	return (r < 0x20 || r == 0x7f) && r != '\n' && r != 0x1b
}

func padRight(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// tint paints bg behind a rendered line, end to end. Each cell's own style
// (or ansi.Truncate's reset) ends with a reset that would clear the background
// after it, so the background is turned back on after every reset or bg-off
// sequence. A terminal without color gets the line back unchanged.
func tint(s string, bg lipgloss.TerminalColor) string {
	// The opening escape is what the style renders just before the text.
	on, _, _ := strings.Cut(lipgloss.NewStyle().Background(bg).Render("x"), "x")
	if on == "" {
		return s
	}
	r := strings.NewReplacer(
		"\x1b[0m", "\x1b[0m"+on,
		"\x1b[m", "\x1b[m"+on,
		"\x1b[49m", "\x1b[49m"+on,
	)
	return on + r.Replace(s) + "\x1b[0m"
}

// sectionRows counts the pull requests a Section shows.
func (m Model) sectionRows(rows []row, section int) int {
	n := 0
	for _, r := range rows {
		if r.section == section && r.pr != nil {
			n++
		}
	}
	return n
}

// sectionPosition is the cursor's place among its Section's pull
// requests, "" on the header.
func (m Model) sectionPosition(rows []row, section int) string {
	at, n := 0, 0
	for i, r := range rows {
		if r.section == section && r.pr != nil {
			n++
			if i == m.cursor {
				at = n
			}
		}
	}
	if at == 0 {
		return ""
	}
	return position(at, n)
}

// whoAmI names the user in the title: by email when there are accounts to
// tell apart, else by name.
func (m Model) whoAmI() string {
	if m.manyAccounts && m.me.UniqueName != "" {
		return m.me.UniqueName
	}
	return m.me.DisplayName
}
