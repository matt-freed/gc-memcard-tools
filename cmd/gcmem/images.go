package main

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func newExportImagesCmd() *cobra.Command {
	var all, frames, overwrite bool
	cmd := &cobra.Command{
		Use: "export-images [-f] [-o] CARD SLOT [DIR]\n" +
			"  gcmem export-images [-f] [-o] GCIFILE [DIR]\n" +
			"  gcmem export-images --all [-f] [-o] CARD [DIR]",
		Short: "Export banners and icons as pictures",
		Long: "Export the banner and icon that the console shows for a save, from SLOT of a\n" +
			"memory card image or from a GCI file. With --all, export those of every save on\n" +
			"the card. They go into DIR (created if needed), or into the current directory.\n\n" +
			"Files are named after the save's GCI file:\n" +
			"  NAME-banner.png  the banner, 96x32 pixels\n" +
			"  NAME-icon.png    the icon, 32x32 pixels, if it is a still picture\n" +
			"  NAME-icon.gif    the icon, if it is animated\n\n" +
			"GIF can't hold everything that an icon can: partly transparent pixels become\n" +
			"opaque or transparent, and a frame can have at most 255 colors. With --frames,\n" +
			"each frame of an animated icon is also written exactly, as NAME-icon-1.png and so\n" +
			"on.\n\n" +
			"Existing files are not replaced unless --overwrite is given; if any would be,\n" +
			"nothing is written.",
		Args: args(func(cmd *cobra.Command, a []string) error {
			if all {
				return cobra.RangeArgs(1, 2)(cmd, a)
			}
			return cobra.RangeArgs(1, 3)(cmd, a)
		}),
		RunE: func(cmd *cobra.Command, a []string) error {
			b, err := os.ReadFile(a[0])
			if err != nil {
				return err
			}
			c, cardErr := gcmem.Decode(b)
			var saves []namedSave
			dir, skipped := ".", 0
			switch {
			case all:
				if cardErr != nil {
					return fmt.Errorf("could not load memory card '%s': %w", a[0], cardErr)
				}
				if len(a) == 2 {
					dir = a[1]
				}
				warnProblems(c)
				if saves, skipped, err = allSaves(c); err != nil {
					return err
				}
			case cardErr == nil:
				if len(a) < 2 {
					return usagef("'%s' is a memory card, so give a SLOT or --all", a[0])
				}
				slot, err := parseSlot(a[1])
				if err != nil {
					return err
				}
				if len(a) == 3 {
					dir = a[2]
				}
				warnProblems(c)
				if _, err := saveAt(c, slot); err != nil {
					return err
				}
				g, err := c.Export(slot)
				if err != nil {
					return fmt.Errorf("could not read slot %d: %w", slot, err)
				}
				saves = []namedSave{{slot, g.Entry.ExportName(c.ShiftJIS()), g}}
			default:
				g, err := gcmem.ParseGCI(b)
				if err != nil {
					return fmt.Errorf("could not read '%s' as a memory card or GCI file: %w", a[0], err)
				}
				if len(a) == 3 {
					return usagef("'%s' is a GCI file, so it has no slots", a[0])
				}
				if len(a) == 2 {
					dir = a[1]
				}
				saves = []namedSave{{-1, g.Entry.ExportName(g.ShiftJIS()), g}}
			}

			var files []outFile
			for _, s := range saves {
				name := strings.TrimSuffix(s.name, ".gci")
				f, err := imageFiles(s.gci, filepath.Join(dir, name), frames)
				switch {
				case err != nil && !all:
					return fmt.Errorf("could not export pictures: %w", err)
				case err != nil:
					warnf("skipping slot %d '%s': %v", s.slot, name, err)
					skipped++
				case len(f) == 0:
					fmt.Fprintf(stdout, "'%s' has no pictures\n", name)
				}
				files = append(files, f...)
			}
			if len(files) > 0 {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			if err := writeFiles(files, overwrite); err != nil {
				return err
			}
			if skipped > 0 {
				return fmt.Errorf("%s skipped", plural(skipped, "damaged save"))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&all, "all", "a", false, "export the pictures of every save on the card")
	f.BoolVarP(&frames, "frames", "f", false, "also write each frame of an animated icon as a PNG")
	f.BoolVarP(&overwrite, "overwrite", "o", false, "replace existing files")
	return cmd
}

// imageFiles returns the picture files of a save, whose names start with base.
func imageFiles(g *gcmem.GCI, base string, frames bool) ([]outFile, error) {
	m, err := g.Images()
	if err != nil {
		return nil, err
	}
	var files []outFile
	add := func(suffix string, encode func(*bytes.Buffer) error) {
		var b bytes.Buffer
		err = errors.Join(err, encode(&b))
		path := base + suffix
		files = append(files, outFile{path, b.Bytes(), fmt.Sprintf("Wrote '%s'", path)})
	}
	if m.Banner != nil {
		add("-banner.png", func(b *bytes.Buffer) error { return png.Encode(b, m.Banner) })
	}
	switch {
	case len(m.Icon) == 1:
		add("-icon.png", func(b *bytes.Buffer) error { return png.Encode(b, m.Icon[0].Image) })
	case len(m.Icon) > 1:
		add("-icon.gif", func(b *bytes.Buffer) error { return m.WriteIconGIF(b) })
		for i, f := range m.Icon {
			if frames {
				add(fmt.Sprintf("-icon-%d.png", i+1), func(b *bytes.Buffer) error { return png.Encode(b, f.Image) })
			}
		}
	}
	return files, err
}
