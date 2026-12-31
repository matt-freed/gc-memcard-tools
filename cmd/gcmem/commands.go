package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/text/width"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func loadCard(path string) (*gcmem.Card, error) {
	c, err := gcmem.LoadFile(path)
	if err != nil {
		return nil, fmt.Errorf("could not load memory card '%s': %w", path, err)
	}
	return c, nil
}

func saveCard(c *gcmem.Card, path string) error {
	if err := c.SaveFile(path); err != nil {
		return fmt.Errorf("could not write memory card '%s': %w", path, err)
	}
	return nil
}

func loadGCI(path string) (*gcmem.GCI, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	g, err := gcmem.ParseGCI(b)
	if err != nil {
		return nil, fmt.Errorf("could not read '%s': %w", path, err)
	}
	return g, nil
}

// warnProblems prints everything wrong with a card that is being read.
func warnProblems(c *gcmem.Card) {
	r := c.Check()
	for _, p := range append(r.Errors, r.Warnings...) {
		warnf("%s", p)
	}
}

// saveAt returns the save in slot, with an error that suits the user.
func saveAt(c *gcmem.Card, slot int) (gcmem.Save, error) {
	s, err := c.Save(slot)
	if errors.Is(err, gcmem.ErrSlotEmpty) {
		err = fmt.Errorf("slot %d is empty", slot)
	}
	return s, err
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// padRight pads s with spaces to w terminal columns. Full-width characters
// take two.
func padRight(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-columns(s)))
}

func columns(s string) int {
	n := 0
	for _, r := range s {
		n++
		if k := width.LookupRune(r).Kind(); k == width.EastAsianWide || k == width.EastAsianFullwidth {
			n++
		}
	}
	return n
}

func newLsCmd() *cobra.Command {
	var verbose bool
	cmd := &cobra.Command{
		Use:   "ls CARD",
		Short: "List saves",
		Long: "List the saves on a memory card image. Empty slots are not shown.\n" +
			"With -v, also show each save's description, date, maker code, permissions, copy\n" +
			"counter and blocks.",
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, a []string) error {
			c, err := loadCard(a[0])
			if err != nil {
				return err
			}
			warnProblems(c)
			saves, err := c.Saves()
			if err != nil {
				suggestRepair(c, a[0])
				return fmt.Errorf("could not list saves: %w", err)
			}
			fmt.Fprintf(stdout, "Card: %s\n", a[0])
			if free, err := c.FreeBlocks(); err == nil {
				fmt.Fprintf(stdout, "Blocks used: %d / %d (%d free)\n", c.UserBlocks()-free, c.UserBlocks(), free)
			}
			fmt.Fprintf(stdout, "Saves: %d / %d\n", len(saves), gcmem.NumSlots)
			defer suggestRepair(c, a[0])
			if len(saves) == 0 {
				return nil
			}
			sjis := c.ShiftJIS()
			w := len("File name")
			for _, s := range saves {
				w = max(w, columns(s.Entry.Filename(sjis)))
			}
			fmt.Fprintf(stdout, "\nSlot  Game  Blocks  %s  Title\n", padRight("File name", w))
			for _, s := range saves {
				var title, detail string
				if data, err := c.SaveData(s); err == nil {
					title, detail = s.Entry.Comments(data, sjis)
				} else {
					title = "(damaged: " + err.Error() + ")"
				}
				line := fmt.Sprintf("%4d  %-4s  %6d  %s  %s", s.Slot, s.Entry.GameCode(), s.Entry.BlockCount(),
					padRight(s.Entry.Filename(sjis), w), title)
				fmt.Fprintln(stdout, strings.TrimRight(line, " "))
				if !verbose {
					continue
				}
				show := func(name, value string) {
					if value != "" {
						fmt.Fprintf(stdout, "      %-13s %s\n", name+":", value)
					}
				}
				show("Description", detail)
				show("Modified", s.Entry.Modified().Format(time.DateTime))
				show("Maker", s.Entry.MakerCode())
				show("Permissions", s.Entry.Permissions())
				show("Copies", fmt.Sprint(s.Entry.CopyCount()))
				show("Card blocks", blockRanges(s.Blocks))
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "show more about each save")
	return cmd
}

func newRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm CARD SLOT",
		Short: "Delete a save",
		Long: "Delete the save in SLOT (as shown by 'gcmem ls') from a memory card image.\n" +
			"The image is modified in place.",
		Args: args(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, a []string) error {
			slot, err := parseSlot(a[1])
			if err != nil {
				return err
			}
			c, err := loadCard(a[0])
			if err != nil {
				return err
			}
			s, err := saveAt(c, slot)
			if err != nil {
				return err
			}
			if err := c.Delete(slot); err != nil {
				return fmt.Errorf("could not delete slot %d: %w", slot, err)
			}
			if err := saveCard(c, a[0]); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Deleted '%s' from slot %d (%s freed)\n", s.Entry.Filename(c.ShiftJIS()), slot, plural(len(s.Blocks), "block"))
			return nil
		},
	}
}

func newMvCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mv CARD FROM TO",
		Short: "Move a save to another slot",
		Long: "Move the save in slot FROM to slot TO (0-126, as shown by 'gcmem ls').\n" +
			"If slot TO already holds a save, the two swap slots; nothing is overwritten.\n" +
			"The saves' data stays where it is. The image is modified in place.",
		Args: args(cobra.ExactArgs(3)),
		RunE: func(cmd *cobra.Command, a []string) error {
			from, err := parseSlot(a[1])
			if err != nil {
				return err
			}
			to, err := parseSlot(a[2])
			if err != nil {
				return err
			}
			c, err := loadCard(a[0])
			if err != nil {
				return err
			}
			src, err := saveAt(c, from)
			if err != nil {
				return err
			}
			name := src.Entry.Filename(c.ShiftJIS())
			if from == to {
				fmt.Fprintf(stdout, "'%s' is already in slot %d\n", name, to)
				return nil
			}
			dst, dstErr := c.Save(to)
			if err := c.Move(from, to); err != nil {
				return fmt.Errorf("could not move slot %d: %w", from, err)
			}
			if err := saveCard(c, a[0]); err != nil {
				return err
			}
			if dstErr == nil {
				fmt.Fprintf(stdout, "Swapped '%s' (now in slot %d) with '%s' (now in slot %d)\n", name, to, dst.Entry.Filename(c.ShiftJIS()), from)
			} else {
				fmt.Fprintf(stdout, "Moved '%s' from slot %d to slot %d\n", name, from, to)
			}
			return nil
		},
	}
}

func newExtractCmd() *cobra.Command {
	var all, overwrite bool
	cmd := &cobra.Command{
		Use:   "extract [-o] CARD SLOT [OUTFILE]\n  gcmem extract --all [-o] CARD [DIR]",
		Short: "Export saves to GCI files",
		Long: "Export the save in SLOT (as shown by 'gcmem ls') to a GCI file. If OUTFILE is a\n" +
			"directory or is not given, the file is named as Dolphin does, such as\n" +
			"'01-GMSE-super_mario_sunshine.gci'.\n\n" +
			"With --all, export every save into DIR (created if needed), or into the current\n" +
			"directory. Damaged saves are skipped and the command then fails.\n\n" +
			"Existing files are not replaced unless --overwrite is given; if any would be,\n" +
			"nothing is written.",
		Args: args(func(cmd *cobra.Command, a []string) error {
			if all {
				return cobra.RangeArgs(1, 2)(cmd, a)
			}
			return cobra.RangeArgs(2, 3)(cmd, a)
		}),
		RunE: func(cmd *cobra.Command, a []string) error {
			if all {
				dir := "."
				if len(a) == 2 {
					dir = a[1]
				}
				return extractAll(a[0], dir, overwrite)
			}
			slot, err := parseSlot(a[1])
			if err != nil {
				return err
			}
			c, err := loadCard(a[0])
			if err != nil {
				return err
			}
			warnProblems(c)
			if _, err := saveAt(c, slot); err != nil {
				return err
			}
			g, err := c.Export(slot)
			if err != nil {
				return fmt.Errorf("could not export slot %d: %w", slot, err)
			}
			name := g.Entry.ExportName(c.ShiftJIS())
			out := name
			if len(a) == 3 {
				out = a[2]
				if fi, err := os.Stat(out); err == nil && fi.IsDir() {
					out = filepath.Join(out, name)
				}
			}
			return writeFiles([]outFile{gciFile(slot, out, g)}, overwrite)
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&all, "all", "a", false, "export every save into a directory")
	f.BoolVarP(&overwrite, "overwrite", "o", false, "replace existing files")
	return cmd
}

// outFile is a file to be written, and what to tell the user once it is.
type outFile struct {
	path string
	data []byte
	done string
}

// writeFiles writes the files, or none of them if any exists and overwrite is
// not set.
func writeFiles(files []outFile, overwrite bool) error {
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !overwrite {
		flag = os.O_WRONLY | os.O_CREATE | os.O_EXCL
		var exists []string
		for _, f := range files {
			if _, err := os.Lstat(f.path); err == nil {
				exists = append(exists, f.path)
			}
		}
		if len(exists) > 0 {
			return fmt.Errorf("not replacing existing files (use --overwrite): '%s'", strings.Join(exists, "', '"))
		}
	}
	for _, file := range files {
		f, err := os.OpenFile(file.path, flag, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(file.data)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
		fmt.Fprintln(stdout, file.done)
	}
	return nil
}

// gciFile is the file that a save is exported to.
func gciFile(slot int, path string, g *gcmem.GCI) outFile {
	return outFile{path, g.Bytes(), fmt.Sprintf("Exported slot %d to '%s'", slot, path)}
}

// namedSave is a save from a card, with the name for its GCI file.
type namedSave struct {
	slot int
	name string
	gci  *gcmem.GCI
}

// allSaves reads every save on a card, giving each a different file name. It
// warns about damaged saves and leaves them out, returning how many there were.
func allSaves(c *gcmem.Card) (out []namedSave, damaged int, err error) {
	saves, err := c.Saves()
	if err != nil {
		return nil, 0, fmt.Errorf("could not list saves: %w", err)
	}
	taken := map[string]bool{}
	for _, s := range saves {
		g, err := c.Export(s.Slot)
		if err != nil {
			warnf("skipping slot %d '%s': %v", s.Slot, s.Entry.Filename(c.ShiftJIS()), err)
			damaged++
			continue
		}
		// Names that differ only in case are the same file on many systems.
		name := s.Entry.ExportName(c.ShiftJIS())
		if taken[strings.ToLower(name)] {
			name = fmt.Sprintf("%s-slot%d.gci", strings.TrimSuffix(name, ".gci"), s.Slot)
		}
		taken[strings.ToLower(name)] = true
		out = append(out, namedSave{s.Slot, name, g})
	}
	return out, damaged, nil
}

func extractAll(path, dir string, overwrite bool) error {
	c, err := loadCard(path)
	if err != nil {
		return err
	}
	warnProblems(c)
	saves, damaged, err := allSaves(c)
	if err != nil {
		return err
	}
	var files []outFile
	for _, s := range saves {
		files = append(files, gciFile(s.slot, filepath.Join(dir, s.name), s.gci))
	}
	if len(files) > 0 {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := writeFiles(files, overwrite); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Exported %s to '%s'\n", plural(len(files), "save"), dir)
	if damaged > 0 {
		return fmt.Errorf("%s skipped", plural(damaged, "damaged save"))
	}
	return nil
}

func newInsertCmd() *cobra.Command {
	var slotStr string
	var overwrite bool
	cmd := &cobra.Command{
		Use:   "insert [-s N] [-o] CARD GCIFILE\n  gcmem insert [-o] CARD GCIFILE...",
		Short: "Import GCI files",
		Long: "Import one or more GCI files into a memory card image. The image is modified in\n" +
			"place.\n\n" +
			"Each save goes to the first empty slot. With one file, -s N picks slot N instead.\n" +
			"If the card already has the same save (the same game, maker and file name), it is\n" +
			"replaced where it is, since a card can't hold it twice. You are asked before any\n" +
			"save is replaced, unless --overwrite is given. A save that is already on the card\n" +
			"with the same contents is left alone.\n\n" +
			"With several files, answering no keeps the card's save, and the rest are still\n" +
			"imported. If any file can't be read, or the saves don't all fit, nothing is\n" +
			"imported.\n\n" +
			"F-Zero GX and Phantasy Star Online lock a save to its memory card. Those saves\n" +
			"are re-signed for this card.",
		Args: args(cobra.MinimumNArgs(2)),
		RunE: func(cmd *cobra.Command, a []string) error {
			slot := -1
			if cmd.Flags().Changed("slot") {
				var err error
				if slot, err = parseSlot(slotStr); err != nil {
					return err
				}
			}
			paths := expandGlobs(a[1:])
			if slot >= 0 && len(paths) > 1 {
				return usagef("--slot can only be used with one GCI file")
			}
			c, err := loadCard(a[0])
			if err != nil {
				return err
			}
			if err := checkWritable(c); err != nil {
				return fmt.Errorf("could not import to '%s': %w", a[0], err)
			}
			var gcis []*gcmem.GCI
			var bad []error
			from := map[string]string{} // which file each save is from
			for _, path := range paths {
				g, err := loadGCI(path)
				if err != nil {
					bad = append(bad, err)
					continue
				}
				id := g.Entry.Identity()
				if other, ok := from[id]; ok {
					bad = append(bad, fmt.Errorf("'%s' and '%s' are the same save, and a card can hold only one of them", other, path))
					continue
				}
				from[id] = path
				gcis = append(gcis, g)
			}
			if len(bad) > 0 {
				if len(paths) > 1 {
					return fmt.Errorf("nothing imported:\n%w", errors.Join(bad...))
				}
				return bad[0]
			}
			if len(gcis) == 1 {
				return putOne(cmd.Context(), c, a[0], gcis[0], slot, importing, overwrite)
			}
			return putAll(cmd.Context(), c, a[0], gcis, importing, overwrite)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&slotStr, "slot", "s", "", "write to slot `N` (0-126)")
	f.BoolVarP(&overwrite, "overwrite", "o", false, "replace saves without asking")
	return cmd
}

// expandGlobs expands patterns such as *.gci, which Windows shells leave to the
// program. The name of an existing file is never taken as a pattern.
func expandGlobs(paths []string) []string {
	var out []string
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			if m, _ := filepath.Glob(p); len(m) > 0 {
				out = append(out, m...)
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func newDefragCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "defrag CARD",
		Short: "Defragment a card",
		Long: "Defragment a memory card image, in place:\n" +
			"  - saves move up to the lowest slots, keeping their order\n" +
			"  - their data is packed from block 5 up, in slot order\n" +
			"  - free blocks are filled with 0xFF, which erases what is left of deleted saves\n" +
			"  - blocks marked used that belong to no save are freed\n\n" +
			"This is cosmetic: it doesn't make the card faster or give it more space (except\n" +
			"for any blocks freed in the last step).\n\n" +
			"The original file is first copied to CARD.bak, which must not exist yet.",
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, a []string) error {
			path := a[0]
			c, err := loadCard(path)
			if err != nil {
				return err
			}
			orig := append([]byte(nil), c.Data...)
			r, err := c.Defrag()
			if err != nil {
				return fmt.Errorf("could not defragment '%s': %w", path, err)
			}
			if !r.Changed {
				fmt.Fprintf(stdout, "'%s' is already defragmented\n", path)
				return nil
			}
			backup := path + ".bak"
			if err := writeBackup(path, backup, orig); err != nil {
				return err
			}
			if err := saveCard(c, path); err != nil {
				return err
			}
			for _, m := range r.Saves {
				if !m.Moved() {
					continue
				}
				slot := fmt.Sprint(m.OldSlot)
				if m.NewSlot != m.OldSlot {
					slot = fmt.Sprintf("%d -> %d", m.OldSlot, m.NewSlot)
				}
				fmt.Fprintf(stdout, "Slot %s '%s': blocks %s -> %s\n", slot, m.Name,
					blockRanges(m.OldBlocks), blockRange(m.NewFirst, m.NewFirst+len(m.OldBlocks)-1))
			}
			if r.Orphans > 0 {
				fmt.Fprintf(stdout, "Freed %s belonging to no save\n", plural(r.Orphans, "block"))
			}
			fmt.Fprintf(stdout, "Defragmented '%s': %s, %d free blocks erased (original saved as '%s')\n",
				path, plural(len(r.Saves), "save"), r.FreeBlocks, backup)
			return nil
		},
	}
}

// writeBackup writes data, the original contents of path, to backup with the
// same permissions. It never overwrites an existing file.
func writeBackup(path, backup string, data []byte) error {
	perm := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		perm = fi.Mode().Perm()
	}
	f, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("backup file '%s' already exists; move it away first", backup)
	}
	if err != nil {
		return fmt.Errorf("could not create backup: %w", err)
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		os.Remove(backup)
		return fmt.Errorf("could not write backup: %w", err)
	}
	return nil
}

func blockRange(first, last int) string {
	if first == last {
		return fmt.Sprint(first)
	}
	return fmt.Sprintf("%d-%d", first, last)
}

// blockRanges formats a chain as its runs of consecutive blocks, such as
// "40-42, 9".
func blockRanges(blocks []int) string {
	var parts []string
	for i := 0; i < len(blocks); {
		j := i
		for j+1 < len(blocks) && blocks[j+1] == blocks[j]+1 {
			j++
		}
		parts = append(parts, blockRange(blocks[i], blocks[j]))
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

func newFormatCmd() *cobra.Command {
	var size int
	var sjis, overwrite bool
	cmd := &cobra.Command{
		Use:   "format OUTFILE",
		Short: "Create an empty card",
		Long: "Create a new, empty (formatted) memory card image.\n\n" +
			"Sizes, in blocks: 59, 123, 251, 507, 1019 and 2043. The official cards hold 59,\n" +
			"251 and 1019. Use --sjis for a card for Japanese games.",
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, a []string) error {
			c, err := gcmem.New(size, sjis, time.Now())
			if err != nil {
				return usageError{err.Error()}
			}
			if _, err := os.Lstat(a[0]); err == nil && !overwrite {
				return fmt.Errorf("not replacing existing file '%s' (use --overwrite)", a[0])
			}
			if err := saveCard(c, a[0]); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Wrote empty %d-block memory card '%s'\n", size, a[0])
			return nil
		},
	}
	f := cmd.Flags()
	f.IntVar(&size, "size", 251, "card size in `BLOCKS`")
	f.BoolVar(&sjis, "sjis", false, "mark the card's text as Shift JIS (Japanese)")
	f.BoolVarP(&overwrite, "overwrite", "o", false, "replace an existing file")
	return cmd
}
