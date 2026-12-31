package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/khanhtd36/lazdo/internal/actions"
	"github.com/khanhtd36/lazdo/internal/ado"
)

func clipboardHolds(t *testing.T, c actions.Clip) {
	t.Helper()
	was := readClipboard
	t.Cleanup(func() { readClipboard = was })
	readClipboard = func() (actions.Clip, error) { return c, nil }
}

// uploads records uploaded names; fail makes the next ones fail.
func uploads(t *testing.T) (names *[]string, fail *error) {
	t.Helper()
	names, fail = new([]string), new(error)
	was := uploadImage
	t.Cleanup(func() { uploadImage = was })
	uploadImage = func(ctx context.Context, _ *ado.Client, _ ado.PullRequest, name string, _ []byte) (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if *fail != nil {
			return "", *fail
		}
		*names = append(*names, name)
		return "https://dev.azure.com/org/" + name, nil
	}
	return names, fail
}

var altV = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}, Alt: true}

// answer feeds what a command answers back, until nothing follows.
func answer(d *detailModel, cmd tea.Cmd) {
	for cmd != nil {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				answer(d, c)
			}
			return
		}
		if done, ok := msg.(actionDoneMsg); ok && done.err == nil {
			d.update(msg) // what follows reloads from the server
			return
		}
		cmd = d.update(msg)
	}
}

// posting is a comment editor whose posts are recorded, or fail.
func posting(t *testing.T) (d *detailModel, e *editorModal, posted *[]string, fail *error) {
	t.Helper()
	d = fakeDetail(t, 140)
	posted, fail = new([]string), new(error)
	e = d.mentionEditor("New comment", "", func(content string) tea.Cmd {
		return func() tea.Msg {
			if *fail == nil {
				*posted = append(*posted, content)
			}
			return actionDoneMsg{prID: d.pr.ID, text: "comment posted", err: *fail}
		}
	})
	d.modal = e
	return d, e, posted, fail
}

func TestPastedImageIsUploadedWhenPosted(t *testing.T) {
	d, e, posted, failPost := posting(t)
	names, failUpload := uploads(t)
	clipboardHolds(t, actions.Clip{Image: testPNG(t, 20, 10)})
	typeInto(d, "look ")
	answer(d, d.update(altV))
	answer(d, d.update(altV))
	if v := e.ta.Value(); v != "look ![image.png](pasted-1)![image.png](pasted-2)" || len(*names) != 0 {
		t.Fatalf("text %q, uploaded %v", v, *names)
	}

	ctrlS := tea.KeyMsg{Type: tea.KeyCtrlS}
	*failUpload = errors.New("no network")
	answer(d, d.update(ctrlS))
	if d.modal != e || !strings.Contains(e.view(140), "no network") || len(*posted) != 0 {
		t.Fatalf("a failed upload keeps the draft and says why:\n%s", e.view(140))
	}
	*failUpload, *failPost = nil, errors.New("server said no")
	answer(d, d.update(ctrlS))
	if d.modal != e || !strings.Contains(e.view(140), "server said no") || len(*names) != 2 {
		t.Fatalf("a failed post keeps the draft: %v\n%s", *names, e.view(140))
	}
	*failPost = nil
	answer(d, d.update(ctrlS))
	if d.modal != nil || len(*names) != 2 || (*names)[0] == (*names)[1] {
		t.Fatalf("posted closes, nothing uploaded twice: %T %v", d.modal, *names)
	}
	want := "look ![image.png](https://dev.azure.com/org/" + (*names)[0] + ")![image.png](https://dev.azure.com/org/" + (*names)[1] + ")"
	if len(*posted) != 1 || (*posted)[0] != want {
		t.Fatalf("posted %q, want %q", *posted, want)
	}
}

func TestImageTakenOutOfTheTextIsNotUploaded(t *testing.T) {
	d, e, posted, _ := posting(t)
	names, _ := uploads(t)
	clipboardHolds(t, actions.Clip{Image: testPNG(t, 20, 10)})
	answer(d, d.update(altV))
	e.ta.SetValue("never mind")
	answer(d, d.update(tea.KeyMsg{Type: tea.KeyCtrlS}))
	if len(*names) != 0 || len(*posted) != 1 {
		t.Fatalf("uploaded %v, posted %v", *names, *posted)
	}
}

func TestEscStopsAnUpload(t *testing.T) {
	d, e, posted, _ := posting(t)
	uploads(t)
	clipboardHolds(t, actions.Clip{Image: testPNG(t, 20, 10)})
	answer(d, d.update(altV))
	for _, late := range []bool{false, true} { // esc before the upload, and after it but unheard
		cmd := d.update(tea.KeyMsg{Type: tea.KeyCtrlS})
		typeInto(d, "ignored")
		var msg tea.Msg
		if late {
			msg = cmd()
		}
		press(d, "esc")
		if !late {
			msg = cmd()
		}
		answer(d, d.update(msg))
		if d.modal != e || e.draft.busy != "" || len(*posted) != 0 || strings.Contains(e.ta.Value(), "ignored") {
			t.Fatalf("late %v: %T busy %q posted %v", late, d.modal, e.draft.busy, *posted)
		}
	}
}

func TestAnotherActionLeavesTheDraftOpen(t *testing.T) {
	d, e, _, _ := posting(t)
	typeInto(d, "hello")
	d.update(tea.KeyMsg{Type: tea.KeyCtrlS})
	d.update(actionDoneMsg{prID: d.pr.ID, text: "voted"})
	if d.modal != e {
		t.Fatal("a vote's answer closed the draft")
	}
}

func TestPasteTextFilesAndRefusals(t *testing.T) {
	dir := t.TempDir()
	shot, notes := filepath.Join(dir, "my shot [1].png"), filepath.Join(dir, "notes.txt")
	for path, b := range map[string][]byte{shot: testPNG(t, 8, 8), notes: []byte("hi")} {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		clip       actions.Clip
		text, note string
	}{
		{actions.Clip{Text: "a\r\nb"}, "a\nb", ""},
		{actions.Clip{Files: []string{shot}}, "![my shot _1_.png](pasted-1)", ""},
		{actions.Clip{Files: []string{notes}}, "", "notes.txt"},
		{actions.Clip{Files: []string{dir}}, "", "is not an image"},
		{actions.Clip{}, "", "nothing to paste"},
	} {
		d, e, _, _ := posting(t)
		clipboardHolds(t, tc.clip)
		answer(d, d.update(altV))
		if e.ta.Value() != tc.text || !strings.Contains(e.draft.note, tc.note) {
			t.Errorf("%+v: text %q note %q", tc.clip, e.ta.Value(), e.draft.note)
		}
	}
}

func TestTypedPathOfAnImageBecomesTheImage(t *testing.T) {
	shot := filepath.Join(t.TempDir(), "rex-clipboard-190.png")
	if err := os.WriteFile(shot, testPNG(t, 8, 8), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := func(d *detailModel, s string, pause time.Duration) {
		for _, r := range s {
			if e, dr := d.openDraft(); e != nil {
				dr.lastKey = dr.lastKey.Add(-pause)
			}
			answer(d, d.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}))
		}
	}
	d, e, _, _ := posting(t)
	keys(d, "x", time.Second)
	e.draft.lastKey = time.Time{}
	keys(d, "\x00"+shot, 0)
	if v := e.ta.Value(); v != "x![rex-clipboard-190.png](pasted-1)" {
		t.Errorf("pasted path: %q", v)
	}
	d, e, _, _ = posting(t)
	keys(d, shot, time.Second)
	if v := e.ta.Value(); v != shot {
		t.Errorf("a path typed by hand stays: %q", v)
	}
	// In the title it goes to the description.
	d = fakeDetail(t, 140)
	press(d, "E")
	p := d.modal.(*prEditor)
	title := p.title.Value()
	keys(d, shot, 0)
	if p.title.Value() != title || !strings.Contains(p.desc.Value(), "(pasted-1)") {
		t.Errorf("title %q, description %q", p.title.Value(), p.desc.Value())
	}
}

func TestDescriptionCountsTheImagesAddress(t *testing.T) {
	d := fakeDetail(t, 140)
	press(d, "E")
	p := d.modal.(*prEditor)
	p.focus(true)
	clipboardHolds(t, actions.Clip{Image: testPNG(t, 8, 8)})
	p.desc.SetValue(strings.Repeat("x", ado.MaxDescriptionLength-100))
	answer(d, d.update(altV))
	if _, _, why := p.edits(); !strings.Contains(why, "4000") {
		t.Fatalf("the address won't fit: %q", why)
	}
}

func TestDraftPreview(t *testing.T) {
	m, out := imageModel(t, "text")
	m.detail.modal = m.detail.newCommentEditor()
	clipboardHolds(t, actions.Clip{Image: testPNG(t, 160, 32)})
	next, cmd := m.Update(altV)
	next, _ = next.(Model).Update(cmd())
	m = next.(Model)
	view := m.View()
	if !strings.Contains(ansi.Strip(view), "image.png  160×32") || strings.Count(view, string(kitty.Placeholder)) != 20*2 {
		t.Fatalf("no preview:\n%s", ansi.Strip(view))
	}
	m.images.flush()
	if !strings.Contains(out.String(), "a=t,") {
		t.Error("the terminal wasn't sent the picture")
	}
	if h := strings.Count(view, "\n") + 1; h > m.height {
		t.Errorf("%d rows on a screen of %d", h, m.height)
	}
	m.images = nil
	m.detail.images = nil
	if v := ansi.Strip(m.detail.modal.view(m.width)); !strings.Contains(v, "160×32") {
		t.Errorf("without pictures the list stays:\n%s", v)
	}
}

func TestUploadName(t *testing.T) {
	at := time.Date(2026, 12, 31, 15, 4, 5, 6e6, time.UTC)
	for name, want := range map[string]string{
		"image.png":        "image-20261231150405006-1.png",
		"Ảnh chụp (2).PNG": "nh-ch-p--2-20261231150405006-1.png",
		"图.png":            "image-20261231150405006-1.png",
	} {
		got := (&pastedImage{name: name, ext: ".png"}).uploadName(at, 1)
		if strings.Replace(got, "-1504", "1504", 1) != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
