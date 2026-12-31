package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func newInspectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "inspect COMMAND",
		Short: "Show the structure of a card or GCI file",
		Long: "Show the health, layout and decoded fields of a memory card image\n" +
			"('inspect raw'), or the contents of a GCI file ('inspect gci'). With -x, also\n" +
			"show the bytes.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, a []string) error {
			if len(a) > 0 {
				return usagef("unknown inspect command '%s'", a[0])
			}
			return helpOnly(cmd, a)
		},
	}
	cmd.AddCommand(newInspectRawCmd(), newInspectGCICmd())
	return cmd
}

var cardSections = []string{gcmem.SectionHeader, gcmem.SectionDir, gcmem.SectionBAT, gcmem.SectionData}

func newInspectRawCmd() *cobra.Command {
	var hex, allCopies bool
	var slotStr string
	cmd := &cobra.Command{
		Use:   "raw CARD [SECTION]",
		Short: "Show a memory card image's health, layout and fields",
		Long: "Show whether a memory card image is healthy, and how it is laid out.\n\n" +
			"With SECTION, show that section's decoded fields instead:\n" +
			"  header  block 0\n" +
			"  dir     blocks 1-2: the directory\n" +
			"  bat     blocks 3-4: the block allocation table\n" +
			"  data    the save data (only which blocks hold what, since its contents are\n" +
			"          up to each game)\n\n" +
			"With -s N, show only what belongs to the save in slot N: its directory entry,\n" +
			"its block allocation table entries and its data. SECTION narrows it further.\n\n" +
			"The card has two copies of the directory and of the block allocation table.\n" +
			"The copy that is not in use is only summarized, unless --all-copies is given.\n\n" +
			"With -x, also show the bytes. Without SECTION or -s that is the whole card. In\n" +
			"hex dumps, '*' stands for rows that repeat the one above. Offsets are from the\n" +
			"start of the image.\n\n" +
			"The exit status is 1 if the card is damaged.",
		Args:      args(cobra.RangeArgs(1, 2)),
		ValidArgs: cardSections,
		RunE: func(cmd *cobra.Command, a []string) error {
			only := ""
			if len(a) == 2 {
				only = a[1]
				if !slices.Contains(cardSections, only) {
					return usagef("unknown section '%s' (sections: %s)", only, strings.Join(cardSections, ", "))
				}
			}
			slot := -1
			if cmd.Flags().Changed("slot") {
				var err error
				if slot, err = parseSlot(slotStr); err != nil {
					return err
				}
				if only == gcmem.SectionHeader {
					return usagef("the header is not part of any save, so it can't be shown with -s")
				}
				if allCopies {
					return usagef("--all-copies can't be used with -s")
				}
			}
			c, err := loadCard(a[0])
			if err != nil {
				return err
			}

			overview := only == "" && slot < 0
			var sections []gcmem.Section
			if slot < 0 {
				sections = c.Sections()
			} else {
				if _, err := saveAt(c, slot); err != nil {
					return err
				}
				if sections, err = c.SaveSections(slot); err != nil {
					return err
				}
			}
			sections = slices.DeleteFunc(sections, func(s gcmem.Section) bool { return only != "" && s.Kind != only })

			if overview {
				printOverview(c, a[0], sections)
				suggestRepair(c, a[0])
			} else {
				warnProblems(c)
			}
			if !overview || hex || allCopies {
				// A blank line sets off sections that are more than a heading.
				hasBody := func(s gcmem.Section) bool {
					return (hex || s.Fields != nil) && (!s.Old || allCopies)
				}
				for i, s := range sections {
					if i == 0 && overview || i > 0 && (hasBody(s) || hasBody(sections[i-1])) {
						fmt.Fprintln(stdout)
					}
					if err := printSection(s, hex, allCopies); err != nil {
						return err
					}
				}
			}
			if len(c.Check().Errors) > 0 {
				return errSilent
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&hex, "hex", "x", false, "also show the bytes")
	f.StringVarP(&slotStr, "slot", "s", "", "show only what belongs to the save in slot `N` (0-126)")
	f.BoolVar(&allCopies, "all-copies", false, "also decode the older directory and block allocation table")
	return cmd
}

// printOverview prints a card's size, health and layout.
func printOverview(c *gcmem.Card, path string, sections []gcmem.Section) {
	fmt.Fprintf(stdout, "Card:   %s\n", path)
	size := fmt.Sprintf("%d blocks", c.UserBlocks())
	if free, err := c.FreeBlocks(); err == nil {
		size += fmt.Sprintf(" (%d free)", free)
	}
	fmt.Fprintf(stdout, "Size:   %s\n", size)
	r := c.Check()
	switch {
	case len(r.Errors) > 0:
		fmt.Fprintln(stdout, "Health: damaged, so it can't be modified")
	case len(r.Warnings) > 0:
		fmt.Fprintln(stdout, "Health: usable, with warnings")
	default:
		fmt.Fprintln(stdout, "Health: OK")
	}
	for _, p := range append(r.Errors, r.Warnings...) {
		fmt.Fprintf(stdout, "  - %s\n", p)
	}
	fmt.Fprintf(stdout, "\n%-17s  %-7s  %s\n", "Offsets", "Section", "Contents")
	for _, s := range sections {
		fmt.Fprintf(stdout, "%s  %-7s  %s\n", offsets(s), s.Kind, s.Label)
	}
}

func offsets(s gcmem.Section) string {
	return fmt.Sprintf("0x%06x-0x%06x", s.Offset, s.Offset+len(s.Data)-1)
}

// printSection prints a section's heading, then its fields, or its bytes if it
// has no known fields and hex is set. Copies that are not in use get only a
// heading unless allCopies is set.
func printSection(s gcmem.Section, hex, allCopies bool) error {
	fmt.Fprintf(stdout, "%s  %s\n", offsets(s), s.Label)
	switch {
	case s.Old && !allCopies:
		return nil
	case s.Fields != nil:
		return printFields(s.Fields, hex)
	case hex:
		return gcmem.HexdumpAt(stdout, s.Data, s.Offset)
	}
	return nil
}

// printFields prints decoded fields as an indented table: offset, size in
// bytes, name and meaning. With hex, each is followed by its bytes; a field with
// sub-fields has its bytes shown under them instead. Without hex, fields that
// have nothing to say are left out.
func printFields(fields []gcmem.Field, hex bool) error {
	var width func([]gcmem.Field, int) int
	width = func(fs []gcmem.Field, depth int) int {
		w := 0
		for _, f := range fs {
			w = max(w, 2*depth+len(f.Name), width(f.Fields, depth+1))
		}
		return w
	}
	w := width(fields, 0)
	var print func([]gcmem.Field, int) error
	print = func(fs []gcmem.Field, depth int) error {
		indent := strings.Repeat("  ", depth)
		for _, f := range fs {
			if !hex && f.Value == "" && len(f.Fields) == 0 {
				continue
			}
			line := fmt.Sprintf("  %s0x%06x %4d  %-*s  %s", indent, f.Offset, len(f.Data), w-2*depth, f.Name, f.Value)
			if _, err := fmt.Fprintln(stdout, strings.TrimRight(line, " ")); err != nil {
				return err
			}
			if len(f.Fields) > 0 {
				if err := print(f.Fields, depth+1); err != nil {
					return err
				}
				continue
			}
			if !hex {
				continue
			}
			var dump strings.Builder
			gcmem.HexdumpAt(&dump, f.Data, f.Offset)
			for line := range strings.Lines(dump.String()) {
				// Line the dump up under the field's name.
				if _, err := fmt.Fprintf(stdout, "  %s               %s", indent, line); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return print(fields, 0)
}

func newInspectGCICmd() *cobra.Command {
	var hex bool
	cmd := &cobra.Command{
		Use:   "gci GCIFILE",
		Short: "Show what a GCI file holds",
		Long: "Show what a GCI file holds, and the decoded fields of its 64-byte header.\n" +
			"With -x, also show the bytes of the header and of the save data. In hex dumps,\n" +
			"'*' stands for rows that repeat the one above.",
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, a []string) error {
			g, err := loadGCI(a[0])
			if err != nil {
				return err
			}
			e, sjis := &g.Entry, g.ShiftJIS()
			title, detail := e.Comments(g.Data, sjis)
			for _, l := range [][2]string{
				{"GCI file", a[0]},
				{"Title", title},
				{"Description", detail},
				{"File name", e.Filename(sjis)},
				{"Game code", e.GameCode()},
				{"Maker code", e.MakerCode()},
				{"Modified", e.Modified().Format(time.DateTime)},
				{"Permissions", e.Permissions()},
				{"Copies", fmt.Sprint(e.CopyCount())},
				{"Size", fmt.Sprintf("%s (%d bytes of data)", plural(e.BlockCount(), "block"), len(g.Data))},
			} {
				fmt.Fprintln(stdout, strings.TrimRight(fmt.Sprintf("%-12s %s", l[0]+":", l[1]), " "))
			}
			fmt.Fprintln(stdout, "\nHeader:")
			if err := printFields(gcmem.GCIFields(g.Bytes(), sjis), hex); err != nil || !hex {
				return err
			}
			fmt.Fprintln(stdout, "\nData (offsets from the start of the data):")
			return gcmem.HexdumpAt(stdout, g.Data, 0)
		},
	}
	cmd.Flags().BoolVarP(&hex, "hex", "x", false, "also show the bytes")
	return cmd
}
