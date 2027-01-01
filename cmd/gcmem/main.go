// Command gcmem manages raw GameCube memory card images and GCI save files.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// usageError marks errors in the command line, which exit with status 2.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return usageError{fmt.Sprintf(format, args...)}
}

// errSilent exits with an error status without printing anything more.
var errSilent = errors.New("")

// args wraps a cobra positional-argument check so failures count as usage
// errors.
func args(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, a []string) error {
		if err := check(cmd, a); err != nil {
			return usageError{err.Error()}
		}
		return nil
	}
}

// helpOnly makes a parent command print its help and fail with a usage error
// when run without a subcommand.
func helpOnly(cmd *cobra.Command, a []string) error {
	cmd.Help()
	return usageError{}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "gcmem",
		Short: "GameCube memory card tools",
		Long: "gcmem " + version + " - GameCube memory card tools\n\n" +
			"Inspect and edit raw memory card images (.raw), and move saves between them\n" +
			"and .gci files.",
		Version:           version,
		SilenceErrors:     true,
		SilenceUsage:      true,
		RunE:              helpOnly,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
	}
	root.SetVersionTemplate("gcmem {{.Version}}\n")
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return usageError{err.Error()}
	})
	root.AddCommand(
		newLsCmd(),
		newInspectCmd(),
		newShowImagesCmd(),
		newExtractCmd(),
		newExportImagesCmd(),
		newInsertCmd(),
		newCpCmd(),
		newRmCmd(),
		newMvCmd(),
		newRepairCmd(),
		newDefragCmd(),
		newFormatCmd(),
	)
	return root
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		// The first Ctrl-C cancels a prompt; a second one kills the program.
		<-ctx.Done()
		stop()
	}()

	root := newRootCmd()
	root.SetOut(stdout)
	cmd, err := root.ExecuteContextC(ctx)
	flushStdout()
	if err == nil {
		return exitOK
	}

	var uerr usageError
	isUsage := errors.As(err, &uerr) || strings.HasPrefix(err.Error(), "unknown command")
	if msg := err.Error(); msg != "" {
		fmt.Fprintln(os.Stderr, "Error:", msg)
		if isUsage {
			fmt.Fprintf(os.Stderr, "Run '%s --help' for usage.\n", cmd.CommandPath())
		}
	}
	if isUsage {
		return exitUsage
	}
	return exitError
}

func main() {
	os.Exit(run())
}
