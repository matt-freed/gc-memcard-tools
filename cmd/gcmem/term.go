package main

// Terminal helpers

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// stdout is where commands print their output. It is buffered unless it is a
// terminal; flushStdout must run before exiting.
var stdout = newStdout()

func newStdout() *bufio.Writer {
	if isTerminal(os.Stdout) {
		return bufio.NewWriterSize(os.Stdout, 1) // effectively unbuffered
	}
	return bufio.NewWriter(os.Stdout)
}

func flushStdout() { stdout.Flush() }

func warnf(format string, a ...any) {
	flushStdout() // keep the order when both go to the same place
	fmt.Fprintf(os.Stderr, "Warning: "+format+"\n", a...)
}

// stdin is shared by all questions, so that piped answers aren't lost between
// them.
var stdin = bufio.NewReader(os.Stdin)

// ask asks a yes/no question on stderr; an empty line means no. It returns
// errCancelled if there is no answer, or on Ctrl-C.
func ask(ctx context.Context, question string) (bool, error) {
	flushStdout()
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	answer := make(chan string, 1)
	go func() {
		line, _ := stdin.ReadString('\n')
		answer <- line
	}()
	select {
	case line := <-answer:
		if line == "" { // end of input
			fmt.Fprintln(os.Stderr)
			return false, errCancelled
		}
		return strings.HasPrefix(line, "y") || strings.HasPrefix(line, "Y"), nil
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr)
		return false, errCancelled
	}
}

// confirm is ask, with no answer taken as no.
func confirm(ctx context.Context, question string) bool {
	yes, err := ask(ctx, question)
	return yes && err == nil
}

func parseSlot(s string) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v >= gcmem.NumSlots {
		return 0, usagef("invalid slot '%s' (expected 0-%d)", s, gcmem.NumSlots-1)
	}
	return v, nil
}
