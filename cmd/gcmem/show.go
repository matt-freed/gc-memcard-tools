package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func newShowImagesCmd() *cobra.Command {
	var play bool
	cmd := &cobra.Command{
		Use:   "show-images [-a] CARD SLOT\n  gcmem show-images [-a] GCIFILE",
		Short: "Show a save's banner and icon in the terminal",
		Long: "Show the title, description, banner and icon of a save in the terminal, from SLOT\n" +
			"of a memory card image or from a GCI file. An animated icon is shown as a still\n" +
			"picture of each frame, without repeats.\n\n" +
			"With --animate, play an animated icon at the console's speed until a key is\n" +
			"pressed. If the output isn't a terminal, its frames are shown as usual.\n\n" +
			"This needs a terminal with 24-bit color. The banner is 96 columns wide and each\n" +
			"icon frame below it 32. A picture that is wider than the terminal is cut off, with\n" +
			"a warning.\n\n" +
			"Pixels that are more than half transparent are not drawn, and other pixels are\n" +
			"drawn as opaque. Use export-images for exact pictures.",
		Args: args(cobra.RangeArgs(1, 2)),
		RunE: func(cmd *cobra.Command, a []string) error {
			g, sjis, err := loadSave(a)
			if err != nil {
				return err
			}
			m, err := g.Images()
			if err != nil {
				return fmt.Errorf("could not show pictures: %w", err)
			}
			title, detail := g.Entry.Comments(g.Data, sjis)
			if title == "" {
				title = g.Entry.Filename(sjis)
			}
			fmt.Fprintln(stdout, title)
			if detail != "" {
				fmt.Fprintln(stdout, detail)
			}
			if m.Banner == nil && len(m.Icon) == 0 {
				fmt.Fprintln(stdout, "(no pictures)")
				return nil
			}
			width, height, err := term.GetSize(int(os.Stdout.Fd()))
			if err != nil {
				width, height = 0, 0 // not a terminal
			}
			if play && canAnimate(m, height) {
				return animate(cmd.Context(), m, width)
			}
			printPictures(m, width)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&play, "animate", "a", false, "play an animated icon until a key is pressed")
	return cmd
}

// loadSave reads the save that the arguments CARD SLOT or GCIFILE stand for,
// and says whether its text is Shift JIS.
func loadSave(a []string) (g *gcmem.GCI, shiftJIS bool, err error) {
	b, err := os.ReadFile(a[0])
	if err != nil {
		return nil, false, err
	}
	c, err := gcmem.Decode(b)
	if err != nil {
		g, err := gcmem.ParseGCI(b)
		if err != nil {
			return nil, false, fmt.Errorf("could not read '%s' as a memory card or GCI file: %w", a[0], err)
		}
		if len(a) > 1 {
			return nil, false, usagef("'%s' is a GCI file, so it has no slots", a[0])
		}
		return g, g.ShiftJIS(), nil
	}
	if len(a) < 2 {
		return nil, false, usagef("'%s' is a memory card, so give a SLOT", a[0])
	}
	slot, err := parseSlot(a[1])
	if err != nil {
		return nil, false, err
	}
	warnProblems(c)
	if _, err := saveAt(c, slot); err != nil {
		return nil, false, err
	}
	if g, err = c.Export(slot); err != nil {
		return nil, false, fmt.Errorf("could not read slot %d: %w", slot, err)
	}
	return g, c.ShiftJIS(), nil
}

// printPictures prints the banner, and below it the icon's frames, for a
// terminal that is width columns wide, or 0 if that isn't known. The frames fill
// as many rows as they need. Pictures that are wider than the terminal lose
// their right side.
func printPictures(m *gcmem.Images, width int) {
	var banner []*image.NRGBA
	if m.Banner != nil {
		banner = append(banner, m.Banner)
	}
	for _, p := range []struct {
		what string
		pics []*image.NRGBA
	}{{"banner", banner}, {"icon", distinctFrames(m)}} {
		if len(p.pics) == 0 {
			continue
		}
		w := p.pics[0].Bounds().Dx()
		if width > 0 && w > width {
			warnf("the %s is cut off: it needs %d columns, and the terminal has %d", p.what, w, width)
			for i, img := range p.pics {
				p.pics[i] = cropWidth(img, width)
			}
		}
		perRow := max(1, (width+pictureGap)/(w+pictureGap))
		for row := range slices.Chunk(p.pics, perRow) {
			printRow(row)
		}
	}
}

// distinctFrames returns the icon's pictures in order. Frames can repeat, to
// show a picture for longer; each picture is returned once.
func distinctFrames(m *gcmem.Images) []*image.NRGBA {
	var out []*image.NRGBA
	for _, f := range m.Icon {
		same := func(img *image.NRGBA) bool { return bytes.Equal(img.Pix, f.Image.Pix) }
		if !slices.ContainsFunc(out, same) {
			out = append(out, f.Image)
		}
	}
	return out
}

// cropWidth cuts off the right side of img if it is wider than width.
func cropWidth(img *image.NRGBA, width int) *image.NRGBA {
	r := img.Bounds()
	r.Max.X = min(r.Max.X, r.Min.X+width)
	return img.SubImage(r).(*image.NRGBA)
}

const pictureGap = 2 // columns between pictures on a row

// printRow prints a blank line, then pictures of the same height side by side.
func printRow(pics []*image.NRGBA) {
	var rows []string
	for i, img := range pics {
		for y, line := range halfBlocks(img) {
			if i == 0 {
				rows = append(rows, line)
			} else {
				rows[y] += strings.Repeat(" ", pictureGap) + line
			}
		}
	}
	fmt.Fprintf(stdout, "\n%s\n", strings.Join(rows, "\n"))
}

// halfBlocks draws img as lines of text in 24-bit color. Each character stands
// for two pixels, one above the other. Transparent pixels show the terminal's
// background.
func halfBlocks(img *image.NRGBA) []string {
	const reset = "\x1b[0m"
	sgr := func(ground int, c color.NRGBA) string {
		return fmt.Sprintf("\x1b[%d;2;%d;%d;%dm", ground, c.R, c.G, c.B)
	}
	const fg, bg = 38, 48
	opaque := func(c color.NRGBA) bool { return c.A >= 128 }

	var lines []string
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		var line strings.Builder
		style := reset
		for x := b.Min.X; x < b.Max.X; x++ {
			// Below an odd last row, NRGBAAt gives a transparent pixel.
			top, bottom := img.NRGBAAt(x, y), img.NRGBAAt(x, y+1)
			want, char := reset, " "
			switch {
			case opaque(top) && opaque(bottom):
				want, char = sgr(fg, top)+sgr(bg, bottom), "▀"
			case opaque(top):
				want, char = reset+sgr(fg, top), "▀"
			case opaque(bottom):
				want, char = reset+sgr(fg, bottom), "▄"
			}
			if want != style {
				line.WriteString(want)
				style = want
			}
			line.WriteString(char)
		}
		if style != reset {
			line.WriteString(reset)
		}
		lines = append(lines, line.String())
	}
	return lines
}
