package gcmem

import (
	"bytes"
	"fmt"
	"strings"
)

// Kinds of Section.
const (
	SectionHeader = "header" // block 0
	SectionDir    = "dir"    // blocks 1 and 2
	SectionBAT    = "bat"    // blocks 3 and 4
	SectionData   = "data"   // a run of user blocks
)

// Section is a labelled part of a card, for display.
type Section struct {
	Kind   string
	Label  string
	Offset int // offset of Data in the image
	Data   []byte
	Fields []Field // decoded fields; nil for save data
	Old    bool    // a directory or BAT copy that is not in use, though the other is
}

// Field is one decoded field, for display. Sub-fields, if any, cover all of
// the field's bytes.
type Field struct {
	Offset int
	Data   []byte
	Name   string
	Value  string // what the bytes mean, or "" when nothing is known
	Fields []Field
}

func field(b []byte, off, size int, name, value string, sub ...Field) Field {
	return Field{off, b[off : off+size], name, value, sub}
}

// run is a stretch of user blocks that are all free, all orphaned, or hold
// consecutive parts of one save.
type run struct {
	first, last int
	owner       int // index in the list of saves, runFree or runOrphan
	part        int // 1-based part of the save in block first
}

const (
	runFree   = -1
	runOrphan = -2
)

func (c *Card) runs(bat []byte, saves []Save) []run {
	type own struct{ save, part int }
	owners := make([]own, c.TotalBlocks())
	for b := range owners {
		owners[b].save = runOrphan
		if be16(bat, b*2) == 0 {
			owners[b].save = runFree
		}
	}
	for i, s := range saves {
		for p, b := range s.Blocks {
			owners[b] = own{i, p + 1}
		}
	}
	var out []run
	for b := FirstBlock; b < len(owners); b++ {
		o := owners[b]
		if n := len(out); n > 0 {
			r := &out[n-1]
			if r.owner == o.save && (o.save < 0 || o.part == r.part+b-r.first) {
				r.last = b
				continue
			}
		}
		out = append(out, run{b, b, o.save, o.part})
	}
	return out
}

func (r run) blocks() string { return blocksName(r.first, r.last) }

func blocksName(first, last int) string {
	if first == last {
		return fmt.Sprintf("block %d", first)
	}
	return fmt.Sprintf("blocks %d-%d", first, last)
}

func capitalize(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (c *Card) runLabel(r run, saves []Save) string {
	switch r.owner {
	case runFree:
		return "free"
	case runOrphan:
		return "used, but not part of a readable save"
	}
	s := saves[r.owner]
	part := fmt.Sprintf("part %d", r.part)
	if r.last > r.first {
		part = fmt.Sprintf("parts %d-%d", r.part, r.part+r.last-r.first)
	}
	return fmt.Sprintf("slot %d '%s', %s of %d", s.Slot, s.Entry.Filename(c.ShiftJIS()), part, len(s.Blocks))
}

func (c *Card) blocksSection(kind, label string, first, last int, fields []Field) Section {
	return Section{kind, capitalize(blocksName(first, last)) + ": " + label, first * BlockSize,
		c.Data[first*BlockSize : (last+1)*BlockSize], fields, false}
}

// copySection describes copy i of a directory or BAT, of which copy active is
// in use.
func (c *Card) copySection(kind, name string, i, active, block, counterOff int, valid bool, fields []Field) Section {
	state := fmt.Sprintf("counter %d", int16(be16(c.block(block), counterOff)))
	switch {
	case !valid:
		state = "damaged"
	case i == active:
		state = "in use, " + state
	default:
		state = "older copy, valid, " + state
	}
	s := c.blocksSection(kind, fmt.Sprintf("%s, copy %d (%s)", name, i, state), block, block, fields)
	s.Old = active >= 0 && i != active
	return s
}

// Sections splits the whole card into labelled parts, in file order.
func (c *Card) Sections() []Section {
	hdr := "header"
	if !c.headerValid() {
		hdr += " (damaged)"
	}
	out := []Section{c.blocksSection(SectionHeader, hdr, 0, 0, c.headerFields())}
	for i := range 2 {
		out = append(out, c.copySection(SectionDir, "directory", i, c.ActiveDir(), 1+i, dirCounter, c.dirValid(i), c.dirFields(i)))
	}
	for i := range 2 {
		out = append(out, c.copySection(SectionBAT, "block allocation table", i, c.ActiveBAT(), 3+i, batCounter, c.batValid(i), c.batFields(i)))
	}
	saves, err := c.Saves()
	bi := c.ActiveBAT()
	if err != nil || bi < 0 {
		return append(out, c.blocksSection(SectionData, "data (the filesystem is not readable, so its owners are unknown)",
			FirstBlock, c.TotalBlocks()-1, nil))
	}
	for _, r := range c.runs(c.block(3+bi), saves) {
		out = append(out, c.blocksSection(SectionData, c.runLabel(r, saves), r.first, r.last, nil))
	}
	return out
}

// SaveSections returns the parts of the card that belong to the save in slot:
// its directory entry, its BAT entries and its data. If its blocks can't be
// found, there is only the directory entry.
func (c *Card) SaveSections(slot int) ([]Section, error) {
	s, err := c.Save(slot)
	if err != nil {
		return nil, err
	}
	off := (1+c.ActiveDir())*BlockSize + slot*EntrySize
	name := s.Entry.Filename(c.ShiftJIS())
	out := []Section{{SectionDir, fmt.Sprintf("Directory entry %d: '%s'", slot, name), off,
		c.Data[off : off+EntrySize], entryFields(c.Data, off, c.dataOf(s), false, c.ShiftJIS()), false}}
	if s.Err != nil {
		return out, nil
	}
	base := (3 + c.ActiveBAT()) * BlockSize
	var data []Section
	for _, r := range c.runs(c.Data[base:base+BlockSize], []Save{s}) {
		if r.owner < 0 {
			continue
		}
		o, n := base+r.first*2, 2*(r.last-r.first+1)
		out = append(out, Section{SectionBAT, "Block allocation table entries of " + r.blocks(), o, c.Data[o : o+n],
			c.mapFields(base, r.first, r.last), false})
		data = append(data, c.blocksSection(SectionData, c.runLabel(r, []Save{s}), r.first, r.last, nil))
	}
	return append(out, data...), nil
}

func sumFields(b []byte, off int, data []byte) []Field {
	sum, inv := checksums(data)
	val := func(at int, want uint16) string {
		if be16(b, at) == int(want) {
			return "ok"
		}
		return fmt.Sprintf("bad: should be 0x%04x", want)
	}
	return []Field{
		field(b, off, 2, "checksum", val(off, sum)),
		field(b, off+2, 2, "inverse checksum", val(off+2, inv)),
	}
}

func unusedValue(b []byte) string {
	for _, x := range b {
		if x != 0xFF {
			return "not all 0xff, as it normally is"
		}
	}
	return ""
}

func (c *Card) headerFields() []Field {
	d := c.Data
	size := fmt.Sprintf("%d Mbit (%d blocks for saves)", be16(d, 0x22), be16(d, 0x22)*blocksPerMbit-FirstBlock)
	if be16(d, 0x22)*blocksPerMbit != c.TotalBlocks() {
		size = fmt.Sprintf("%d Mbit, which doesn't match the file size", be16(d, 0x22))
	}
	enc := "Windows-1252"
	if be16(d, 0x24) != 0 {
		enc = "Shift JIS"
	}
	device := "slot A"
	if be16(d, 0x20) != 0 {
		device = "slot B"
	}
	s1, s2 := c.serials()
	out := []Field{
		field(d, 0x00, 12, "serial", fmt.Sprintf("games see the header as serials %08x and %08x", s1, s2)),
		field(d, 0x0C, 8, "format time", "in console ticks or seconds, depending on what formatted it"),
		field(d, 0x14, 4, "clock bias", fmt.Sprintf("0x%08x", be32(d, 0x14))),
		field(d, 0x18, 4, "language", fmt.Sprint(be32(d, 0x18))),
		field(d, 0x1C, 4, "DTV status", fmt.Sprintf("0x%08x", be32(d, 0x1C))),
		field(d, 0x20, 2, "device ID", device),
		field(d, 0x22, 2, "size", size),
		field(d, 0x24, 2, "encoding", enc),
		field(d, 0x26, 0x1D4, "unused", unusedValue(d[0x26:0x1FA])),
		field(d, 0x1FA, 2, "update counter", "not used"),
	}
	out = append(out, sumFields(d, headerSumOffset, d[:headerSumOffset])...)
	return append(out, field(d, 0x200, BlockSize-0x200, "unused", unusedValue(d[0x200:BlockSize])))
}

func (c *Card) dirFields(i int) []Field {
	base := (1 + i) * BlockSize
	d := c.Data
	// Only the directory in use is sure to match the data on the card.
	data := map[int][]byte{}
	if i == c.ActiveDir() {
		saves, _ := c.Saves()
		for _, s := range saves {
			data[s.Slot] = c.dataOf(s)
		}
	}
	var out []Field
	for slot := 0; slot < NumSlots; {
		off := base + slot*EntrySize
		if e := Entry(d[off:]); !e.Empty() {
			out = append(out, field(d, off, EntrySize, fmt.Sprintf("slot %d", slot), "'"+e.Filename(c.ShiftJIS())+"'",
				entryFields(d, off, data[slot], false, c.ShiftJIS())...))
			slot++
			continue
		}
		first := slot
		for slot < NumSlots && bytes.HasPrefix(d[base+slot*EntrySize:], emptyEntry[:4]) {
			slot++
		}
		name := fmt.Sprintf("slots %d-%d", first, slot-1)
		if first == slot-1 {
			name = fmt.Sprintf("slot %d", first)
		}
		out = append(out, field(d, off, (slot-first)*EntrySize, name, "empty"))
	}
	pad := base + NumSlots*EntrySize
	out = append(out,
		field(d, pad, 0x3A, "unused", unusedValue(d[pad:pad+0x3A])),
		field(d, base+dirCounter, 2, "update counter", fmt.Sprint(int16(be16(d, base+dirCounter)))))
	return append(out, sumFields(d, base+dirSumOffset, d[base:base+dirSumOffset])...)
}

func (c *Card) batFields(i int) []Field {
	base := (3 + i) * BlockSize
	d := c.Data
	free := be16(d, base+batFree)
	freeValue := fmt.Sprint(free)
	if n := c.countFree(c.block(3 + i)); n != free {
		freeValue = fmt.Sprintf("bad: is %d, but %d entries are free", free, n)
	}
	out := sumFields(d, base, d[base+4:base+BlockSize])
	out = append(out,
		field(d, base+batCounter, 2, "update counter", fmt.Sprint(int16(be16(d, base+batCounter)))),
		field(d, base+batFree, 2, "free blocks", freeValue),
		field(d, base+batLast, 2, "last allocated", fmt.Sprintf("block %d", be16(d, base+batLast))))
	out = append(out, c.mapFields(base, FirstBlock, c.TotalBlocks()-1)...)
	if rest := base + c.TotalBlocks()*2; rest < base+BlockSize {
		value := ""
		for _, x := range d[rest : base+BlockSize] {
			if x != 0 {
				value = "not all zero, as it should be"
				break
			}
		}
		out = append(out, field(d, rest, base+BlockSize-rest, "beyond the card", value))
	}
	return out
}

// mapFields decodes the BAT entries of blocks first to last, grouping free
// blocks and stretches where each block links to the one after it.
func (c *Card) mapFields(base, first, last int) []Field {
	d := c.Data
	next := func(b int) int { return be16(d, base+b*2) }
	var out []Field
	for b := first; b <= last; b++ {
		start := b
		var value string
		if next(b) == 0 {
			for b < last && next(b+1) == 0 {
				b++
			}
			value = "free"
		} else {
			for b < last && next(b) == b+1 {
				b++
			}
			switch n := next(b); {
			case n == 0:
				// The chain runs into a free block, which is a group of its own.
				b--
				value = "linked in order, then to a free block"
			case n == endOfChain:
				value = "end"
			case n < FirstBlock || n >= c.TotalBlocks():
				value = fmt.Sprintf("bad link: %d", n)
			default:
				value = fmt.Sprintf("then block %d", n)
			}
			if b > start && next(b) != b+1 {
				value = "linked in order, then " + strings.TrimPrefix(value, "then ")
			}
		}
		out = append(out, field(d, base+start*2, (b-start+1)*2, blocksName(start, b), value))
	}
	return out
}

// GCIFields decodes a GCI file's header.
func GCIFields(b []byte, shiftJIS bool) []Field {
	return entryFields(b, 0, b[EntrySize:], true, shiftJIS)
}

// dataOf returns a save's data, or nil if it can't be read.
func (c *Card) dataOf(s Save) []byte {
	data, _ := c.SaveData(s)
	return data
}

// entryFields decodes the directory entry at offset off of d. data is the
// save's data, used to show what the entry's offsets point to, or nil if it is
// not known.
func entryFields(d []byte, off int, data []byte, gci, shiftJIS bool) []Field {
	e := Entry(d[off:])
	flags := []string{"no banner", "CI8 banner", "RGB5A3 banner", "no banner"}[e[7]&3]
	if e[7]&4 != 0 {
		flags += ", icon plays back and forth"
	} else {
		flags += ", icon loops"
	}
	// offset describes an offset into the save data, where size bytes hold
	// what.
	offset := func(at, size int, what string) string {
		v := be32(e[:], at)
		if v == 0xFFFFFFFF {
			return "none"
		}
		s := fmt.Sprintf("0x%x in the save data", v)
		switch {
		case data == nil:
			return s
		case int64(v)+int64(size) > int64(len(data)):
			return s + ": bad, runs past the end of the data"
		}
		return s + ": " + what
	}
	title, detail := e.Comments(data, shiftJIS)
	images := e.imageLayout()
	first := fmt.Sprintf("block %d", e.FirstBlock())
	if gci {
		first += " (on the card it came from; ignored)"
	}
	return []Field{
		field(d, off, 4, "game code", e.GameCode()),
		field(d, off+4, 2, "maker code", e.MakerCode()),
		field(d, off+6, 1, "unused", unusedValue(e[6:7])),
		field(d, off+7, 1, "banner flags", flags),
		field(d, off+entryFilename, 32, "file name", e.Filename(shiftJIS)),
		field(d, off+entryModified, 4, "modified", e.Modified().Format(time24)),
		field(d, off+entryImage, 4, "image offset", offset(entryImage, images.size, images.String())),
		field(d, off+0x30, 2, "icon formats", iconValues(be16(e[:], 0x30), []string{"-", "CI8 shared", "RGB5A3", "CI8"})),
		field(d, off+0x32, 2, "icon speeds", iconValues(be16(e[:], 0x32), []string{"-", "4", "8", "12"})),
		field(d, off+entryPerms, 1, "permissions", e.Permissions()),
		field(d, off+entryCopies, 1, "copy counter", fmt.Sprint(e.CopyCount())),
		field(d, off+entryFirstBlock, 2, "first block", first),
		field(d, off+entryBlockCount, 2, "block count", fmt.Sprint(e.BlockCount())),
		field(d, off+0x3A, 2, "unused", unusedValue(e[0x3A:0x3C])),
		field(d, off+entryComments, 4, "comments offset", offset(entryComments, 64, fmt.Sprintf("\"%s\", \"%s\"", title, detail))),
	}
}

const time24 = "2006-01-02 15:04:05"

// iconValues names the eight 2-bit values of an icon field, frame 0 first,
// without the unused ones at the end.
func iconValues(v int, names []string) string {
	var out []string
	for ; v != 0; v >>= 2 {
		out = append(out, names[v&3])
	}
	if len(out) == 0 {
		return "none"
	}
	return "by frame: " + strings.Join(out, ", ")
}
