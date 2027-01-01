package gcmem

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io"
	"slices"
	"strings"
)

// Sizes of the pictures in a save, in pixels.
const (
	bannerWidth  = 96
	bannerHeight = 32
	iconSize     = 32
)

// How a picture's pixels are stored. Icon frames use all of these values;
// banners use only the first three.
const (
	pixNone      = 0
	pixCI8Shared = 1 // for a banner, the palette is its own
	pixRGB5A3    = 2
	pixCI8       = 3
)

const paletteSize = 256 * 2

// ErrBadImages means that a save's pictures are said to lie outside its data.
var ErrBadImages = errors.New("the pictures run past the end of the save data")

// Images are the pictures that the console shows for a save.
type Images struct {
	Banner *image.NRGBA // nil if there is none
	Icon   []IconFrame  // empty if there is none
	// PingPong is set if the icon plays forward and then backward, rather than
	// starting again from the first frame.
	PingPong bool
}

// IconFrame is one step of a save's icon.
type IconFrame struct {
	Image *image.NRGBA
	Ticks int // how long it is shown, in video frames (60 a second)
}

// imageLayout says where a save's pictures are, as offsets from the first.
type imageLayout struct {
	banner  int // pixel format
	frames  []frameLayout
	palette int // offset of the palette that frames share
	size    int
}

type frameLayout struct{ format, speed, offset int }

func (e *Entry) imageLayout() imageLayout {
	var l imageLayout
	switch f := int(e[7] & 3); f {
	case pixCI8Shared:
		l.banner = f
		l.size = bannerWidth*bannerHeight + paletteSize
	case pixRGB5A3:
		l.banner = f
		l.size = bannerWidth * bannerHeight * 2
	}
	formats, speeds := be16(e[:], 0x30), be16(e[:], 0x32)
	if formats&3 == pixNone { // without a first frame there is no icon
		return l
	}
	shared := false
	for ; speeds&3 != 0; formats, speeds = formats>>2, speeds>>2 {
		f := frameLayout{formats & 3, speeds & 3, l.size}
		switch f.format {
		case pixCI8Shared:
			l.size += iconSize * iconSize
			shared = true
		case pixRGB5A3:
			l.size += iconSize * iconSize * 2
		case pixCI8:
			l.size += iconSize*iconSize + paletteSize
		}
		l.frames = append(l.frames, f)
	}
	if shared {
		l.palette = l.size
		l.size += paletteSize
	}
	return l
}

func (l imageLayout) String() string {
	var parts []string
	if l.banner != pixNone {
		parts = append(parts, "banner")
	}
	icons := 0
	for _, f := range l.frames {
		if f.format != pixNone {
			icons++
		}
	}
	switch {
	case icons == 1:
		parts = append(parts, "1 icon frame")
	case icons > 1:
		parts = append(parts, fmt.Sprintf("%d icon frames", icons))
	}
	if len(parts) == 0 {
		return "no pictures"
	}
	return fmt.Sprintf("%s (%d bytes)", strings.Join(parts, " and "), l.size)
}

// Images decodes the save's banner and icon. A save without pictures gives an
// empty result.
func (g *GCI) Images() (*Images, error) {
	l := g.Entry.imageLayout()
	out := &Images{PingPong: g.Entry[7]&4 != 0}
	start := int64(be32(g.Entry[:], entryImage))
	if start == 0xFFFFFFFF || l.size == 0 {
		return out, nil
	}
	if start+int64(l.size) > int64(len(g.Data)) {
		return nil, ErrBadImages
	}
	b := g.Data[start : start+int64(l.size)]

	switch l.banner {
	case pixCI8Shared:
		out.Banner = decodeCI8(b, b[bannerWidth*bannerHeight:], bannerWidth, bannerHeight)
	case pixRGB5A3:
		out.Banner = decodeRGB5A3(b, bannerWidth, bannerHeight)
	}

	for i, f := range l.frames {
		// A frame without a picture shows the next one that there is, or
		// nothing.
		img := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
		if j := slices.IndexFunc(l.frames[i:], func(f frameLayout) bool { return f.format != pixNone }); j >= 0 {
			src := l.frames[i+j]
			pix := b[src.offset:]
			switch src.format {
			case pixCI8Shared:
				img = decodeCI8(pix, b[l.palette:], iconSize, iconSize)
			case pixRGB5A3:
				img = decodeRGB5A3(pix, iconSize, iconSize)
			case pixCI8:
				img = decodeCI8(pix, pix[iconSize*iconSize:], iconSize, iconSize)
			}
		}
		out.Icon = append(out.Icon, IconFrame{img, f.speed * 4})
	}
	return out, nil
}

// untile calls set for each pixel, with its position in the stored data.
// Pictures are stored as tiles of 4 rows, each tile in full before the next.
func untile(width, height, tileWidth int, set func(x, y, i int)) {
	i := 0
	for ty := 0; ty < height; ty += 4 {
		for tx := 0; tx < width; tx += tileWidth {
			for y := range 4 {
				for x := range tileWidth {
					set(tx+x, ty+y, i)
					i++
				}
			}
		}
	}
}

func decodeCI8(pix, palette []byte, width, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	untile(width, height, 8, func(x, y, i int) {
		img.SetNRGBA(x, y, rgb5a3(be16(palette, int(pix[i])*2)))
	})
	return img
}

func decodeRGB5A3(pix []byte, width, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	untile(width, height, 4, func(x, y, i int) {
		img.SetNRGBA(x, y, rgb5a3(be16(pix, i*2)))
	})
	return img
}

// rgb5a3 converts a color that is either opaque with 5 bits a component, or
// has 4 bits a component and 3 of alpha.
func rgb5a3(v int) color.NRGBA {
	scale := func(shift, bits int) uint8 {
		m := 1<<bits - 1
		return uint8(v >> shift & m * 255 / m)
	}
	if v&0x8000 != 0 {
		return color.NRGBA{scale(10, 5), scale(5, 5), scale(0, 5), 255}
	}
	return color.NRGBA{scale(8, 4), scale(4, 4), scale(0, 4), scale(12, 3)}
}

// Playback returns the icon's frames in the order that they play before
// starting over, with those that play backward too.
func (m *Images) Playback() []IconFrame {
	order := slices.Clone(m.Icon)
	if m.PingPong {
		for i := len(m.Icon) - 2; i > 0; i-- {
			order = append(order, m.Icon[i])
		}
	}
	return order
}

// WriteIconGIF writes the icon as an animation that repeats forever. GIF has no
// partial transparency, so each pixel becomes either opaque or transparent, and
// a frame with more than 255 colors is reduced to that many.
func (m *Images) WriteIconGIF(w io.Writer) error {
	if len(m.Icon) == 0 {
		return errors.New("the save has no icon")
	}
	g := &gif.GIF{Config: image.Config{Width: iconSize, Height: iconSize}}
	for _, f := range m.Playback() {
		g.Image = append(g.Image, toPaletted(f.Image))
		g.Delay = append(g.Delay, (f.Ticks*100+30)/60) // in 1/100 s
		g.Disposal = append(g.Disposal, gif.DisposalBackground)
	}
	return gif.EncodeAll(w, g)
}

// toPaletted converts img to a palette whose entry 0 is transparent.
func toPaletted(img *image.NRGBA) *image.Paletted {
	const maxColors = 255
	opaque := func(c color.NRGBA) bool { return c.A >= 128 }
	seen := map[color.NRGBA]bool{}
	var colors []color.NRGBA // in order of appearance, so the output is stable
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.NRGBAAt(x, y)
			if !opaque(c) {
				continue
			}
			c.A = 255
			if !seen[c] {
				seen[c] = true
				colors = append(colors, c)
			}
		}
	}

	index := map[color.NRGBA]uint8{}
	pal := color.Palette{color.NRGBA{}}
	for _, box := range splitColors(colors, maxColors) {
		var r, g, b int
		for _, c := range box {
			r, g, b = r+int(c.R), g+int(c.G), b+int(c.B)
			index[c] = uint8(len(pal))
		}
		n := len(box)
		pal = append(pal, color.NRGBA{uint8((r + n/2) / n), uint8((g + n/2) / n), uint8((b + n/2) / n), 255})
	}

	out := image.NewPaletted(b, pal)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if c := img.NRGBAAt(x, y); opaque(c) {
				c.A = 255
				out.SetColorIndex(x, y, index[c])
			}
		}
	}
	return out
}

// splitColors sorts colors into at most n groups of similar ones, by
// repeatedly halving the group with the widest range (a median cut). With n
// colors or fewer, each gets a group of its own.
func splitColors(colors []color.NRGBA, n int) [][]color.NRGBA {
	if len(colors) == 0 {
		return nil
	}
	component := func(c color.NRGBA, i int) int { return int([3]uint8{c.R, c.G, c.B}[i]) }
	// widest returns the component of a group that varies most, and by how much.
	widest := func(box []color.NRGBA) (comp, spread int) {
		spread = -1
		for i := range 3 {
			lo, hi := 255, 0
			for _, c := range box {
				lo, hi = min(lo, component(c, i)), max(hi, component(c, i))
			}
			if hi-lo > spread {
				comp, spread = i, hi-lo
			}
		}
		return comp, spread
	}
	boxes := [][]color.NRGBA{colors}
	for len(boxes) < n {
		best, comp, spread := -1, 0, 0
		for i, box := range boxes {
			if c, s := widest(box); s > spread {
				best, comp, spread = i, c, s
			}
		}
		if best < 0 {
			break // every group is a single color
		}
		box := boxes[best]
		slices.SortStableFunc(box, func(a, b color.NRGBA) int { return component(a, comp) - component(b, comp) })
		boxes[best] = box[:len(box)/2]
		boxes = append(boxes, box[len(box)/2:])
	}
	return boxes
}
