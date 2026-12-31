package gcmem

import (
	"bytes"
	"math"
)

// Edits work on copies of the active directory and BAT and write them over
// the inactive copies, as the console does. The previous state stays in the
// other copy.

// editable returns an error if the card is too damaged to modify.
func (c *Card) editable() error {
	if r := c.Check(); len(r.Errors) > 0 {
		return &DamagedError{r.Errors}
	}
	return nil
}

func (c *Card) dirCopy() []byte { return bytes.Clone(c.block(1 + c.ActiveDir())) }
func (c *Card) batCopy() []byte { return bytes.Clone(c.block(3 + c.ActiveBAT())) }

// commit makes b the active copy of a pair of blocks, of which copy active is
// in use. first is the block number of copy 0. The console compares counters
// as signed numbers and doesn't expect them to wrap, so at the maximum both
// restart from the bottom.
func (c *Card) commit(b []byte, first, active, counterOff int, set func([]byte, int)) {
	old := c.block(first + active)
	counter := int(int16(be16(old, counterOff)))
	if counter == math.MaxInt16 {
		counter = 0
		set(old, counter)
	}
	set(b, counter+1)
	copy(c.block(first+1-active), b)
}

func (c *Card) commitDir(d []byte) { c.commit(d, 1, c.ActiveDir(), dirCounter, setDir) }
func (c *Card) commitBAT(b []byte) { c.commit(b, 3, c.ActiveBAT(), batCounter, setBAT) }

func (c *Card) release(bat []byte, blocks []int) {
	for _, b := range blocks {
		put16(bat, b*2, 0)
	}
	put16(bat, batFree, c.countFree(bat))
}

// link records blocks as a chain in bat.
func (c *Card) link(bat []byte, blocks []int) {
	for i, b := range blocks {
		next := endOfChain
		if i+1 < len(blocks) {
			next = blocks[i+1]
		}
		put16(bat, b*2, next)
	}
	put16(bat, batLast, blocks[len(blocks)-1])
	put16(bat, batFree, c.countFree(bat))
}

// allocate picks n free blocks, searching up from the last one allocated and
// wrapping around, as the console does. It returns nil if there are too few.
func (c *Card) allocate(bat []byte, n int) []int {
	start := be16(bat, batLast)
	if start < FirstBlock || start >= c.TotalBlocks() {
		start = FirstBlock
	}
	var out []int
	for i := 0; i < c.UserBlocks() && len(out) < n; i++ {
		b := FirstBlock + (start-FirstBlock+i)%c.UserBlocks()
		if be16(bat, b*2) == 0 {
			out = append(out, b)
		}
	}
	if len(out) < n {
		return nil
	}
	return out
}

// Delete removes the save in slot. Its data stays in the freed blocks.
func (c *Card) Delete(slot int) error {
	if err := c.editable(); err != nil {
		return err
	}
	s, err := c.Save(slot)
	if err != nil {
		return err
	}
	dir, bat := c.dirCopy(), c.batCopy()
	c.release(bat, s.Blocks)
	setEntry(dir, slot, emptyEntry)
	c.commitBAT(bat)
	c.commitDir(dir)
	return nil
}

// Move moves the save in slot from to slot to, swapping them if to is in use.
// The saves' data stays where it is.
func (c *Card) Move(from, to int) error {
	if err := c.editable(); err != nil {
		return err
	}
	if _, err := c.Save(from); err != nil {
		return err
	}
	if to < 0 || to >= NumSlots {
		return ErrBadSlot
	}
	if from == to {
		return nil
	}
	dir := c.dirCopy()
	a, b := entryAt(dir, from), entryAt(dir, to)
	setEntry(dir, from, b)
	setEntry(dir, to, a)
	c.commitDir(dir)
	return nil
}

// Insert stores g in slot, replacing any save there. With slot -1 it goes
// where the card already has the same save, or else in the first empty slot.
// It fails with a *DuplicateError if another slot holds the same save.
//
// A save that is locked to a card is re-signed for this one, which resigned
// reports.
func (c *Card) Insert(g *GCI, slot int) (used int, resigned bool, err error) {
	if err := c.editable(); err != nil {
		return 0, false, err
	}
	if slot < -1 || slot >= NumSlots {
		return 0, false, ErrBadSlot
	}
	if have := c.Find(&g.Entry); have >= 0 {
		if slot >= 0 && slot != have {
			return 0, false, &DuplicateError{have}
		}
		slot = have
	}
	dir, bat := c.dirCopy(), c.batCopy()
	if slot < 0 {
		for i := range NumSlots {
			if e := entryAt(dir, i); e.Empty() {
				slot = i
				break
			}
		}
		if slot < 0 {
			return 0, false, ErrNoFreeSlot
		}
	}

	var old []int
	if s, err := c.Save(slot); err == nil {
		old = s.Blocks
	}
	// Prefer blocks that the save being replaced doesn't use, so that the
	// previous state stays intact.
	n := g.Entry.BlockCount()
	blocks := c.allocate(bat, n)
	c.release(bat, old)
	if blocks == nil {
		if blocks = c.allocate(bat, n); blocks == nil {
			return 0, false, ErrNoSpace
		}
	}

	data := bytes.Clone(g.Data)
	resigned = c.resign(&g.Entry, data)
	for i, b := range blocks {
		copy(c.block(b), data[i*BlockSize:])
	}
	c.link(bat, blocks)
	e := g.Entry
	e.normalize()
	put16(e[:], entryFirstBlock, blocks[0])
	setEntry(dir, slot, e)
	c.commitBAT(bat)
	c.commitDir(dir)
	return slot, resigned, nil
}

// DefragMove is what Defrag did to one save.
type DefragMove struct {
	Name             string
	OldSlot, NewSlot int
	OldBlocks        []int
	NewFirst         int
}

// Moved reports whether the save's slot or blocks changed.
func (m DefragMove) Moved() bool {
	return m.OldSlot != m.NewSlot || !contiguousFrom(m.OldBlocks, m.NewFirst)
}

func contiguousFrom(blocks []int, first int) bool {
	for i, b := range blocks {
		if b != first+i {
			return false
		}
	}
	return true
}

// DefragReport is what Defrag did.
type DefragReport struct {
	Changed    bool
	Saves      []DefragMove
	UsedBlocks int
	FreeBlocks int
	Orphans    int // used blocks belonging to no save, now free
}

// Defrag moves saves to the lowest slots, keeping their order, packs their
// data from the first user block up in the same order, and fills free blocks
// with 0xFF. Both copies of the directory and BAT are rewritten, since the old
// ones would no longer match the data.
func (c *Card) Defrag() (DefragReport, error) {
	var r DefragReport
	if err := c.editable(); err != nil {
		return r, err
	}
	saves, err := c.Saves()
	if err != nil {
		return r, err
	}

	dir, bat := c.dirCopy(), c.batCopy()
	oldFree := be16(bat, batFree)
	clear(bat[batFree:])
	put16(bat, batLast, FirstBlock-1)
	for i := range NumSlots {
		setEntry(dir, i, emptyEntry)
	}
	user := bytes.Repeat([]byte{0xFF}, c.UserBlocks()*BlockSize)
	next := FirstBlock
	for i, s := range saves {
		m := DefragMove{s.Entry.Filename(c.ShiftJIS()), s.Slot, i, s.Blocks, next}
		var blocks []int
		for _, b := range s.Blocks {
			copy(user[(next-FirstBlock)*BlockSize:], c.block(b))
			blocks = append(blocks, next)
			next++
		}
		c.link(bat, blocks)
		put16(s.Entry[:], entryFirstBlock, blocks[0])
		setEntry(dir, i, s.Entry)
		r.Saves = append(r.Saves, m)
		r.Changed = r.Changed || m.Moved()
	}
	r.UsedBlocks = next - FirstBlock
	r.FreeBlocks = c.UserBlocks() - r.UsedBlocks
	r.Orphans = r.FreeBlocks - oldFree
	put16(bat, batFree, r.FreeBlocks)
	if r.Orphans > 0 || !bytes.Equal(user, c.Data[FirstBlock*BlockSize:]) {
		r.Changed = true
	}
	if !r.Changed {
		return r, nil
	}

	copy(c.Data[FirstBlock*BlockSize:], user)
	c.commitDir(dir)
	c.commitBAT(bat)
	// The copies just written are active; bring the others up to date too,
	// one count behind.
	d, b := c.ActiveDir(), c.ActiveBAT()
	copy(c.block(2-d), dir)
	setDir(c.block(2-d), int(int16(be16(dir, dirCounter)))-1)
	copy(c.block(4-b), bat)
	setBAT(c.block(4-b), int(int16(be16(bat, batCounter)))-1)
	return r, nil
}
