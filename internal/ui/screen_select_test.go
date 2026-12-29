package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/khanhtd36/lazdo/internal/ado"
)

func motion(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft}
}

func TestDragSelectsScreenTextInsteadOfClicking(t *testing.T) {
	m := New(ado.NewClient("org"), 0)
	m.width, m.height, m.loading = 120, 20, false
	pr := ado.PullRequest{ID: 42, Title: "fix: drag me", Reviewers: []ado.Reviewer{{Identity: ado.Identity{ID: "me"}}}}
	m.me = ado.Identity{ID: "me"}
	m.sections = ado.Classify("me", []ado.PullRequest{pr}, nil)

	x, y := findRow(t, m.View(), "fix: drag me")
	m.cursor = y - 1 // selected: a click would open it
	plain := m.View()
	next, _ := m.Update(click(x, y))
	next, _ = next.(Model).Update(motion(x+11, y))
	m = next.(Model)
	if m.View() == plain || ansi.Strip(m.View()) != ansi.Strip(plain) {
		t.Fatal("dragging should highlight and leave the text as it is")
	}
	next, cmd := m.Update(mouseUp(x+11, y))
	m = next.(Model)
	if m.detail != nil || cmd == nil {
		t.Fatalf("a drag should copy, not open: detail=%v cmd=%v", m.detail != nil, cmd != nil)
	}
	if got := m.sel.text(strings.Split(m.render(), "\n")); got != "fix: drag me" {
		t.Fatalf("selected %q", got)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if next.(Model).sel != nil {
		t.Fatal("a key should clear the selection")
	}
}

func TestScreenSelectionKeepsToItsPane(t *testing.T) {
	lines := []string{
		"╭────────╮╭──────╮",
		"│ hello  ││ side │",
		"│ world  ││ pane │",
		"╰────────╯╰──────╯",
	}
	// Dragged backwards, from the end of "world" up to "hello".
	s := screenSel{from: point{6, 2}, to: point{2, 1}}
	if got, want := s.text(lines), "hello\n world"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	s = screenSel{from: point{2, 1}, to: point{6, 3}}
	if got, want := s.text(lines), "hello\n world"; got != want {
		t.Fatalf("text over the frame = %q, want %q", got, want)
	}
}
