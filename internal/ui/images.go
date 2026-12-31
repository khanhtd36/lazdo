package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // the formats Decode knows; a GIF gives its first frame
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi/kitty"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // another format for Decode

	"github.com/khanhtd36/lazdo/internal/ado"
)

// Pictures are drawn by the Kitty graphics protocol, with placeholders: the
// terminal is sent each picture once, then draws it wherever special
// characters naming it appear. To the rest of lazdo those are text, one
// column each, that scrolls and clips like any other.

// ImageMode is which images in descriptions and comments are downloaded
// and drawn.
type ImageMode int

const (
	ImagesAll ImageMode = iota
	ImagesADO           // Azure DevOps attachments; others when opened
	ImagesOff
)

// ParseImageMode reads LAZDO_IMAGES; anything unknown means all.
func ParseImageMode(s string) ImageMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ado":
		return ImagesADO
	case "off", "0":
		return ImagesOff
	}
	return ImagesAll
}

const (
	maxImagePixels  = 50_000_000
	maxImageSide    = 3840      // a larger picture is scaled down to this
	maxCachedImages = 1 << 30   // bytes of PNG kept in memory
	maxDrawnImages  = 200 << 20 // bytes of pixels the terminal holds; Ghostty drops pictures past 320 MB
	resizeSettle    = 150 * time.Millisecond
)

type imageState int

const (
	imageIdle imageState = iota
	imageLoading
	imageReady
	imageFailed
)

type picture struct {
	state imageState
	err   error
	png   []byte
	w, h  int
	id    int // the terminal's name for it
	used  int // the store's clock when last on screen
	// sent is whether the terminal has it; sizes are the placements the
	// terminal knows, by columns and rows.
	sent  bool
	sizes map[[2]int]int
}

func (p *picture) pixelBytes() int { return p.w * p.h * 4 }

// imageStore holds the pictures downloaded and what the terminal was told
// of them. A nil store draws none.
type imageStore struct {
	mode         ImageMode
	cellW, cellH int // a character cell in pixels
	out          io.Writer

	pics     map[string]*picture // by URL
	clock    int
	nextID   int
	resizing int // which resize is settling; 0 when none
	resizes  int
	slots    chan struct{} // limits downloads at once

	mu     sync.Mutex // guards outbox
	outbox []string
	sendMu sync.Mutex // one flush at a time, so outbox keeps its order
}

func newImageStore(mode ImageMode, cellW, cellH int, out io.Writer) *imageStore {
	return &imageStore{
		mode: mode, cellW: cellW, cellH: cellH, out: out,
		pics: map[string]*picture{}, nextID: 0x10000 + os.Getpid()%0xE00000, slots: make(chan struct{}, 4),
	}
}

type (
	imageLoadedMsg struct {
		url  string
		png  []byte
		w, h int
		err  error
	}
	imagesSettledMsg struct{ resize int }
)

func (s *imageStore) enabled() bool { return s != nil && s.mode != ImagesOff && s.cellW > 0 }

func (s *imageStore) pic(url string) *picture {
	p, ok := s.pics[url]
	if !ok {
		s.nextID++
		p = &picture{id: s.nextID, sizes: map[[2]int]int{}}
		s.pics[url] = p
	}
	return p
}

// fit is the cells a picture takes within cols by rows, never enlarged.
func (s *imageStore) fit(p *picture, cols, rows int) (c, r int) {
	// Placeholders can number this many rows and columns.
	const most = 297
	cols, rows = max(1, min(cols, most)), max(1, min(rows, most))
	w, h := float64(p.w)/float64(s.cellW), float64(p.h)/float64(s.cellH)
	scale := min(1, float64(cols)/w, float64(rows)/h)
	c = max(1, min(cols, int(math.Round(w*scale))))
	r = max(1, min(rows, int(math.Round(h*scale))))
	return c, r
}

// draw is the rows of text that show a loaded picture within cols by rows.
// While the screen is being resized they are blank, at the same size: the
// terminal hears of the new size once, when the resizing is over.
func (s *imageStore) draw(url string, cols, rows int) (lines []string, width int, ok bool) {
	if !s.enabled() {
		return nil, 0, false
	}
	p := s.pics[url]
	if p == nil || p.state != imageReady {
		return nil, 0, false
	}
	c, r := s.fit(p, cols, rows)
	lines = make([]string, r)
	if s.resizing != 0 {
		for i := range lines {
			lines[i] = strings.Repeat(" ", c)
		}
		return lines, c, true
	}
	place := p.placement(c, r)
	for y := range lines {
		var b strings.Builder
		// The picture's ID is the text color, its placement the underline's.
		fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%d;58;2;%d;%d;%dm",
			p.id>>16&255, p.id>>8&255, p.id&255, place>>16&255, place>>8&255, place&255)
		for x := range c {
			b.WriteRune(kitty.Placeholder)
			b.WriteRune(kitty.Diacritic(y))
			b.WriteRune(kitty.Diacritic(x))
		}
		b.WriteString("\x1b[39;59m")
		lines[y] = b.String()
	}
	return lines, c, true
}

// placement names a size of the picture.
func (p *picture) placement(c, r int) int { return c<<9 | r }

// shown is a picture on screen, and the room it was given.
type shown struct {
	url        string
	cols, rows int
	asked      bool // opened by the user, so loaded in any mode
}

// sync downloads the pictures on screen that aren't yet, and tells the
// terminal about those it doesn't know. started is whether any download did.
func (s *imageStore) sync(client *ado.Client, visible []shown) (cmd tea.Cmd, started bool) {
	if !s.enabled() {
		return nil, false
	}
	s.clock++
	var cmds []tea.Cmd
	for _, v := range visible {
		p := s.pic(v.url)
		p.used = s.clock
		if p.state == imageIdle && (v.asked || s.mode == ImagesAll || ado.IsADOURL(v.url)) {
			p.state, started = imageLoading, true
			cmds = append(cmds, s.load(client, v.url))
		}
	}
	if s.resizing == 0 {
		for _, v := range visible {
			if p := s.pic(v.url); p.state == imageReady {
				s.place(p, v)
			}
		}
	}
	if s.flushNeeded() {
		cmds = append(cmds, s.flush)
	}
	return tea.Batch(cmds...), started
}

func (s *imageStore) load(client *ado.Client, url string) tea.Cmd {
	return func() tea.Msg {
		s.slots <- struct{}{}
		defer func() { <-s.slots }()
		b, err := client.Image(context.Background(), url)
		if err != nil {
			return imageLoadedMsg{url: url, err: err}
		}
		data, w, h, err := toPNG(b)
		return imageLoadedMsg{url: url, png: data, w: w, h: h, err: err}
	}
}

// toPNG is an image file as a PNG the terminal takes, with its size.
func toPNG(b []byte) (data []byte, w, h int, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	switch {
	case err != nil:
		return nil, 0, 0, errors.New("not a PNG, JPEG, GIF or WebP")
	case cfg.Width <= 0 || cfg.Height <= 0:
		return nil, 0, 0, errors.New("empty image")
	case cfg.Width > maxImagePixels/cfg.Height:
		return nil, 0, 0, fmt.Errorf("over %d megapixels", maxImagePixels/1_000_000)
	}
	w, h = cfg.Width, cfg.Height
	scale := min(1, maxImageSide/float64(max(w, h)))
	if format == "png" && scale == 1 {
		return b, w, h, nil
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, 0, 0, errors.New("damaged image")
	}
	if scale < 1 {
		w, h = max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
		small := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = small
	}
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&out, img); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), w, h, nil
}

func (s *imageStore) onLoaded(msg imageLoadedMsg) {
	p := s.pic(msg.url)
	if msg.err != nil {
		p.state, p.err = imageFailed, msg.err
		return
	}
	p.state, p.err, p.png, p.w, p.h = imageReady, nil, msg.png, msg.w, msg.h
	p.used = s.clock
	total := 0
	for _, x := range s.pics {
		total += len(x.png)
	}
	s.dropOldest(total-maxCachedImages, func(x *picture) int { return len(x.png) }, func(x *picture) {
		s.unsend(x)
		x.state, x.png = imageIdle, nil
	})
}

// dropOldest drops pictures off screen, longest unseen first, until over
// bytes are freed.
func (s *imageStore) dropOldest(over int, size func(*picture) int, drop func(*picture)) {
	if over <= 0 {
		return
	}
	var old []*picture
	for _, p := range s.pics {
		if p.used < s.clock && size(p) > 0 {
			old = append(old, p)
		}
	}
	slices.SortFunc(old, func(a, b *picture) int { return a.used - b.used })
	for _, p := range old {
		if over <= 0 {
			return
		}
		over -= size(p)
		drop(p)
	}
}

// retry lets failed pictures load again, and has the terminal told of the
// others anew: it may have dropped them without a word.
func (s *imageStore) retry() {
	if s == nil {
		return
	}
	for _, p := range s.pics {
		if p.state == imageFailed {
			p.state, p.err = imageIdle, nil
		}
	}
	s.resend()
}

// startResize blanks the pictures until the screen has kept its size for a
// moment.
func (s *imageStore) startResize() tea.Cmd {
	if !s.enabled() {
		return nil
	}
	s.resizes++
	n := s.resizes
	s.resizing = n
	return tea.Tick(resizeSettle, func(time.Time) tea.Msg { return imagesSettledMsg{n} })
}

// settled ends the resize it was started for, unless another followed.
func (s *imageStore) settled(msg imagesSettledMsg) bool {
	if s == nil || msg.resize != s.resizing {
		return false
	}
	s.resizing = 0
	s.resend() // a resized terminal may have lost them
	return true
}

// --- What the terminal is told ---

// place makes the terminal know the picture at the size v shows it.
func (s *imageStore) place(p *picture, v shown) {
	if !p.sent {
		drawn := p.pixelBytes()
		for _, x := range s.pics {
			if x.sent {
				drawn += x.pixelBytes()
			}
		}
		s.dropOldest(drawn-maxDrawnImages, func(x *picture) int {
			if !x.sent {
				return 0
			}
			return x.pixelBytes()
		}, s.unsend)
		s.transmit(p)
		p.sent = true
	}
	c, r := s.fit(p, v.cols, v.rows)
	if _, ok := p.sizes[[2]int{c, r}]; ok {
		return
	}
	n := p.placement(c, r)
	p.sizes[[2]int{c, r}] = n
	s.queue(fmt.Sprintf("\x1b_Ga=p,U=1,q=2,i=%d,p=%d,c=%d,r=%d\x1b\\", p.id, n, c, r))
}

// transmit queues the picture's data, in the chunks the protocol asks for.
func (s *imageStore) transmit(p *picture) {
	const chunk = 4096
	data := base64.StdEncoding.EncodeToString(p.png)
	head := fmt.Sprintf("a=t,f=100,q=2,i=%d,", p.id)
	for {
		n := min(chunk, len(data))
		more := 0
		if n < len(data) {
			more = 1
		}
		s.queue(fmt.Sprintf("\x1b_G%sm=%d;%s\x1b\\", head, more, data[:n]))
		if more == 0 {
			return
		}
		head, data = "q=2,", data[n:]
	}
}

// unsend frees the picture in the terminal.
func (s *imageStore) unsend(p *picture) {
	if p.sent {
		s.queue(fmt.Sprintf("\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", p.id))
	}
	p.sent = false
	clear(p.sizes)
}

// resend has the terminal told of every picture again, after another
// program had the screen.
func (s *imageStore) resend() {
	if s == nil {
		return
	}
	for _, p := range s.pics {
		s.unsend(p)
	}
}

func (s *imageStore) queue(seq string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outbox = append(s.outbox, seq)
}

func (s *imageStore) flushNeeded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outbox) > 0
}

// flush writes what is queued, a little at a time so the screen can be
// drawn in between.
func (s *imageStore) flush() tea.Msg {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	for {
		s.mu.Lock()
		n := min(16, len(s.outbox))
		seqs := strings.Join(s.outbox[:n], "")
		s.outbox = s.outbox[n:]
		s.mu.Unlock()
		if n == 0 {
			return nil
		}
		if _, err := io.WriteString(s.out, seqs); err != nil {
			return nil // the screen itself is gone
		}
	}
}

// --- Set-up ---

// ScreenWriter is stdout shared by the screen's drawing and the pictures':
// each write goes out whole.
type ScreenWriter struct {
	*os.File
	mu sync.Mutex
}

func (w *ScreenWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.File.Write(b)
}

// WriteString is Write: the file's own would go around the lock.
func (w *ScreenWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

// WithImages draws pictures on out, whose cells are cellW by cellH pixels.
func (m Model) WithImages(mode ImageMode, cellW, cellH int, out io.Writer) Model {
	m.images = newImageStore(mode, cellW, cellH, out)
	return m
}

// FreeImages has the terminal forget the pictures, when lazdo is done.
func (m Model) FreeImages() {
	if m.images.enabled() {
		m.images.resend()
		m.images.flush()
	}
}

// syncImages loads and draws what the last message brought on screen.
func (m Model) syncImages() tea.Cmd {
	if !m.images.enabled() || m.detail == nil || m.help != nil {
		return nil
	}
	if v, ok := m.modal.(*imageViewer); ok {
		cmd, _ := m.images.sync(m.detail.client, []shown{v.shown()})
		return cmd
	}
	if e, dr := m.detail.openDraft(); dr != nil && m.modal == nil {
		return m.detail.syncPreviews(e)
	}
	if m.modal != nil || m.detail.modal != nil {
		return nil
	}
	cmd, started := m.images.sync(m.detail.client, m.detail.visibleImages())
	if started {
		m.detail.rebuildOverview() // its markers say loading
	}
	return cmd
}
