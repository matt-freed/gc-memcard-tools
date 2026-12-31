package gcmem

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func newCard(t *testing.T, blocks int) *Card {
	t.Helper()
	c, err := New(blocks, false, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// testGCI makes a save of n blocks with distinctive contents.
func testGCI(name string, n int) *GCI {
	g := &GCI{Data: make([]byte, n*BlockSize)}
	rand.New(rand.NewSource(int64(len(name)*1000 + n))).Read(g.Data)
	copy(g.Entry[:], "GTSE01\xff\x00")
	copy(g.Entry[entryFilename:entryModified], name)
	copy(g.Data, name)
	put32(g.Entry[:], entryImage, 0xFFFFFFFF)
	put16(g.Entry[:], entryBlockCount, n)
	put16(g.Entry[:], 0x3A, 0xFFFF)
	put32(g.Entry[:], entryComments, 0xFFFFFFFF)
	return g
}

func insert(t *testing.T, c *Card, g *GCI, slot int) int {
	t.Helper()
	used, _, err := c.Insert(g, slot)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	checkClean(t, c)
	return used
}

func checkClean(t *testing.T, c *Card) {
	t.Helper()
	if r := c.Check(); len(r.Errors)+len(r.Warnings) > 0 {
		t.Fatalf("card has problems: %q %q", r.Errors, r.Warnings)
	}
}

func slots(t *testing.T, c *Card) []int {
	t.Helper()
	saves, err := c.Saves()
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, s := range saves {
		out = append(out, s.Slot)
	}
	return out
}

// checkSame checks that slot holds g, ignoring the first block number, which
// depends on the card.
func checkSame(t *testing.T, c *Card, slot int, g *GCI) {
	t.Helper()
	got, err := c.Export(slot)
	if err != nil {
		t.Fatal(err)
	}
	a, b := got.Bytes(), g.Bytes()
	put16(a, entryFirstBlock, 0)
	put16(b, entryFirstBlock, 0)
	if !bytes.Equal(a, b) {
		t.Fatalf("slot %d doesn't hold the save that was inserted", slot)
	}
}

func TestFormat(t *testing.T) {
	for _, n := range UserBlockSizes {
		c := newCard(t, n)
		checkClean(t, c)
		if free, _ := c.FreeBlocks(); free != n || c.UserBlocks() != n {
			t.Errorf("size %d: %d free", n, free)
		}
		if _, err := Decode(c.Data); err != nil {
			t.Error(err)
		}
	}
	// Checksums given in memory-card-format.md, section 7.1.
	c := newCard(t, 251)
	if got := c.block(1)[dirSumOffset:]; !bytes.Equal(got, []byte{0xF0, 0x03, 0, 0}) {
		t.Errorf("empty directory checksums % x", got)
	}
	if got := c.block(3)[:4]; !bytes.Equal(got, []byte{0x00, 0xFF, 0xEF, 0x03}) {
		t.Errorf("empty BAT checksums % x", got)
	}
	if _, err := New(100, false, time.Now()); err == nil {
		t.Error("bad size accepted")
	}
	if _, err := Decode(make([]byte, 0x80001)); err != ErrBadSize {
		t.Error("bad file size accepted")
	}
}

// TestFormatMatchesDolphin checks a new card against the values in one that
// Dolphin made at the same time.
func TestFormatMatchesDolphin(t *testing.T) {
	c, err := New(251, false, time.Date(2026, 12, 31, 8, 29, 57, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte{0xFF}, 256*BlockSize)
	set := func(off int, s string) {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		copy(want[off:], b)
	}
	set(0, "719d26eccb5b6b00edc89c67"+"0000000032c8cf05"+ // serial, format time
		"000000000000000000000000"+"000000100000") // bias, language, DTV; device, size, encoding
	set(0x1FC, "5a05a4fd")
	for i := range 2 {
		set((1+i)*BlockSize+0x1FFA, "0000f0030000")
		clear(want[(3+i)*BlockSize : (4+i)*BlockSize])
		set((3+i)*BlockSize, "00ffef03000000fb0004")
	}
	for i := range want {
		if c.Data[i] != want[i] {
			t.Fatalf("byte %#x is %02x, Dolphin has %02x", i, c.Data[i], want[i])
		}
	}
}

func TestInsertExportDelete(t *testing.T) {
	c := newCard(t, 59)
	a, b := testGCI("a", 3), testGCI("b", 5)
	insert(t, c, a, -1)
	if got := insert(t, c, b, 126); got != 126 {
		t.Fatalf("slot %d", got)
	}
	checkSame(t, c, 0, a)
	checkSame(t, c, 126, b)
	if free, _ := c.FreeBlocks(); free != 51 {
		t.Errorf("%d free", free)
	}
	if err := c.Delete(0); err != nil {
		t.Fatal(err)
	}
	checkClean(t, c)
	if got := slots(t, c); !slices.Equal(got, []int{126}) {
		t.Errorf("slots %v", got)
	}
	if err := c.Delete(0); !errors.Is(err, ErrSlotEmpty) {
		t.Errorf("deleting an empty slot: %v", err)
	}
}

func TestPreviousStateSurvives(t *testing.T) {
	c := newCard(t, 59)
	a := testGCI("a", 30)
	insert(t, c, a, -1)
	newer := testGCI("a", 20)
	insert(t, c, newer, -1)
	checkSame(t, c, 0, newer)
	// Without the copies just written, the card is as it was before.
	d, b := 1+c.ActiveDir(), 3+c.ActiveBAT()
	c.block(d)[0] ^= 1
	c.block(b)[100] ^= 1
	checkSame(t, c, 0, a)
	if err := c.Delete(0); !errors.As(err, new(*DamagedError)) {
		t.Errorf("edited a card with two damaged copies: %v", err)
	}
}

func TestReplaceNeedsOldBlocks(t *testing.T) {
	c := newCard(t, 59)
	insert(t, c, testGCI("a", 50), -1)
	g := testGCI("a", 55)
	insert(t, c, g, -1)
	checkSame(t, c, 0, g)
}

func TestInsertRefused(t *testing.T) {
	c := newCard(t, 59)
	insert(t, c, testGCI("a", 10), -1)
	insert(t, c, testGCI("b", 10), -1)
	before := bytes.Clone(c.Data)
	var dup *DuplicateError
	if _, _, err := c.Insert(testGCI("a", 1), 1); !errors.As(err, &dup) || dup.Slot != 0 {
		t.Errorf("duplicate: %v", err)
	}
	if _, _, err := c.Insert(testGCI("c", 40), -1); err != ErrNoSpace {
		t.Errorf("too big: %v", err)
	}
	if _, _, err := c.Insert(testGCI("a", 50), -1); err != ErrNoSpace {
		t.Errorf("replacement too big: %v", err)
	}
	if !bytes.Equal(before, c.Data) {
		t.Error("a refused insert changed the card")
	}
}

func TestFullDirectory(t *testing.T) {
	c := newCard(t, 251)
	for i := range NumSlots {
		insert(t, c, testGCI(string(rune('A'+i/26))+string(rune('a'+i%26)), 1), -1)
	}
	if _, _, err := c.Insert(testGCI("zz", 1), -1); err != ErrNoFreeSlot {
		t.Errorf("got %v", err)
	}
}

func TestMove(t *testing.T) {
	c := newCard(t, 59)
	a, b := testGCI("a", 2), testGCI("b", 3)
	insert(t, c, a, -1)
	insert(t, c, b, -1)
	for _, m := range [][2]int{{0, 1}, {1, 9}} {
		if err := c.Move(m[0], m[1]); err != nil {
			t.Fatal(err)
		}
		checkClean(t, c)
	}
	checkSame(t, c, 0, b)
	checkSame(t, c, 9, a)
	if err := c.Move(5, 6); !errors.Is(err, ErrSlotEmpty) {
		t.Errorf("moving an empty slot: %v", err)
	}
}

// fragmented returns a card where save d is split around save b.
func fragmented(t *testing.T) (*Card, *GCI, *GCI) {
	c := newCard(t, 59)
	insert(t, c, testGCI("a", 4), -1)
	b, d := testGCI("b", 4), testGCI("d", 45)
	insert(t, c, b, -1)
	insert(t, c, testGCI("c", 10), -1)
	for _, s := range []int{0, 2} {
		if err := c.Delete(s); err != nil {
			t.Fatal(err)
		}
	}
	insert(t, c, d, 8)
	checkSame(t, c, 8, d)
	if s, _ := c.Save(8); contiguousFrom(s.Blocks, s.Blocks[0]) {
		t.Fatal("test save isn't fragmented")
	}
	return c, b, d
}

func TestDefrag(t *testing.T) {
	c, b, d := fragmented(t)
	r, err := c.Defrag()
	if err != nil || !r.Changed {
		t.Fatal(r, err)
	}
	checkClean(t, c)
	if got := slots(t, c); !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("slots %v", got)
	}
	checkSame(t, c, 0, b)
	checkSame(t, c, 1, d)
	for _, x := range c.Data[(FirstBlock+49)*BlockSize:] {
		if x != 0xFF {
			t.Fatal("free block not erased")
		}
	}
	// Either copy of each structure must match the data that was moved.
	c2 := &Card{bytes.Clone(c.Data)}
	c2.block(1 + c2.ActiveDir())[0] ^= 1
	c2.block(3 + c2.ActiveBAT())[100] ^= 1
	checkSame(t, c2, 0, b)
	checkSame(t, c2, 1, d)

	if r, err := c.Defrag(); err != nil || r.Changed {
		t.Error("defragmenting twice changed the card", err)
	}
	empty := newCard(t, 59)
	if r, err := empty.Defrag(); err != nil || r.Changed {
		t.Error("defragmenting an empty card changed it", err)
	}
}

func TestCounterWraparound(t *testing.T) {
	atMax := func(c *Card) {
		setDir(c.block(1+c.ActiveDir()), 0x7FFF)
		setBAT(c.block(3+c.ActiveBAT()), 0x7FFF)
	}
	c0 := newCard(t, 59)
	insert(t, c0, testGCI("a", 2), 0)
	atMax(c0)
	if err := c0.Move(0, 5); err != nil {
		t.Fatal(err)
	}
	checkClean(t, c0)
	if got := slots(t, c0); !slices.Equal(got, []int{5}) {
		t.Errorf("after move: slots %v", got)
	}
	atMax(c0)
	if err := c0.Delete(5); err != nil {
		t.Fatal(err)
	}
	checkClean(t, c0)
	if free, _ := c0.FreeBlocks(); len(slots(t, c0)) != 0 || free != 59 {
		t.Errorf("after delete: slots %v, %d free", slots(t, c0), free)
	}

	// Defrag.
	c, b, _ := fragmented(t)
	atMax(c)
	if _, err := c.Defrag(); err != nil {
		t.Fatal(err)
	}
	checkClean(t, c)
	checkSame(t, c, 0, b)
}

func TestDamage(t *testing.T) {
	// One bad copy is recoverable, and an edit replaces it.
	c := newCard(t, 59)
	a := testGCI("a", 2)
	insert(t, c, a, -1)
	c.block(2 - c.ActiveDir())[10] ^= 1
	if r := c.Check(); len(r.Errors) != 0 || len(r.Warnings) != 1 {
		t.Errorf("one bad copy: %+v", r)
	}
	if err := c.Move(0, 1); err != nil {
		t.Fatal(err)
	}
	checkClean(t, c)

	damage := map[string]func(*Card){
		"header":     func(c *Card) { c.Data[0x26] = 0 },
		"size field": func(c *Card) { put16(c.Data, 0x22, 8); fixSum(c.Data[:0x1FC], c.Data[0x1FC:]) },
		"cyclic chain": func(c *Card) {
			i := c.ActiveBAT()
			put16(c.block(3+i), 6*2, 5)
			setBAT(c.block(3+i), 100)
		},
		"no BAT": func(c *Card) { c.block(3)[9] ^= 1; c.block(4)[9] ^= 1 },
		"no dir": func(c *Card) { c.block(1)[9] ^= 1; c.block(2)[9] ^= 1 },
	}
	for name, f := range damage {
		c := newCard(t, 59)
		insert(t, c, a, -1)
		f(c)
		before := bytes.Clone(c.Data)
		if err := c.Delete(0); !errors.As(err, new(*DamagedError)) {
			t.Errorf("%s: delete gave %v", name, err)
		}
		if _, _, err := c.Insert(testGCI("b", 1), -1); !errors.As(err, new(*DamagedError)) {
			t.Errorf("%s: insert gave %v", name, err)
		}
		if _, err := c.Defrag(); !errors.As(err, new(*DamagedError)) {
			t.Errorf("%s: defrag gave %v", name, err)
		}
		c.Sections() // must not panic
		c.SaveSections(0)
		if !bytes.Equal(before, c.Data) {
			t.Errorf("%s: card changed", name)
		}
	}
}

func TestRandomBytesDontPanic(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for range 20 {
		c := newCard(t, 59)
		rnd.Read(c.Data[:FirstBlock*BlockSize])
		for i := range 2 { // valid checksums over nonsense
			setDir(c.block(1+i), i)
			put16(c.block(3+i), batFree, c.countFree(c.block(3+i)))
			setBAT(c.block(3+i), i)
		}
		c.Check()
		c.Sections()
		for s := range NumSlots {
			c.SaveSections(s)
			if g, err := c.Export(s); err == nil {
				g.Entry.Comments(g.Data, true)
			}
		}
	}
}

func TestSectionsCoverCard(t *testing.T) {
	c, _, _ := fragmented(t)
	var fieldsCover func(off, size int, fs []Field)
	fieldsCover = func(off, size int, fs []Field) {
		if len(fs) == 0 {
			return
		}
		at := off
		for _, f := range fs {
			if f.Offset != at {
				t.Fatalf("field %q at %#x, expected %#x", f.Name, f.Offset, at)
			}
			fieldsCover(f.Offset, len(f.Data), f.Fields)
			at += len(f.Data)
		}
		if at != off+size {
			t.Fatalf("fields end at %#x, not %#x", at, off+size)
		}
	}
	at := 0
	for _, s := range c.Sections() {
		if s.Offset != at {
			t.Fatalf("section %q at %#x, expected %#x", s.Label, s.Offset, at)
		}
		fieldsCover(s.Offset, len(s.Data), s.Fields)
		at += len(s.Data)
	}
	if at != len(c.Data) {
		t.Fatalf("sections end at %#x", at)
	}
}

func TestParseGCI(t *testing.T) {
	good := testGCI("a", 2).Bytes()
	if _, err := ParseGCI(good); err != nil {
		t.Fatal(err)
	}
	wrongCount := bytes.Clone(good)
	put16(wrongCount, entryBlockCount, 3)
	empty := bytes.Clone(good)
	copy(empty, "\xff\xff\xff\xff")
	for name, b := range map[string][]byte{
		"truncated": good[:len(good)-1], "header only": good[:EntrySize], "nothing": nil,
		"wrong count": wrongCount, "empty entry": empty, "gcs": append([]byte("GCSAVE"), good...),
	} {
		if _, err := ParseGCI(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestIdentityAndNames(t *testing.T) {
	a, b := testGCI("save\x00junk", 1), testGCI("save", 1)
	if !a.Entry.SameSave(&b.Entry) {
		t.Error("bytes after the NUL should be ignored")
	}
	c := newCard(t, 59)
	insert(t, c, a, -1)
	checkSame(t, c, 0, &GCI{b.Entry, a.Data}) // the junk is zeroed

	long := testGCI("0123456789abcdef0123456789abcdef", 1)
	if got := long.Entry.Filename(false); len(got) != 32 {
		t.Errorf("32-byte name read as %q", got)
	}
	for in, want := range map[string]string{
		"super_mario_sunshine": "01-GTSE-super_mario_sunshine.gci",
		"a/b:c":                "01-GTSE-a__2f__b__3a__c.gci",
		"a__b":                 "01-GTSE-a__5f____5f__b.gci",
		"../x":                 "01-GTSE-..__2f__x.gci",
	} {
		g := testGCI(in, 1)
		if got := g.Entry.ExportName(false); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	e := testGCI("\x83\x5a\x81\x5b\x83\x75\x1b", 1).Entry
	if got := e.Filename(true); got != "セーブ." {
		t.Errorf("Shift JIS name read as %q", got)
	}
}

func TestOffsetFields(t *testing.T) {
	g := testGCI("a", 2)
	copy(g.Data[0x20:], "A title\x00")
	clear(g.Data[0x28:0x60])
	copy(g.Data[0x40:], "Some \x1b detail")
	g.Entry[7] = 1                    // CI8 banner: 3584 bytes
	put16(g.Entry[:], 0x30, 0b111001) // frames: shared CI8, RGB5A3, own-palette CI8
	put16(g.Entry[:], 0x32, 0b111111)
	put32(g.Entry[:], entryImage, 0x60)
	put32(g.Entry[:], entryComments, 0x20)

	value := func(fs []Field, name string) string {
		for _, f := range fs {
			if f.Name == name {
				return f.Value
			}
		}
		t.Fatalf("no field %q", name)
		return ""
	}
	const (
		text   = `0x20 in the save data: "A title", "Some . detail"`
		images = "0x60 in the save data: banner and 3 icon frames (8704 bytes)"
	)
	fs := GCIFields(g.Bytes(), false)
	if got := value(fs, "comments offset"); got != text {
		t.Errorf("comments: %s", got)
	}
	if got := value(fs, "image offset"); got != images {
		t.Errorf("images: %s", got)
	}

	// The same on a card, but only in the directory that is in use.
	c := newCard(t, 59)
	insert(t, c, g, -1)
	if err := c.Move(0, 1); err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Sections() {
		if s.Kind != SectionDir {
			continue
		}
		want := text
		if s.Old {
			want = "0x20 in the save data"
		}
		for _, f := range s.Fields {
			if len(f.Fields) > 0 {
				if got := value(f.Fields, "comments offset"); got != want {
					t.Errorf("%s: %s", s.Label, got)
				}
			}
		}
	}

	for _, off := range []uint32{2*BlockSize - 63, 0xFFFFFFFE} {
		put32(g.Entry[:], entryComments, off)
		if got := value(GCIFields(g.Bytes(), false), "comments offset"); !strings.Contains(got, "bad") {
			t.Errorf("offset %#x: %s", off, got)
		}
	}
}

func TestEqual(t *testing.T) {
	a, b := testGCI("a\x00junk", 2), testGCI("a\x00other", 2)
	b.Data = bytes.Clone(a.Data)
	put16(b.Entry[:], entryFirstBlock, 99)
	if !a.Equal(b) {
		t.Error("the first block and bytes after the name should be ignored")
	}
	b.Entry[entryCopies]++
	if a.Equal(b) {
		t.Error("different copy counters")
	}
	b.Entry[entryCopies]--
	b.Data[BlockSize]++
	if a.Equal(b) {
		t.Error("different data")
	}
}

func TestLockedSaves(t *testing.T) {
	check := []byte("123456789")
	if got := crc16(check); got != 0x906E { // the standard check value of CRC-16/X-25
		t.Errorf("crc16 = %04x", got)
	}
	// psoCRC, bit by bit.
	r := uint32(0xDEBB20E3)
	for _, b := range check {
		r ^= uint32(b)
		for range 8 {
			if r&1 != 0 {
				r = r>>1 ^ 0xEDB88320
			} else {
				r >>= 1
			}
		}
	}
	if got := psoCRC(check); got != ^r {
		t.Errorf("psoCRC = %08x, want %08x", got, ^r)
	}

	for name, blocks := range map[string]int{"f_zero.dat": 4, "PSO_SYSTEM": 3, "PSO3_SYSTEM": 3, "other": 4} {
		c := newCard(t, 59)
		g := testGCI(name, blocks)
		orig := bytes.Clone(g.Data)
		slot, resigned, err := c.Insert(g, -1)
		if err != nil {
			t.Fatal(err)
		}
		if resigned != (name != "other") {
			t.Errorf("%s: resigned = %v", name, resigned)
		}
		if !bytes.Equal(g.Data, orig) {
			t.Errorf("%s: Insert changed its input", name)
		}
		out, _ := c.Export(slot)
		s1, s2 := c.serials()
		switch name {
		case "f_zero.dat":
			if be16(out.Data, 0x2066) != int(s1>>16) || be16(out.Data, 0x2200) != int(s2&0xFFFF) ||
				be16(out.Data, 0) != int(crc16(out.Data[2:])) {
				t.Error("F-Zero GX save not signed")
			}
		case "PSO_SYSTEM", "PSO3_SYSTEM":
			if be32(out.Data, 0x2158) != s1 || be32(out.Data, 0x215C) != s2 {
				t.Errorf("%s not signed", name)
			}
		}
	}
}

func TestSaveFileKeepsModeAndReplaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "card.raw")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newCard(t, 59)
	if err := c.SaveFile(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFile(path)
	if err != nil || !bytes.Equal(got.Data, c.Data) {
		t.Error("read back differs", err)
	}
	// Windows has no such permissions.
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("mode became %v", fi.Mode())
	}
}

func TestHexdump(t *testing.T) {
	var out bytes.Buffer
	if err := HexdumpAt(&out, append(bytes.Repeat([]byte{0xFF}, 5*32), "Hi\x00"...), 0x1FFE0); err != nil {
		t.Fatal(err)
	}
	ff := strings.Repeat("ff ", 8) + " "
	want := "01ffe0: " + strings.Repeat(ff, 4) + "|" + strings.Repeat(".", 32) + "|\n*\n" +
		"020080: 48 69 00 " + strings.Repeat(" ", 91) + "|Hi.|\n"
	if out.String() != want {
		t.Errorf("got\n%swant\n%s", out.String(), want)
	}
}
