package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/khanhtd36/lazdo/internal/ado"
)

const shotURL = "https://dev.azure.com/org/g/_apis/git/repositories/g/pullRequests/1/attachments/image%20%282%29.png"

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testStore() (*imageStore, *bytes.Buffer) {
	var out bytes.Buffer
	return newImageStore(ImagesAll, 8, 16, &out), &out
}

func loaded(t *testing.T, url string, w, h int) imageLoadedMsg {
	t.Helper()
	return imageLoadedMsg{url: url, png: testPNG(t, w, h), w: w, h: h}
}

// imageModel is a pull request open on its Overview, with desc.
func imageModel(t *testing.T, desc string) (Model, *bytes.Buffer) {
	t.Helper()
	m := views(t)["detail Overview"]
	s, out := testStore()
	m.images = s
	m.detail.data.Description = desc
	m.detail.resize(m.width, m.height)
	next, _ := m.Update(statusMsg(""))
	return next.(Model), out
}

func TestTakeImages(t *testing.T) {
	for src, want := range map[string][]imageRef{
		"a ![shot](https://x.com/a.png) b": {{"https://x.com/a.png", "shot"}},
		"![](" + shotURL + ")":             {{shotURL, "image (2).png"}},
		"![a](https://x.com/a.png =300x200)![b](https://x.com/b_(1).png \"t\")": {{"https://x.com/a.png", "a"}, {"https://x.com/b_(1).png", "b"}},
		`<img width="3" src="https://x.com/a.png?a=1&amp;b=2" alt="pic">`:       {{"https://x.com/a.png?a=1&b=2", "pic"}},
		"`![a](https://x.com/a.png)`":                                           nil,
		"```\n![a](https://x.com/a.png)\n```":                                   nil,
		"![a](relative.png)":                                                    nil,
		"[link](https://x.com/a.png)":                                           nil,
	} {
		_, got := takeImages(src)
		if len(got) != len(want) {
			t.Errorf("%q: got %v, want %v", src, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%q: got %v, want %v", src, got[i], want[i])
			}
		}
	}
}

func TestBlocksDrawMarkersThenPictures(t *testing.T) {
	s, _ := testStore()
	md := newMarkdownCache()
	src := "before\n\n![shot](https://x.com/a.png)\n\nsee ![b](https://x.com/b.png) here"
	lines, spans := md.blocks(s, src, 60, 10)
	text := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(text, "[image: shot]") || !strings.Contains(text, "see [image: b] here") || len(spans) != 2 {
		t.Fatalf("markers: %q %+v", text, spans)
	}
	for _, sp := range spans {
		if !strings.HasPrefix(ansi.Strip(ansi.Cut(lines[sp.line], sp.x, sp.x+sp.width)), "[image: ") {
			t.Errorf("span off its marker: %+v in %q", sp, lines[sp.line])
		}
	}
	s.onLoaded(loaded(t, "https://x.com/a.png", 1600, 800))
	lines, spans = md.blocks(s, src, 60, 10)
	// 200x50 cells, held to 10 rows: 40 columns.
	if spans[0].rows != 10 || spans[0].width != 40 {
		t.Fatalf("picture: %+v", spans[0])
	}
	for i := range 10 {
		row := lines[spans[0].line+i]
		if strings.Count(row, string(kitty.Placeholder)) != 40 || ansi.StringWidth(row) != spans[0].x+40 {
			t.Fatalf("row %d: %q", i, row)
		}
	}
	// A small one keeps its size.
	s.onLoaded(loaded(t, "https://x.com/b.png", 80, 32))
	if _, spans = md.blocks(s, src, 60, 10); spans[1].width != 10 || spans[1].rows != 2 {
		t.Errorf("small picture: %+v", spans[1])
	}
	// Without a terminal that draws them, markers stay.
	if lines, _ = md.blocks(nil, src, 60, 10); !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "[image: shot]") {
		t.Error("no marker without a store")
	}
}

func TestPictureIsSentOnceAndPlacedPerSize(t *testing.T) {
	s, out := testStore()
	s.onLoaded(loaded(t, shotURL, 800, 800))
	client := ado.NewClient("org")
	for _, cols := range []int{80, 40, 40} {
		s.sync(client, []shown{{url: shotURL, cols: cols, rows: 50}})
	}
	s.flush()
	if n := strings.Count(out.String(), "a=t,"); n != 1 {
		t.Errorf("data sent %d times", n)
	}
	if n := strings.Count(out.String(), "a=p,"); n != 2 {
		t.Errorf("placed %d times, want one per size", n)
	}
}

func TestResizeBlanksUntilSettled(t *testing.T) {
	m, out := imageModel(t, "![shot]("+shotURL+")")
	next, _ := m.Update(loaded(t, shotURL, 1600, 800))
	m = next.(Model)
	if !strings.ContainsRune(m.View(), kitty.Placeholder) {
		t.Fatal("no picture")
	}
	m.images.flush()
	out.Reset()
	for _, w := range []int{120, 110, 100} {
		next, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		m = next.(Model)
	}
	if strings.ContainsRune(m.View(), kitty.Placeholder) || m.images.flushNeeded() {
		t.Error("pictures drawn while resizing")
	}
	next, _ = m.Update(imagesSettledMsg{m.images.resizes - 1})
	m = next.(Model)
	if strings.ContainsRune(m.View(), kitty.Placeholder) {
		t.Error("an earlier resize settled the last one")
	}
	next, _ = m.Update(imagesSettledMsg{m.images.resizes})
	m = next.(Model)
	if !strings.ContainsRune(m.View(), kitty.Placeholder) {
		t.Error("no picture after the resize")
	}
}

func TestImagesLoadOnlyInView(t *testing.T) {
	m, _ := imageModel(t, strings.Repeat("line\n\n", 100)+"![shot]("+shotURL+")")
	if p := m.images.pics[shotURL]; p != nil {
		t.Fatalf("loaded out of view: %+v", p)
	}
	for range 40 {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
		m = next.(Model)
		if m.images.pics[shotURL] != nil {
			break
		}
	}
	if p := m.images.pics[shotURL]; p == nil || p.state != imageLoading {
		t.Fatalf("not loading in view: %+v", p)
	}
	if !strings.Contains(ansi.Strip(m.View()), "loading…") {
		t.Error("marker doesn't say loading")
	}
}

func TestADOModeLeavesOtherHosts(t *testing.T) {
	s, _ := testStore()
	s.mode = ImagesADO
	other := "https://example.com/a.png"
	s.sync(ado.NewClient("org"), []shown{{url: other}, {url: shotURL}})
	if s.pics[other].state != imageIdle || s.pics[shotURL].state != imageLoading {
		t.Error("ado mode should load Azure DevOps images only")
	}
	s.sync(ado.NewClient("org"), []shown{{url: other, asked: true}})
	if s.pics[other].state != imageLoading {
		t.Error("an opened image should load")
	}
}

func TestPictureAboveKeepsTextInPlace(t *testing.T) {
	m, _ := imageModel(t, "![shot]("+shotURL+")\n\n"+strings.Repeat("line\n\n", 100)+"end")
	d := m.detail
	d.vp.SetYOffset(d.overviewImages[0].line + 21)
	before := d.vp.View()
	m.Update(loaded(t, shotURL, 1600, 800))
	if d.overviewImages[0].rows < 2 || d.vp.View() != before {
		t.Error("the text moved")
	}
}

func TestViewerStepsAndCloses(t *testing.T) {
	m, _ := imageModel(t, "![one]("+shotURL+")\n\n![two](https://x.com/b.png)")
	press := func(k string) {
		t.Helper()
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		m = next.(Model)
		if k == "i" {
			next, _ = m.Update(cmd())
			m = next.(Model)
		}
	}
	press("i")
	if v := ansi.Strip(m.View()); !strings.Contains(v, "one  1/2") {
		t.Fatalf("viewer: %q", v)
	}
	press("l")
	next, _ := m.Update(imageLoadedMsg{url: "https://x.com/b.png", err: errors.New("404 Not Found")})
	m = next.(Model)
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "two  2/2") || !strings.Contains(v, "failed: 404 Not Found") {
		t.Errorf("second image: %q", v)
	}
	if n := strings.Count(v, "\n") + 1; n != m.height {
		t.Errorf("viewer is %d rows, screen %d", n, m.height)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m = next.(Model); m.modal != nil || m.detail == nil {
		t.Error("esc should close the viewer alone")
	}
}

func TestImagesInDiffComments(t *testing.T) {
	m := views(t)["detail diff"]
	s, _ := testStore()
	m.images = s
	d := m.detail
	ch := d.selectedChange()
	var th ado.Thread
	if err := json.Unmarshal([]byte(`{"id":99,"status":"active","threadContext":{"filePath":"`+ch.Item.Path+`"},"comments":[{"id":1,"commentType":"text","content":"![shot](`+shotURL+`)"}]}`), &th); err != nil {
		t.Fatal(err)
	}
	d.files.threads = append(d.files.threads, th)
	next, _ := m.Update(statusMsg(""))
	m = next.(Model)
	if p := s.pics[shotURL]; p == nil || p.state != imageLoading {
		t.Fatalf("not loading: %+v", p)
	}
	next, _ = m.Update(loaded(t, shotURL, 1600, 1600))
	m = next.(Model)
	sp := d.diffImages(0, -1)
	if len(sp) != 1 || sp[0].rows != diffPicRows {
		t.Fatalf("spans: %+v", sp)
	}
	// The span is where the picture is drawn, clicks included.
	view := strings.Split(m.View(), "\n")
	y := d.bodyTop() + 1 + sp[0].line
	x := d.treeWidth() + 1 + sp[0].x
	if !strings.ContainsRune(ansi.Cut(view[y], x, x+1), kitty.Placeholder) || strings.ContainsRune(view[y-1], kitty.Placeholder) {
		t.Fatalf("picture not at %d,%d", x, y)
	}
	_, cmd := tap(m, x, y)
	if cmd == nil {
		t.Fatal("click did nothing")
	}
}

func TestCacheDropsLongestUnseen(t *testing.T) {
	s, _ := testStore()
	for i, u := range []string{"a", "b", "c"} {
		s.pics[u] = &picture{state: imageReady, png: make([]byte, 10), used: i, sizes: map[[2]int]int{}}
	}
	s.clock = 2 // c is on screen
	s.dropOldest(25, func(p *picture) int { return len(p.png) }, func(p *picture) { p.png = nil })
	if s.pics["a"].png != nil || s.pics["b"].png != nil || s.pics["c"].png == nil {
		t.Error("should drop a and b, and keep what is on screen")
	}
}

func TestToPNG(t *testing.T) {
	var j bytes.Buffer
	if err := jpeg.Encode(&j, image.NewGray(image.Rect(0, 0, 5000, 100)), nil); err != nil {
		t.Fatal(err)
	}
	b, w, h, err := toPNG(j.Bytes())
	if err != nil || w != maxImageSide || h != 76 || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Errorf("jpeg: %d×%d %v", w, h, err)
	}
	if _, _, _, err := toPNG([]byte("<svg/>")); err == nil {
		t.Error("svg should be refused")
	}
}

func TestSelectionSkipsPictures(t *testing.T) {
	cell := "\x1b[38;2;1;2;3m" + string(kitty.Placeholder) + string(kitty.Diacritic(0)) + string(kitty.Diacritic(0)) + "\x1b[39m"
	sel := screenSel{from: point{0, 0}, to: point{5, 1}, dragged: true}
	if got := sel.text([]string{"hello", cell + cell}); got != "hello" {
		t.Errorf("copied %q", got)
	}
	if !strings.Contains(sel.highlight("hello\n"+cell), cell) {
		t.Error("highlight broke the picture")
	}
}
