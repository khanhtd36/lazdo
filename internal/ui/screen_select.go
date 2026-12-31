package ui

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Capturing the mouse takes the terminal's own selection away, so any text
// on screen is selected here: dragging highlights it and letting go copies
// it. A click therefore acts when the button comes up, once it is known not
// to be a drag. Lines of a diff, a log or a file are the exception: they
// keep their line selection, which copies the original text.

// pictureCell is a cell of a picture, as text.
var pictureCell = regexp.MustCompile("\U0010EEEE\\p{M}*")

type point struct{ x, y int }

// screenSel is the left button held down over text, or the text it last
// dragged over.
type screenSel struct {
	press    tea.MouseMsg
	from, to point
	held     bool
	dragged  bool
}

// selectionMouse takes the mouse events that select screen text, and says
// whether it took this one. A press and release in place comes out as the
// click it was, in click.
func (m *Model) selectionMouse(msg tea.MouseMsg) (cmd tea.Cmd, click *tea.MouseMsg, taken bool) {
	switch {
	case isClick(msg):
		m.sel = nil
		if m.help == nil && m.dragsLines(msg.X, msg.Y) {
			return nil, nil, false
		}
		at := point{msg.X, msg.Y}
		m.sel = &screenSel{press: msg, from: at, to: at, held: true}
		return nil, nil, true
	case m.sel == nil || !m.sel.held:
		if wheelDelta(msg) != 0 {
			m.sel = nil // the text under the highlight moves
		}
		return nil, nil, false
	case msg.Action == tea.MouseActionMotion:
		s := *m.sel
		s.to = point{msg.X, msg.Y}
		s.dragged = s.dragged || s.to != s.from
		m.sel = &s
		return nil, nil, true
	case msg.Action == tea.MouseActionRelease:
		s := *m.sel
		s.held = false
		if !s.dragged {
			m.sel = nil
			return nil, &s.press, true
		}
		m.sel = &s
		text := s.text(strings.Split(m.render(), "\n"))
		if text == "" {
			return nil, nil, true
		}
		n := utf8.RuneCountInString(text)
		return copyText(text, fmt.Sprintf("copied %d %s", n, plural(n, "character", "characters"))), nil, true
	}
	return nil, nil, false
}

// dragsLines reports whether a drag from here selects whole lines.
func (m Model) dragsLines(x, y int) bool {
	switch {
	case m.modal != nil:
		return false
	case m.detail != nil:
		return m.detail.dragsLines(x, y)
	case m.project != nil:
		return m.project.dragsLines(x, y)
	}
	return false
}

func (d *detailModel) dragsLines(x, y int) bool {
	by := y - d.bodyTop()
	if d.modal != nil || d.data == nil || by < 0 || by >= d.bodyHeight() {
		return false
	}
	if d.run != nil {
		return d.run.dragsLines(x, by, d.width, d.bodyHeight())
	}
	if d.tab != tabFiles || by == 0 {
		return false
	}
	if tw := d.treeWidth(); tw > 0 && x <= tw {
		return false
	}
	ch, fd := d.currentDiff()
	if ch == nil || fd == nil {
		return false
	}
	// Only the line itself: its comments are text to select.
	cache := d.rowCache(ch)
	row := 1
	for i := d.files.top; i < len(d.diffLines()); i++ {
		n := d.lineRowCount(i)
		if by < row+n {
			above := 0
			if i == 0 {
				above = len(d.fileThreadRows(ch))
			}
			return by >= row+above && by < row+above+len(d.lineRows(fd, cache, i))
		}
		row += n
	}
	return false
}

func (m *projectModel) dragsLines(x, y int) bool {
	by := y - m.bodyTop()
	if by < 0 || by >= m.bodyHeight() {
		return false
	}
	switch m.level {
	case levelRun:
		return m.run.dragsLines(x, by, m.width, m.bodyHeight())
	case levelRepo:
		b := m.browser
		bw, tw, _ := b.columns(m.width)
		return x >= bw+tw && by > 0 && b.top+by-1 < len(b.contentRows(b.contentWidth(m.width)))
	case levelTabs, levelRuns:
	}
	return false
}

func (v *runView) dragsLines(x, by, width, height int) bool {
	line := by - 1 // below the pane's top border
	return x >= runTreeWidth(width) && line >= 0 && line < paneInnerHeight(height) && v.logTop+line < len(v.lines)
}

// span is the columns [left, right) a selection keeps to: the inside of the
// pane it starts in, or the whole line outside any frame.
func (s screenSel) span(lines []string) (left, right int) {
	right = 1 << 30
	if s.from.y < 0 || s.from.y >= len(lines) {
		return left, right
	}
	x := 0
	for _, r := range ansi.Strip(lines[s.from.y]) {
		if r == '│' {
			if x < s.from.x {
				left = x + 1
			} else if x > s.from.x {
				return left, x
			}
		}
		x += ansi.StringWidth(string(r))
	}
	return left, right
}

// cells is the columns [a, b) selected on screen row y: from the pressed
// cell to the one under the pointer, both included, running over line ends.
func (s screenSel) cells(y, left, right int) (a, b int) {
	from, to := s.from, s.to
	if to.y < from.y || (to.y == from.y && to.x < from.x) {
		from, to = to, from
	}
	if y < from.y || y > to.y {
		return 0, 0
	}
	a, b = left, right
	if y == from.y {
		a = max(left, from.x)
	}
	if y == to.y {
		b = min(right, to.x+1)
	}
	return a, max(a, b)
}

func (s screenSel) text(lines []string) string {
	left, right := s.span(lines)
	var out []string
	for y, line := range lines {
		a, b := s.cells(y, left, right)
		if a >= b {
			continue
		}
		part := ansi.Strip(ansi.Cut(line, a, min(b, ansi.StringWidth(line))))
		part = strings.TrimRight(pictureCell.ReplaceAllString(part, ""), " ")
		if part != "" && strings.Trim(part, "─╭╮╰╯│ ") == "" {
			continue // a frame's edge
		}
		out = append(out, part)
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

// highlight reverses the selected cells of the screen.
func (s screenSel) highlight(view string) string {
	lines := strings.Split(view, "\n")
	left, right := s.span(lines)
	for y, line := range lines {
		a, b := s.cells(y, left, right)
		w := ansi.StringWidth(line)
		b = min(b, w)
		if a >= b || pictureCell.MatchString(line) {
			continue // a picture's cells are only right in their own colors
		}
		lines[y] = ansi.Cut(line, 0, a) + "\x1b[0m\x1b[7m" + ansi.Strip(ansi.Cut(line, a, b)) + "\x1b[0m" + ansi.Cut(line, b, w)
	}
	return strings.Join(lines, "\n")
}
