package termprobe

import "testing"

func TestParseColumn(t *testing.T) {
	for in, want := range map[string]int{
		"\x1b[12;6R":       5,
		"j\x1b[3;11R":      10, // a key typed before the reply
		"\x1b[1;1R":        0,
		"\x1b[1;2R\x1b[1;": -1, // cut short: the last report is incomplete
	} {
		got, ok := parseColumn([]byte(in))
		if want < 0 {
			if ok {
				t.Errorf("%q: want no column, got %d", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("%q: got %d %v, want %d", in, got, ok, want)
		}
	}
}

func TestParseGraphics(t *testing.T) {
	for in, want := range map[string][2]int{
		"\x1b_Gi=31;OK\x1b\\\x1b[6;16;8t\x1b[?62;22c": {8, 16},
		"\x1b_Gi=31;OK\x1b\\\x1b[?62;22c":             {8, 16}, // no cell size
		"\x1b_Gi=31;OK\x1b\\\x1b[6;40;20t\x1b[?62c":   {20, 40},
		"\x1b[6;16;8t\x1b[?62;22c":                    {0, 0}, // no pictures
	} {
		w, h, ok := parseGraphics([]byte(in))
		if ok != (want[0] > 0) || w != want[0] || h != want[1] {
			t.Errorf("%q: got %d %d %v, want %v", in, w, h, ok, want)
		}
	}
}
