package gcmem

import (
	"bytes"
	"image/color"
	"image/gif"
	"testing"
)

var (
	red  = color.NRGBA{255, 0, 0, 255}
	lime = color.NRGBA{0, 255, 0, 255}
	blue = color.NRGBA{0, 0, 255, 255}
	none = color.NRGBA{}
)

func TestRGB5A3(t *testing.T) {
	for v, want := range map[int]color.NRGBA{
		0xFFFF: {255, 255, 255, 255},
		0x8000: {0, 0, 0, 255},
		0xFC00: red,
		0x7F00: red,
		0x0F80: {255, 136, 0, 0},
		0x300F: {0, 0, 255, 109},
		0x8210: {0, 131, 131, 255},
	} {
		if got := rgb5a3(v); got != want {
			t.Errorf("%04x: got %v, want %v", v, got, want)
		}
	}
}

// imageGCI makes a save with every kind of icon frame: shared palette (red),
// no picture, RGB5A3 (lime) and own palette (blue), then one with no picture
// and none after it. Each frame's first pixel is opaque and the rest are not,
// except that pixel (8, 0) of the first is lime, to check the tiling.
func imageGCI(pingPong bool) *GCI {
	g := testGCI("pics", 2)
	const start = 0x40
	b := g.Data[start:]
	clear(b)
	at := bannerWidth*bannerHeight + paletteSize
	b[bannerWidth*4] = 1 // the first pixel of the second row of tiles
	put16(b, bannerWidth*bannerHeight+2, 0xFC00)

	b[at], b[at+32] = 1, 2 // (0, 0), and the second tile
	at += 32 * 32
	put16(b, at, 0x83E0)
	at += 32 * 32 * 2
	b[at] = 255
	put16(b, at+32*32+255*2, 0x801F)
	at += 32*32 + paletteSize
	put16(b, at+2, 0xFC00) // the shared palette comes last
	put16(b, at+4, 0x83E0)

	g.Entry[7] = 1
	if pingPong {
		g.Entry[7] |= 4
	}
	put32(g.Entry[:], entryImage, start)
	put16(g.Entry[:], 0x30, 1|0<<2|2<<4|3<<6|0<<8)
	put16(g.Entry[:], 0x32, 1|2<<2|3<<4|1<<6|1<<8)
	return g
}

func TestImages(t *testing.T) {
	m, err := imageGCI(false).Images()
	if err != nil {
		t.Fatal(err)
	}
	if b := m.Banner.Bounds(); b.Dx() != 96 || b.Dy() != 32 {
		t.Errorf("banner is %v", b)
	}
	if a, b := m.Banner.NRGBAAt(0, 4), m.Banner.NRGBAAt(4, 0); a != red || b != none {
		t.Errorf("banner pixels %v, %v", a, b)
	}
	if len(m.Icon) != 5 {
		t.Fatalf("%d frames", len(m.Icon))
	}
	for i, want := range []struct {
		c     color.NRGBA
		ticks int
	}{{red, 4}, {lime, 8}, {lime, 12}, {blue, 4}, {none, 4}} { // the second borrows the third's picture
		f := m.Icon[i]
		if got := f.Image.NRGBAAt(0, 0); got != want.c || f.Ticks != want.ticks {
			t.Errorf("frame %d: %v for %d ticks", i, got, f.Ticks)
		}
	}
	if got := m.Icon[0].Image.NRGBAAt(8, 0); got != lime {
		t.Errorf("tiling: (8, 0) is %v", got)
	}
}

func TestImagesMissingOrBad(t *testing.T) {
	g := testGCI("none", 1)
	if m, err := g.Images(); err != nil || m.Banner != nil || len(m.Icon) != 0 {
		t.Errorf("no pictures: %v, %v", m, err)
	}
	g = imageGCI(false)
	put16(g.Entry[:], 0x30, 2<<2) // the first frame has no format, so there is no icon
	if m, err := g.Images(); err != nil || m.Banner == nil || len(m.Icon) != 0 {
		t.Errorf("banner only: %v", err)
	}
	for _, off := range []uint32{2 * BlockSize, 2*BlockSize - 100, 0xFFFFFFFE} {
		g := imageGCI(false)
		put32(g.Entry[:], entryImage, off)
		if _, err := g.Images(); err != ErrBadImages {
			t.Errorf("offset %#x: %v", off, err)
		}
	}
}

func TestIconGIF(t *testing.T) {
	for _, pingPong := range []bool{false, true} {
		m, err := imageGCI(pingPong).Images()
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := m.WriteIconGIF(&b); err != nil {
			t.Fatal(err)
		}
		g, err := gif.DecodeAll(&b)
		if err != nil {
			t.Fatal(err)
		}
		want := []color.NRGBA{red, lime, lime, blue, none}
		delays := []int{7, 13, 20, 7, 7}
		if pingPong {
			want = append(want, blue, lime, lime)
			delays = append(delays, 7, 20, 13)
		}
		if len(g.Image) != len(want) || g.LoopCount != 0 {
			t.Fatalf("%d frames, loop count %d", len(g.Image), g.LoopCount)
		}
		for i, f := range g.Image {
			if got := color.NRGBAModel.Convert(f.At(0, 0)); got != want[i] || g.Delay[i] != delays[i] {
				t.Errorf("ping-pong %v, frame %d: %v for %d", pingPong, i, got, g.Delay[i])
			}
			if _, _, _, a := f.At(1, 0).RGBA(); a != 0 {
				t.Errorf("frame %d: transparent pixel lost", i)
			}
		}
	}
}

// An RGB5A3 frame can have more colors than a GIF palette.
func TestManyColors(t *testing.T) {
	pix := make([]byte, iconSize*iconSize*2)
	for i := range iconSize * iconSize {
		put16(pix, i*2, 0x8000|i*31)
	}
	img := decodeRGB5A3(pix, iconSize, iconSize)
	p := toPaletted(img)
	if len(p.Palette) != 256 {
		t.Errorf("%d palette entries", len(p.Palette))
	}
	for y := range iconSize {
		for x := range iconSize {
			a, b := img.NRGBAAt(x, y), color.NRGBAModel.Convert(p.At(x, y)).(color.NRGBA)
			for _, d := range []int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B)} {
				if d > 40 || d < -40 || b.A != 255 {
					t.Fatalf("(%d, %d): %v became %v", x, y, a, b)
				}
			}
		}
	}
}
