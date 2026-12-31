// Package termprobe asks the terminal what it can do: how wide it draws
// some text, and whether it draws pictures. It prints a question, reads the
// answer from stdin, and erases the line again.
package termprobe

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"time"

	"golang.org/x/term"
)

// Width reports how many columns the terminal drew s in, by asking where
// the cursor went (a cursor position report). Fonts and East Asian width
// settings decide whether symbols like ● take one column or two, and only
// the terminal knows. ok is false when stdin or stdout isn't a terminal or
// the terminal didn't answer in time.
func Width(s string, timeout time.Duration) (width int, ok bool) {
	reply, ok := ask("\r"+s+"\x1b[6n", timeout, func(b []byte) bool { return bytes.Contains(b, []byte("R")) })
	if !ok {
		return 0, false
	}
	return parseColumn(reply)
}

// Graphics reports whether the terminal draws pictures by the Kitty
// graphics protocol, and the size of a character cell in pixels.
func Graphics(timeout time.Duration) (cellW, cellH int, ok bool) {
	// Every terminal answers the last question (device attributes), so one
	// that ignores the others doesn't run out the clock.
	reply, ok := ask("\r\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\\x1b[16t\x1b[c", timeout, attributes.Match)
	if !ok {
		return 0, 0, false
	}
	return parseGraphics(reply)
}

var (
	attributes = regexp.MustCompile(`\x1b\[\?[0-9;]*c`)
	cellSize   = regexp.MustCompile(`\x1b\[6;(\d+);(\d+)t`)
)

func parseGraphics(b []byte) (cellW, cellH int, ok bool) {
	if !bytes.Contains(b, []byte("\x1b_Gi=31;OK")) {
		return 0, 0, false
	}
	if m := cellSize.FindSubmatch(b); m != nil {
		cellH, _ = strconv.Atoi(string(m[1]))
		cellW, _ = strconv.Atoi(string(m[2]))
	}
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 8, 16 // draws pictures but won't say: a usual shape
	}
	return cellW, cellH, true
}

// ask prints question and reads until done says the answer is whole.
func ask(question string, timeout time.Duration, done func([]byte) bool) ([]byte, bool) {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return nil, false
	}
	state, err := term.MakeRaw(in)
	if err != nil {
		return nil, false
	}
	defer func() { _ = term.Restore(in, state) }()
	restoreOut := enableVT(os.Stdout)
	defer restoreOut()

	fmt.Fprint(os.Stdout, question)
	defer fmt.Fprint(os.Stdout, "\r\x1b[2K") // leave no trace

	var reply []byte
	buf := make([]byte, 256)
	deadline := time.Now().Add(timeout)
	for !done(reply) {
		left := time.Until(deadline)
		if left <= 0 || !readable(os.Stdin, left) {
			return nil, false
		}
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return nil, false
		}
		reply = append(reply, buf[:n]...)
	}
	return reply, true
}

// parseColumn reads the column from the last "ESC [ row ; col R" in b; the
// cursor started in column 1, so the text took col-1 columns.
func parseColumn(b []byte) (int, bool) {
	i := bytes.LastIndex(b, []byte("\x1b["))
	if i < 0 {
		return 0, false
	}
	var row, col int
	if _, err := fmt.Sscanf(string(b[i:]), "\x1b[%d;%dR", &row, &col); err != nil || col < 1 {
		return 0, false
	}
	return col - 1, true
}
