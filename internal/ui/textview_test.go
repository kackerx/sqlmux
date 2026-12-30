package ui

import (
	"image/color"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestTextViewWrap(t *testing.T) {
	v := TextView{Text: "A界B\n  e\u0301F"}
	for i := range len(v.Text) {
		v.Colors = append(v.Colors, color.Gray{Y: uint8(i)})
	}
	got := v.Wrap(3)
	if got.Text != "A界\nB\n  e\u0301\nF" || len(got.Colors) != len(got.Text) {
		t.Fatalf("wrapped %q with %d colors", got.Text, len(got.Colors))
	}
	at := 0
	for i, c := range got.Colors {
		if c == nil && got.Text[i] == '\n' {
			continue
		}
		if c != v.Colors[at] {
			t.Fatalf("byte %d: color %v, want %v", i, c, v.Colors[at])
		}
		at++
	}
	if plain := (TextView{Text: "abcdef"}).Wrap(3); plain.Text != "abc\ndef" || plain.Colors != nil {
		t.Errorf("plain: %+v", plain)
	}
}

// The hints of a text box have a row of their own only where a row of text is
// left: a box of three rows shows its one row of text, none of them (F12.8).
func TestTextBoxHintsNeedARowOfText(t *testing.T) {
	b := TextBox{Hints: []Hint{{Key: "esc", Label: "close"}}}
	for _, c := range []struct {
		rows, text int
		hints      bool
	}{{3, 1, false}, {4, 1, true}, {5, 2, true}} {
		box := uv.Rect(0, 0, 30, c.rows)
		f := NewFrame(30, 6, TokyonightStorm)
		b.Frame(f, box)
		if got := b.Inner(box).Dy(); got != c.text || strings.Contains(f.String(), "esc close") != c.hints {
			t.Errorf("%d rows: %d for the text, hints shown %v:\n%s", c.rows, got, strings.Contains(f.String(), "esc close"), f.String())
		}
	}
}
