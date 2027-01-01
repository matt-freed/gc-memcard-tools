package main

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func TestHalfBlocks(t *testing.T) {
	red, blue := color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 255}
	img := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	// Columns: both pixels (twice), top only, bottom only, faint (not drawn).
	for x := range 2 {
		img.SetNRGBA(x, 0, red)
		img.SetNRGBA(x, 1, blue)
	}
	img.SetNRGBA(2, 0, red)
	img.SetNRGBA(3, 1, blue)
	img.SetNRGBA(4, 0, color.NRGBA{255, 0, 0, 127})
	img.SetNRGBA(0, 2, blue) // an odd last row

	want := []string{
		"\x1b[38;2;255;0;0m\x1b[48;2;0;0;255m▀▀" +
			"\x1b[0m\x1b[38;2;255;0;0m▀" +
			"\x1b[0m\x1b[38;2;0;0;255m▄" +
			"\x1b[0m ",
		"\x1b[0m\x1b[38;2;0;0;255m▀\x1b[0m    ",
	}
	if got := halfBlocks(img); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestPrintPictures(t *testing.T) {
	// pic makes a picture of one color, so that it can be told from others.
	pic := func(w int, shade uint8) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, w, 32))
		for i := range img.Pix {
			img.Pix[i] = 255
			if i%4 == 0 {
				img.Pix[i] = shade
			}
		}
		return img
	}
	m := &gcmem.Images{Banner: pic(96, 0)}
	for _, shade := range []uint8{1, 2, 2, 3, 1} { // three different frames
		m.Icon = append(m.Icon, gcmem.IconFrame{Image: pic(32, shade)})
	}
	old := stdout
	defer func() { stdout = old }()
	escapes := regexp.MustCompile("\x1b\\[[0-9;]*m")
	for _, tt := range []struct {
		width int
		want  []int // the width of each row of pictures
	}{
		{0, []int{96, 32, 32, 32}},
		{198, []int{96, 100}},
		{100, []int{96, 100}},
		{99, []int{96, 66, 32}},
		{96, []int{96, 66, 32}},
		{90, []int{90, 66, 32}},
		{20, []int{20, 20, 20, 20}},
	} {
		var b bytes.Buffer
		stdout = bufio.NewWriter(&b)
		printPictures(m, tt.width)
		stdout.Flush()
		var got []int
		for i, line := range strings.Split(escapes.ReplaceAllString(b.String(), ""), "\n") {
			if i%17 == 1 { // after a blank line, 16 lines of pictures
				got = append(got, utf8.RuneCountInString(line))
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("width %d: got rows %v, want %v", tt.width, got, tt.want)
		}
	}
}
