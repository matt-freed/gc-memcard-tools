package gcmem

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
)

// RepairReport is what Repair did, in words.
type RepairReport struct {
	Repairs []string
	Removed []string // saves that could not be recovered
}

// Changed reports whether anything was repaired.
func (r *RepairReport) Changed() bool { return len(r.Repairs)+len(r.Removed) > 0 }

// repairer holds what is known about a damaged card. The card has two copies
// of the directory and of the BAT, and usually one of each is good. When a
// copy is not, its parts can still be used where they make sense: a save's
// directory entry and block chain confirm each other, since the chain must have
// exactly the length that the entry gives.
type repairer struct {
	c      *Card
	sjis   bool
	bats   []int // copies, the most trusted first
	owner  map[int]int
	saves  []Save
	report RepairReport
}

// Repair fixes what it can of the card's filesystem. It changes nothing if it
// returns an error, which says why the card can't be repaired.
func (c *Card) Repair() (RepairReport, error) {
	fixed := &Card{bytes.Clone(c.Data)}
	r := &repairer{c: fixed, owner: map[int]int{}}
	if err := r.run(); err != nil {
		return RepairReport{}, err
	}
	if p := fixed.Check().Errors; len(p) > 0 {
		return RepairReport{}, fmt.Errorf("the repair would not fix everything (%s)", p[0])
	}
	copy(c.Data, fixed.Data)
	return r.report, nil
}

func (r *repairer) note(format string, a ...any) {
	r.report.Repairs = append(r.report.Repairs, fmt.Sprintf(format, a...))
}

func (r *repairer) run() error {
	c := r.c
	if err := r.header(); err != nil {
		return err
	}
	r.sjis = c.ShiftJIS()

	dirCount := func(i int) int { return int(int16(be16(c.block(1+i), dirCounter))) }
	batCount := func(i int) int { return int(int16(be16(c.block(3+i), batCounter))) }
	batsValid := c.ActiveBAT() >= 0
	first := c.ActiveBAT()
	if first < 0 {
		first = 0
		if batCount(1) > batCount(0) {
			first = 1
		}
	}
	// An older BAT can lead to a save's previous blocks, so a newer one goes
	// first even if it is damaged. Chains that are broken in it are looked up in
	// the other one.
	batNote := ""
	if batsValid && !c.batValid(1-first) {
		switch batCount(1 - first) {
		case batCount(first) - 1:
			batNote = fmt.Sprintf("copy %d is damaged; rewritten from copy %d", 1-first, first)
		case batCount(first) + 1:
			first = 1 - first
			batNote = fmt.Sprintf("copy %d is damaged but is the newer one; rebuilt from what is intact in it, and from copy %d", first, 1-first)
		default:
			batNote = fmt.Sprintf("copy %d is damaged and may have been the newer one; rewritten from copy %d, "+
				"so check the save that was written last in its game", 1-first, first)
		}
	}
	r.bats = []int{first, 1 - first}

	// Choose the directory to go by.
	base := c.ActiveDir()
	newest := true // base is the last one written
	switch {
	case base < 0:
		order := []int{0, 1}
		if dirCount(1) > dirCount(0) {
			order = []int{1, 0}
		}
		for _, d := range order {
			if r.complete(d) {
				base = d
				break
			}
		}
		if base < 0 {
			return errors.New("both copies of the directory are damaged, and nothing else says which saves the card holds")
		}
		r.note("directory: both copies have wrong checksums, but copy %d agrees with the block allocation table, so it is used; "+
			"check that the saves' names are right", base)
	case !c.dirValid(1-base) && dirCount(1-base) == dirCount(base)+1:
		// The damaged copy was the newer one.
		if r.complete(1 - base) {
			base = 1 - base
			r.note("directory: copy %d has wrong checksums, but it is the newer one and agrees with the block allocation table, so it is used; "+
				"check that the saves' names are right", base)
			r.healEntries(base)
		} else {
			newest = false
			r.note("directory: copy %d is damaged and was the newer one, so copy %d is used; the last change to the card may be undone", 1-base, base)
		}
	case !c.dirValid(1-base) && dirCount(1-base) != dirCount(base)-1:
		// Its counter is damaged too. If the good copy matches the BAT, go by it.
		newest = r.complete(base)
		r.note("directory: copy %d is damaged and may have been the newer one, so copy %d is used; the last change to the card may be undone", 1-base, base)
	case !c.dirValid(1 - base):
		r.note("directory: copy %d is damaged; rewritten from copy %d", 1-base, base)
	}
	rewriteDir := !c.dirValid(0) || !c.dirValid(1)
	rewriteBAT := !c.batValid(0) || !c.batValid(1)

	if err := r.findSaves(base, newest); err != nil {
		return err
	}
	if !batsValid {
		if len(r.report.Removed) > 0 {
			return errors.New("both copies of the block allocation table are damaged, and some saves' blocks can't be found without it")
		}
		r.note("block allocation table: both copies are damaged; rebuilt from the saves' block chains, which are intact")
	} else if batNote != "" {
		r.note("block allocation table: %s", batNote)
	}
	if !c.dirValid(1 - base) {
		r.salvage(1 - base)
	}

	// Write the directory and BAT that describe the saves found.
	oldDir, oldBAT := c.block(1+base), c.block(3+r.bats[0])
	dir, bat := bytes.Clone(oldDir), bytes.Clone(oldBAT)
	for i := range NumSlots {
		setEntry(dir, i, emptyEntry)
	}
	clear(bat[FirstBlock*2:])
	last := be16(bat, batLast)
	for _, s := range r.saves {
		put16(s.Entry[:], entryFirstBlock, s.Blocks[0])
		setEntry(dir, s.Slot, s.Entry)
		c.link(bat, s.Blocks)
	}
	if last < FirstBlock-1 || last >= c.TotalBlocks() {
		last = FirstBlock - 1
	}
	put16(bat, batLast, last)
	put16(bat, batFree, c.countFree(bat))

	orphans, beyond := 0, false
	for b := FirstBlock; b < BlockSize/2; b++ {
		switch _, used := r.owner[b]; {
		case b >= c.TotalBlocks():
			beyond = beyond || be16(oldBAT, b*2) != 0
		case !used && be16(oldBAT, b*2) != 0:
			orphans++
		}
	}
	if batsValid && orphans > 0 {
		r.note("block allocation table: blocks marked used that belong to no save are freed (%d); "+
			"they are left over, or held a save that the directory doesn't list", orphans)
	}
	if batsValid && beyond {
		r.note("block allocation table: entries beyond the end of the card are cleared")
	}

	const entries = NumSlots * EntrySize
	if rewriteDir || !bytes.Equal(dir[:entries], oldDir[:entries]) {
		writeBoth(c.block(1), c.block(2), dir, nextCounter(c.dirValid, dirCount), setDir)
	}
	if rewriteBAT || !bytes.Equal(bat[batFree:], oldBAT[batFree:]) {
		writeBoth(c.block(3), c.block(4), bat, nextCounter(c.batValid, batCount), setBAT)
	}
	return nil
}

// nextCounter returns an update counter that is higher than those of the valid
// copies, or 1 if that is not possible.
func nextCounter(valid func(int) bool, counter func(int) int) int {
	n := 0
	for i := range 2 {
		if valid(i) {
			n = max(n, counter(i))
		}
	}
	if n == math.MaxInt16 {
		return 1
	}
	return n + 1
}

// writeBoth writes b over both copies of a block, the first one as the newer.
func writeBoth(copy0, copy1, b []byte, counter int, set func([]byte, int)) {
	set(b, counter-1)
	copy(copy1, b)
	set(b, counter)
	copy(copy0, b)
}

func (r *repairer) header() error {
	c := r.c
	mbit := c.TotalBlocks() / blocksPerMbit
	if c.headerValid() {
		if got := be16(c.Data, 0x22); got != mbit {
			return fmt.Errorf("the header is intact and says that the card holds %d Mbit, but the file holds %d Mbit, "+
				"so the file is probably incomplete or padded", got, mbit)
		}
		return nil
	}
	put16(c.Data, 0x22, mbit)
	if be16(c.Data, 0x24) > 1 {
		put16(c.Data, 0x24, 0)
	}
	fixSum(c.Data[:headerSumOffset], c.Data[headerSumOffset:])
	r.note("header: checksums recalculated, and the card size taken from the size of the file")
	return nil
}

// healEntries replaces entries of the damaged directory copy d by those of the
// other copy, where both describe the same version of the same save.
func (r *repairer) healEntries(d int) {
	for i := range NumSlots {
		e, good := entryAt(r.c.block(1+d), i), entryAt(r.c.block(2-d), i)
		same := func(at, n int) bool { return bytes.Equal(e[at:at+n], good[at:at+n]) }
		if same(entryFirstBlock, 4) && same(entryModified, 4) {
			setEntry(r.c.block(1+d), i, good)
		}
	}
}

// complete reports whether every entry of directory copy d has an intact chain
// in the most trusted BAT, and all used blocks are accounted for.
func (r *repairer) complete(d int) bool {
	bat := r.c.block(3 + r.bats[0])
	owned := map[int]bool{}
	for slot := range NumSlots {
		e := entryAt(r.c.block(1+d), slot)
		if e.Empty() {
			continue
		}
		blocks, err := r.c.chain(bat, &e)
		if err != nil {
			return false
		}
		for _, b := range blocks {
			if owned[b] {
				return false
			}
			owned[b] = true
		}
	}
	for b := FirstBlock; b < r.c.TotalBlocks(); b++ {
		if be16(bat, b*2) != 0 && !owned[b] {
			return false
		}
	}
	return true
}

// take records a save if entry e has an intact chain in BAT copy i, made of
// blocks that no other save has.
func (r *repairer) take(slot int, e Entry, i int) bool {
	blocks, err := r.c.chain(r.c.block(3+i), &e)
	if err != nil {
		return false
	}
	for _, b := range blocks {
		if _, ok := r.owner[b]; ok {
			return false
		}
	}
	for _, b := range blocks {
		r.owner[b] = slot
	}
	r.saves = append(r.saves, Save{Slot: slot, Entry: e, Blocks: blocks})
	return true
}

// findSaves finds the blocks of every save in directory copy base. newest is
// false if the other copy was newer, but is damaged.
func (r *repairer) findSaves(base int, newest bool) error {
	c := r.c
	dir, otherDir := c.block(1+base), c.block(2-base)
	best, second := r.bats[0], r.bats[1]

	// Saves that are intact have first claim on their blocks.
	var broken []int
	for slot := range NumSlots {
		e := entryAt(dir, slot)
		if e.Empty() || r.take(slot, e, best) {
			continue
		}
		if blocks, err := c.chain(c.block(3+best), &e); err == nil {
			for _, b := range blocks {
				if o, ok := r.owner[b]; ok {
					return fmt.Errorf("the saves in slots %d and %d share blocks, so at least one of them is corrupt, "+
						"and nothing says which", o, slot)
				}
			}
		}
		broken = append(broken, slot)
	}

	// Newer saves come before older versions of others, which may have used the
	// same blocks.
	if !newest {
		r.conflicts(1 - base)
		r.salvage(1 - base)
	}

	for _, slot := range broken {
		e := entryAt(dir, slot)
		if r.has(&e) {
			continue // salvaged
		}
		name := fmt.Sprintf("slot %d '%s'", slot, e.Filename(r.sjis))
		// The same save in the other directory copy, which may be elsewhere.
		other := emptyEntry
		for i := range NumSlots {
			if o := entryAt(otherDir, i); !o.Empty() && o.SameSave(&e) {
				other = o
				break
			}
		}
		type try struct {
			e   Entry
			bat int
			how string
		}
		const otherBAT = "its blocks were found in the other copy of the block allocation table, so check this save in its game"
		var tries []try
		if newest {
			const earlier = "it was not completely written, so its previous version is restored"
			tries = []try{{e, second, otherBAT}, {other, best, earlier}, {other, second, earlier}}
		} else {
			const newer = "its newer version was found in the damaged directory"
			tries = []try{{other, best, newer}, {other, second, newer}, {e, second, otherBAT}}
		}
		found := false
		for _, t := range tries {
			if to := r.freeSlot(slot); !t.e.Empty() && to >= 0 && r.take(to, t.e, t.bat) {
				r.note("%s: %s", name, t.how)
				found = true
				break
			}
		}
		if !found {
			r.report.Removed = append(r.report.Removed,
				fmt.Sprintf("%s: its blocks can't be found, so it is removed", name))
		}
	}
	return nil
}

// has reports whether the save that e identifies has been found.
func (r *repairer) has(e *Entry) bool {
	return slices.ContainsFunc(r.saves, func(s Save) bool { return s.Entry.SameSave(e) })
}

// freeSlot returns slot if no save found so far is in it, or else the first
// free one, or -1.
func (r *repairer) freeSlot(slot int) int {
	taken := func(n int) bool {
		return slices.ContainsFunc(r.saves, func(s Save) bool { return s.Slot == n })
	}
	if !taken(slot) {
		return slot
	}
	for n := range NumSlots {
		if !taken(n) {
			return n
		}
	}
	return -1
}

// conflicts points out saves whose blocks were given to another save, according
// to directory copy d, which is newer but damaged. Nothing says which is right.
func (r *repairer) conflicts(d int) {
	for i := range NumSlots {
		e := entryAt(r.c.block(1+d), i)
		if e.Empty() || r.has(&e) {
			continue
		}
		blocks, err := r.c.chain(r.c.block(3+r.bats[0]), &e)
		if err != nil {
			continue
		}
		if slot, ok := r.owner[blocks[0]]; ok {
			r.note("slot %d: the damaged directory says that these blocks now hold '%s', so check this save in its game",
				slot, e.Filename(r.sjis))
		}
	}
}

// salvage looks in a damaged directory copy for saves whose blocks the BAT has
// as used, but which are in no save found so far.
func (r *repairer) salvage(d int) {
	for i := range NumSlots {
		e := entryAt(r.c.block(1+d), i)
		if e.Empty() || r.has(&e) {
			continue
		}
		slot := r.freeSlot(i)
		if slot < 0 || !r.take(slot, e, r.bats[0]) {
			continue
		}
		r.note("slot %d '%s': found in the damaged directory", slot, e.Filename(r.sjis))
	}
}
