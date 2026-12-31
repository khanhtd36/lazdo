package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/khanhtd36/lazdo/internal/ado"
)

// diffPicRows is how tall a picture gets in a diff's comments, where it
// parts the lines around it.
const diffPicRows = 10

// overviewPicRows leaves half of the Overview to its text.
func (d *detailModel) overviewPicRows() int { return max(3, d.vp.Height/2) }

// visibleImages are the images on screen, with the room each has.
func (d *detailModel) visibleImages() []shown {
	if d.run != nil || d.data == nil {
		return nil
	}
	var spans []imageSpan
	top, bottom := 0, 0
	switch d.tab {
	case tabOverview:
		spans, top, bottom = d.overviewImages, d.vp.YOffset, d.vp.YOffset+d.vp.Height
	case tabFiles:
		bottom = d.bodyHeight() - 2 // inside the frame
		spans = d.diffImages(d.files.top, bottom)
	case tabCommits, tabConflicts, tabCount:
	}
	var out []shown
	for _, s := range spans {
		if s.line < bottom && s.line+s.rows > top {
			out = append(out, shown{url: s.url, cols: s.maxCols, rows: s.maxPicRows})
		}
	}
	return out
}

// diffImages are the images in the comments from diff line first on, their
// places counted from that line's first row; height ends the search, unless
// negative.
func (d *detailModel) diffImages(first, height int) []imageSpan {
	ch, fd := d.currentDiff()
	if ch == nil || fd == nil {
		return nil
	}
	var out []imageSpan
	row := 0
	add := func(rows []string, spans []imageSpan) {
		shiftSpans(spans, row, 0)
		out = append(out, spans...)
		row += len(rows)
	}
	if len(d.diffLines()) == 0 {
		row = 2 // below the note saying why
		add(d.fileThreadBlock(ch))
	}
	for i := first; i < len(d.diffLines()) && (height < 0 || row < height); i++ {
		if i == 0 {
			add(d.fileThreadBlock(ch))
		}
		if height < 0 { // every image, wherever it is: no need for the rows
			row++
		} else {
			row += len(d.lineRows(fd, d.rowCache(ch), i))
		}
		add(d.threadBlock(ch, i))
	}
	return out
}

// onImageLoaded redraws with the picture in its marker's place. In the
// Overview, what is being read stays put when the picture is above it.
func (d *detailModel) onImageLoaded() {
	before, y := d.overviewImages, d.vp.YOffset
	d.rebuildOverview()
	if after := d.overviewImages; len(after) == len(before) {
		grown := 0
		for i, s := range before {
			if s.line+s.rows <= y {
				// Down to its last row, the picture is above.
				grown = after[i].line + after[i].rows - (s.line + s.rows)
			}
		}
		d.vp.SetYOffset(y + grown)
	}
	if d.tab == tabFiles && d.data != nil {
		d.scrollDiffToCursor()
	}
}

// imageKey opens the image nearest the top of the view.
func (d *detailModel) imageKey() tea.Cmd {
	if d.tab == tabOverview {
		at := 0
		for i, s := range d.overviewImages {
			at = i
			if s.line+s.rows > d.vp.YOffset {
				break
			}
		}
		return d.openImage(d.overviewImages, at)
	}
	all := d.diffImages(0, -1)
	// Those from the top line on are the last ones.
	at := len(all) - len(d.diffImages(d.files.top, -1))
	return d.openImage(all, max(0, min(at, len(all)-1)))
}

// openImage shows images[at] over the whole screen, or in the browser when
// the terminal draws no pictures.
func (d *detailModel) openImage(images []imageSpan, at int) tea.Cmd {
	if at >= len(images) {
		return statusCmd("no images here")
	}
	if !d.images.enabled() {
		return openURL(images[at].url, "opened "+images[at].name)
	}
	refs := make([]imageRef, 0, len(images))
	for _, s := range images {
		refs = append(refs, s.imageRef)
	}
	return func() tea.Msg { return showModalMsg{modal: &imageViewer{d: d, refs: refs, at: at}} }
}

// imageAt is a click in the Overview or on a diff's comments: it opens the
// image there.
func (d *detailModel) imageAt(spans []imageSpan, line, x int) (tea.Cmd, bool) {
	i, ok := spanAt(spans, line, x)
	if !ok {
		return nil, false
	}
	return d.openImage(spans, i), true
}

// --- Viewer ---

// imageViewer shows one image as large as the screen allows, and steps
// through the others beside it.
type imageViewer struct {
	d    *detailModel
	refs []imageRef
	at   int
}

func (v *imageViewer) shown() shown {
	return shown{url: v.refs[v.at].url, cols: v.d.width, rows: max(1, v.d.height-2), asked: true}
}

func (v *imageViewer) update(msg tea.KeyMsg) (modal, tea.Cmd) {
	v.d.status = ""
	ref, n := v.refs[v.at], len(v.refs)
	switch msg.String() {
	case "esc", "i", "enter":
		return nil, nil
	case "l", "right", "j", "down", "n":
		v.at = (v.at + 1) % n
	case "h", "left", "k", "up", "p", "N":
		v.at = (v.at + n - 1) % n
	case "o":
		return v, openURL(ref.url, "opened "+ref.name)
	case "y":
		return v, copyText(ref.url, "copied the image's URL")
	case "r":
		v.d.images.retry()
	}
	return v, nil
}

func (v *imageViewer) view(width int) string {
	ref, room := v.refs[v.at], v.shown()
	title := styleSection.Render(ref.name)
	if len(v.refs) > 1 {
		title += styleDim.Render(fmt.Sprintf("  %d/%d", v.at+1, len(v.refs)))
	}
	if p := v.d.images.pics[ref.url]; p != nil && p.state == imageReady {
		title += styleDim.Render(fmt.Sprintf("  %d×%d", p.w, p.h))
	}
	body := v.d.images.marker(ref)
	if pic, _, ok := v.d.images.draw(ref.url, room.cols, room.rows); ok {
		body = strings.Join(pic, "\n")
	}
	foot := styleDim.Render("h/l previous/next · o browser · y copy URL · r retry · esc close")
	if v.d.status != "" {
		foot = v.d.status
	}
	return truncate(title, width) + "\n" +
		lipgloss.Place(width, room.rows, lipgloss.Center, lipgloss.Center, body) + "\n" +
		truncate(foot, width)
}

// --- Diff comments ---

// threadBlock is the comments below diff line i, and the images in them.
func (d *detailModel) threadBlock(ch *ado.Change, i int) ([]string, []imageSpan) {
	lines := d.diffLines()
	if i >= len(lines) {
		return nil, nil
	}
	// On the first line, a comment on the file comes first.
	first := i != 0 || len(d.fileThreads(ch.Item.Path)) == 0
	var out []string
	var images []imageSpan
	for ti, t := range d.lineThreads(ch.Item.Path, lines[i]) {
		rows, spans := d.renderDiffThread(t, "", first && ti == 0 && i == d.files.cursor && d.files.inThread)
		shiftSpans(spans, len(out), 0)
		out, images = append(out, rows...), append(images, spans...)
	}
	return out, images
}

// fileThreadBlock is the comments on the whole file, drawn above its
// first line; enter there steps into the first.
func (d *detailModel) fileThreadBlock(ch *ado.Change) ([]string, []imageSpan) {
	var out []string
	var images []imageSpan
	for ti, t := range d.fileThreads(ch.Item.Path) {
		rows, spans := d.renderDiffThread(t, "on this file", ti == 0 && d.files.cursor == 0 && d.files.inThread)
		shiftSpans(spans, len(out), 0)
		out, images = append(out, rows...), append(images, spans...)
	}
	return out, images
}
