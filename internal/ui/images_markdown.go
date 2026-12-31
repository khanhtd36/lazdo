package ui

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// imageRef is an image named in markdown.
type imageRef struct{ url, name string }

// imageSpan is where an image is in some rendered lines: its marker, its
// picture, or the one below the other.
type imageSpan struct {
	imageRef
	line, x             int
	rows, width         int // what it covers
	maxCols, maxPicRows int // the room its picture was given
}

func shiftSpans(spans []imageSpan, lines, x int) {
	for i := range spans {
		spans[i].line += lines
		spans[i].x += x
	}
}

// spanAt is the image at a line and column.
func spanAt(spans []imageSpan, line, x int) (int, bool) {
	for i, s := range spans {
		if line >= s.line && line < s.line+s.rows && x >= s.x && x < s.x+s.width {
			return i, true
		}
	}
	return 0, false
}

// markdownImage matches code first, so an image written in code stays
// text; then ![alt](url "title" =WxH), as Azure DevOps writes it; then an
// <img> tag.
var (
	markdownImage = regexp.MustCompile("(?s)```.*?(?:```|$)|~~~.*?(?:~~~|$)|``.*?``|`[^`\n]*`" +
		`|!\[([^\]]*)\]\(\s*<?(https?://(?:[^\s()<>]|\([^\s()]*\))+)>?(?:\s+"[^"]*")?(?:\s+=[\d%]*x?[\d%]*)?\s*\)` +
		`|<img\s[^>]*>`)
	imgSrc = regexp.MustCompile(`(?i)\ssrc\s*=\s*["']?(https?://[^"'\s>]+)`)
	imgAlt = regexp.MustCompile(`(?i)\salt\s*=\s*"([^"]*)"`)
	// imageToken stands for an image while the markdown is rendered: one
	// word, in private characters no comment has a use for.
	imageToken = regexp.MustCompile("\uE000([0-9]+)\uE001")
)

// takeImages puts tokens in src for its images.
func takeImages(src string) (string, []imageRef) {
	src = strings.NewReplacer("\uE000", "", "\uE001", "").Replace(src)
	var refs []imageRef
	out := markdownImage.ReplaceAllStringFunc(src, func(s string) string {
		var ref imageRef
		switch s[0] {
		case '!':
			m := markdownImage.FindStringSubmatch(s)
			ref = imageRef{url: m[2], name: m[1]}
		case '<':
			m := imgSrc.FindStringSubmatch(s)
			if m == nil {
				return s
			}
			ref.url = strings.ReplaceAll(m[1], "&amp;", "&")
			if alt := imgAlt.FindStringSubmatch(s); alt != nil {
				ref.name = alt[1]
			}
		default:
			return s
		}
		ref.name = imageName(ref)
		refs = append(refs, ref)
		return "\uE000" + strconv.Itoa(len(refs)-1) + "\uE001"
	})
	return out, refs
}

// imageName is the alt text, else the file's name.
func imageName(r imageRef) string {
	name := r.name
	if strings.TrimSpace(name) == "" {
		if u, err := url.Parse(r.url); err == nil {
			name = path.Base(u.Path)
		}
	}
	name = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, name)
	return ansi.Truncate(strings.Join(strings.Fields(name), " "), 40, "…")
}

// blocks renders markdown with its images: pictures of at most picRows
// rows once loaded, markers until then or when none can be drawn.
func (m *markdownCache) blocks(images *imageStore, src string, width, picRows int) ([]string, []imageSpan) {
	src, refs := takeImages(src)
	text := strings.Split(m.render(src, width), "\n")
	if len(refs) == 0 {
		return text, nil
	}
	var lines []string
	var spans []imageSpan
	for _, l := range text {
		tokens := imageToken.FindAllStringSubmatch(l, -1)
		if tokens == nil {
			lines = append(lines, l)
			continue
		}
		plain := ansi.Strip(l)
		indent := len(plain) - len(strings.TrimLeft(plain, " "))
		alone := len(tokens) == 1 && strings.TrimSpace(plain) == tokens[0][0]
		at := len(lines)
		if !alone {
			lines = append(lines, "") // the line itself, once its markers are known
		}
		for _, t := range tokens {
			i, _ := strconv.Atoi(t[1])
			if i >= len(refs) {
				continue
			}
			span := imageSpan{imageRef: refs[i], line: len(lines), x: indent, maxCols: max(1, width-indent), maxPicRows: picRows}
			pic, w, ok := images.draw(span.url, span.maxCols, picRows)
			for _, row := range pic {
				lines = append(lines, strings.Repeat(" ", indent)+row)
			}
			span.rows, span.width = len(pic), w
			marker := images.marker(span.imageRef)
			switch {
			case alone && !ok:
				lines = append(lines, ansi.Truncate(strings.Repeat(" ", indent)+marker, width, "…"))
				span.rows, span.width = 1, ansi.StringWidth(marker)
			case !alone:
				before, after, _ := strings.Cut(l, t[0])
				if !ok {
					span.line, span.x = at, ansi.StringWidth(before)
					span.rows, span.width = 1, ansi.StringWidth(marker)
				}
				l = before + marker + after
			}
			spans = append(spans, span)
		}
		if !alone {
			lines[at] = ansi.Truncate(l, width, "…")
		}
	}
	return lines, spans
}

// marker stands for an image in text.
func (s *imageStore) marker(r imageRef) string {
	note := ""
	if s.enabled() {
		if p := s.pics[r.url]; p != nil {
			switch p.state {
			case imageLoading:
				note = ", loading…"
			case imageFailed:
				note = ", failed: " + p.err.Error()
			case imageIdle, imageReady:
			}
		}
	}
	return styleCyan.Render("[image: " + r.name + note + "]")
}
