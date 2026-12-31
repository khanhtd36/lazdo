package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/khanhtd36/lazdo/internal/actions"
	"github.com/khanhtd36/lazdo/internal/ado"
)

// Images pasted into a comment or description wait in memory, the text
// naming them "![image.png](pasted-1)". Sending the text uploads those it
// still names, puts their addresses in, and then posts it; the editor stays
// open until that worked.

const (
	previewRowsMax = 6
	previewsMax    = 3 // side by side
	// pasteGap is the longest pause between the keys of a pasted path; no
	// one types a whole path that fast.
	pasteGap = 100 * time.Millisecond
)

// pastedRef is where the text names a pasted image.
var pastedRef = regexp.MustCompile(`\]\(pasted-(\d+)([ )])`)

var pastedCount atomic.Int64

type pastedImage struct {
	key  string // its name in the imageStore
	name string // as the text shows it
	ext  string
	data []byte // the file as uploaded
	png  []byte // as previewed
	w, h int
	url  string // once uploaded
}

// draft is the part of an editor that pastes images and sends the text.
type draft struct {
	d      *detailModel
	images []*pastedImage // pasted-1 is the first
	busy   string         // what is being waited for; keys do nothing then
	note   string         // why the last paste or post failed
	stop   context.CancelFunc
	then   func() tea.Cmd // posts, once the images are uploaded

	burst   []rune // text typed without a pause, maybe a pasted path
	lastKey time.Time
}

// drafter is an editor with a draft.
type drafter interface {
	draftText() (*draft, string)
	onPasted(msg pastedMsg) tea.Cmd
	previewRows() int
}

type (
	pastedMsg struct {
		prID   int
		draft  *draft
		text   string
		images []*pastedImage
		err    error
	}
	uploadedMsg struct {
		prID  int
		draft *draft
		urls  map[*pastedImage]string
		err   error
	}
)

func (m pastedMsg) pullRequest() int   { return m.prID }
func (m uploadedMsg) pullRequest() int { return m.prID }

// uploadImage and readClipboard are replaced by tests.
var (
	uploadImage = func(ctx context.Context, c *ado.Client, pr ado.PullRequest, name string, data []byte) (string, error) {
		return c.Attach(ctx, pr, name, data)
	}
	readClipboard = actions.ReadClipboard
)

// openDraft is the open editor and its draft, if there is one.
func (d *detailModel) openDraft() (drafter, *draft) {
	if e, ok := d.modal.(drafter); ok {
		dr, _ := e.draftText()
		return e, dr
	}
	return nil, nil
}

// --- Pasting ---

// paste reads the clipboard, answered by a pastedMsg.
func (dr *draft) paste() tea.Cmd {
	prID := dr.d.pr.ID
	return func() tea.Msg {
		msg := pastedMsg{prID: prID, draft: dr}
		clip, err := readClipboard()
		switch {
		case err != nil:
			msg.err = err
		case len(clip.Files) > 0:
			msg.images, msg.err = imageFiles(clip.Files)
		case clip.Text != "":
			msg.text = strings.ReplaceAll(clip.Text, "\r\n", "\n")
		case len(clip.Image) > 0:
			var p *pastedImage
			if p, msg.err = newPastedImage("image.png", clip.Image); p != nil {
				msg.images = []*pastedImage{p}
			}
		default:
			msg.err = errors.New("nothing to paste: no text or image on the clipboard")
		}
		return msg
	}
}

func (dr *draft) pasteFile(path string) tea.Cmd {
	prID := dr.d.pr.ID
	return func() tea.Msg {
		images, err := imageFiles([]string{path})
		return pastedMsg{prID: prID, draft: dr, images: images, err: err}
	}
}

func imageFiles(paths []string) ([]*pastedImage, error) {
	out := make([]*pastedImage, 0, len(paths))
	for _, path := range paths {
		name := filepath.Base(path)
		st, err := os.Stat(path)
		switch {
		case err != nil:
			return nil, err
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not an image", name)
		case st.Size() > ado.MaxImageBytes:
			return nil, fmt.Errorf("%s is over %d MB", name, ado.MaxImageBytes>>20)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		p, err := newPastedImage(name, b)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func newPastedImage(name string, data []byte) (*pastedImage, error) {
	if len(data) > ado.MaxImageBytes {
		return nil, fmt.Errorf("%s is over %d MB", name, ado.MaxImageBytes>>20)
	}
	_, format, _ := image.DecodeConfig(bytes.NewReader(data))
	png, w, h, err := toPNG(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	// Brackets and line breaks would end the name in the markdown.
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]\`, r) || unicode.IsControl(r) {
			return '_'
		}
		return r
	}, name)
	return &pastedImage{
		key: fmt.Sprintf("pasted:%d", pastedCount.Add(1)), name: name,
		ext: "." + strings.Replace(format, "jpeg", "jpg", 1), data: data, png: png, w: w, h: h,
	}, nil
}

// uploadName is a file name no other attachment of the pull request has.
func (p *pastedImage) uploadName(now time.Time, n int) string {
	base := strings.Map(func(r rune) rune {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
			return r
		}
		return '-'
	}, strings.TrimSuffix(p.name, filepath.Ext(p.name)))
	base = strings.Trim(base[:min(len(base), 40)], "-")
	if base == "" {
		base = "image"
	}
	return fmt.Sprintf("%s-%s-%d%s", base, strings.Replace(now.Format("20060102-150405.000"), ".", "", 1), n, p.ext)
}

// add keeps pasted images and returns the text that names them.
func (dr *draft) add(images []*pastedImage) string {
	refs := make([]string, 0, len(images))
	for _, p := range images {
		dr.images = append(dr.images, p)
		refs = append(refs, fmt.Sprintf("![%s](pasted-%d)", p.name, len(dr.images)))
	}
	return strings.Join(refs, " ")
}

// typedPath notices the path of an image file pasted as text: some
// terminals (Rex) save a pasted screenshot and type its path. n is how many
// characters it took.
func (dr *draft) typedPath(msg tea.KeyMsg) (path string, n int, ok bool) {
	if msg.Type != tea.KeyRunes && msg.Type != tea.KeySpace {
		dr.burst = nil
		return "", 0, false
	}
	now := time.Now()
	if now.Sub(dr.lastKey) > pasteGap {
		dr.burst = nil
	}
	dr.lastKey = now
	for _, r := range msg.Runes {
		if !unicode.IsControl(r) {
			dr.burst = append(dr.burst, r)
		}
	}
	path = string(dr.burst)
	if q := path; len(q) > 2 && (q[0] == '"' || q[0] == '\'') && q[len(q)-1] == q[0] {
		path = q[1 : len(q)-1]
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
	default:
		return "", 0, false
	}
	// A network path is left alone: looking would sign in to its server.
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return "", 0, false
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return "", 0, false
	}
	n, dr.burst = len(dr.burst), nil
	return path, n, true
}

// --- Sending ---

// used are the pasted images the text still names.
func (dr *draft) used(text string) []*pastedImage {
	var out []*pastedImage
	for _, m := range pastedRef.FindAllStringSubmatch(text, -1) {
		if p := dr.image(m[1]); p != nil && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func (dr *draft) image(number string) *pastedImage {
	n, err := strconv.Atoi(number)
	if err != nil || n < 1 || n > len(dr.images) {
		return nil
	}
	return dr.images[n-1]
}

// expand puts the images' addresses in the text; for one not uploaded yet,
// something as long as its address will be.
func (dr *draft) expand(text string) string {
	return pastedRef.ReplaceAllStringFunc(text, func(ref string) string {
		m := pastedRef.FindStringSubmatch(ref)
		p := dr.image(m[1])
		if p == nil {
			return ref
		}
		u := p.url
		if u == "" {
			u = strings.Repeat("x", 200+len(dr.d.client.Org)+min(40, len(p.name)))
		}
		return "](" + u + m[2]
	})
}

// send uploads the images text names, then runs post with their addresses
// in it. What failed is noted and can be sent again; images that did
// upload aren't uploaded twice.
func (dr *draft) send(text string, post func(text string) tea.Cmd) tea.Cmd {
	dr.note = ""
	dr.then = func() tea.Cmd {
		cmd := post(dr.expand(text))
		if cmd == nil {
			return nil
		}
		dr.busy = "posting…"
		return func() tea.Msg {
			msg := cmd()
			if done, ok := msg.(actionDoneMsg); ok {
				done.draft = dr
				return done
			}
			return msg
		}
	}
	var todo []*pastedImage
	for _, p := range dr.used(text) {
		if p.url == "" {
			todo = append(todo, p)
		}
	}
	if len(todo) == 0 {
		return dr.then()
	}
	dr.busy = "uploading " + countNoun(len(todo), "image") + "… · esc stop"
	ctx, stop := context.WithCancel(context.Background())
	dr.stop = stop
	client, pr := dr.d.client, dr.d.pr
	return func() tea.Msg {
		defer stop()
		msg := uploadedMsg{prID: pr.ID, draft: dr, urls: map[*pastedImage]string{}}
		for i, p := range todo {
			u, err := uploadImage(ctx, client, pr, p.uploadName(time.Now(), i+1), p.data)
			if err != nil {
				msg.err = fmt.Errorf("upload %s: %w", p.name, err)
				if errors.Is(ctx.Err(), context.Canceled) {
					msg.err = errors.New("upload stopped, nothing posted")
				}
				return msg
			}
			msg.urls[p] = u
		}
		return msg
	}
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (dr *draft) onUploaded(msg uploadedMsg) tea.Cmd {
	stopped := dr.stop == nil
	dr.busy, dr.stop = "", nil
	for p, u := range msg.urls {
		p.url = u
	}
	switch {
	case msg.err != nil:
		dr.note = msg.err.Error()
		return nil
	case stopped: // too late for the upload, not for the post
		dr.note = "upload stopped, nothing posted"
		return nil
	}
	return dr.then()
}

// waiting takes every key while the draft is being sent; esc stops an
// upload.
func (dr *draft) waiting(msg tea.KeyMsg) bool {
	if dr.busy == "" {
		dr.note = ""
		return false
	}
	if msg.String() == "esc" && dr.stop != nil {
		dr.stop()
		dr.stop = nil
		dr.busy = "stopping…"
	}
	return true
}

// foot is an editor's last lines: its keys, or what is going on.
func (dr *draft) foot(hint string, width int) string {
	switch {
	case dr.busy != "":
		return styleYellow.Render(dr.busy)
	case dr.note != "":
		return styleRed.Width(width).Render("error: "+dr.note) + "\n" + styleDim.Render(hint)
	}
	return styleDim.Render(hint)
}

// --- Previews ---

// previews are the first images the text names and the room each has.
func previews(e drafter, width int) ([]*pastedImage, []shown) {
	dr, text := e.draftText()
	images := dr.used(text)
	images = images[:min(len(images), previewsMax)]
	rows := make([]shown, 0, len(images))
	for _, p := range images {
		rows = append(rows, shown{url: p.key, cols: max(8, (width-2*(len(images)-1))/len(images)), rows: e.previewRows(), asked: true})
	}
	return images, rows
}

// syncPreviews hands the open draft's images to the store and has the
// terminal told of them.
func (d *detailModel) syncPreviews(e drafter) tea.Cmd {
	images, visible := previews(e, d.editorWidth())
	if e.previewRows() < 2 {
		return nil
	}
	for i, p := range images {
		if d.images.pic(visible[i].url).state != imageReady {
			d.images.onLoaded(imageLoadedMsg{url: p.key, png: p.png, w: p.w, h: p.h})
		}
	}
	cmd, _ := d.images.sync(d.client, visible)
	return cmd
}

// previewView lists the draft's images under its text, with their pictures
// where the terminal draws them; "" when there are none.
func (d *detailModel) previewView(e drafter) string {
	images, visible := previews(e, d.editorWidth())
	if len(images) == 0 {
		return ""
	}
	var cols []string
	for i, p := range images {
		room := visible[i]
		label := truncate(fmt.Sprintf("%s  %d×%d  %d KB", p.name, p.w, p.h, max(1, len(p.data)>>10)), room.cols)
		label = styleDim.Render(label) + strings.Repeat(" ", max(0, room.cols-ansi.StringWidth(label)))
		if i < len(images)-1 {
			label += "  "
		}
		if room.rows >= 2 {
			if pic, _, ok := d.images.draw(p.key, room.cols, room.rows); ok {
				label += "\n" + strings.Join(pic, "\n")
			}
		}
		cols = append(cols, label)
	}
	out := "\n" + lipgloss.JoinHorizontal(lipgloss.Top, cols...)
	dr, text := e.draftText()
	if more := len(dr.used(text)) - len(images); more > 0 {
		out += "\n" + styleDim.Render("and "+countNoun(more, "more image"))
	}
	return out
}

// editorWidth is the text's width in the comment and description editors.
func (d *detailModel) editorWidth() int { return min(100, max(40, d.width-10)) }
