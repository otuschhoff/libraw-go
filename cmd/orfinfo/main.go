// SPDX-License-Identifier: LGPL-2.1-only

// Command orfinfo writes deterministic, versioned JSON metadata/capabilities.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	libraw "github.com/otuschhoff/libraw-go"
)

func printStderr(w io.Writer, args ...any) {
	//nolint:errcheck // best-effort diagnostic output to stderr
	_, _ = fmt.Fprintln(w, args...)
}

func run(args []string, out, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "-h" || args[0] == "--help" {
		printStderr(stderr, "usage: orfinfo FILE.orf")
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return 0
		}
		return 2
	}
	if err := writeReport(args[0], out); err != nil {
		printStderr(stderr, err)
		return 1
	}
	return 0
}

func writeReport(path string, out io.Writer) (err error) {
	//nolint:gosec // CLI intentionally opens user-specified input ORF path
	input, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open input: %w", err)
	}
	defer func() {
		if closeErr := input.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close input: %w", closeErr)
		}
	}()
	info, err := input.Stat()
	if err != nil {
		return fmt.Errorf("stat input: %w", err)
	}
	file, err := libraw.Open(context.Background(), input, info.Size(), libraw.OpenOptions{})
	if err != nil {
		return fmt.Errorf("open ORF: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close ORF: %w", closeErr)
		}
	}()
	report := struct {
		SchemaVersion int
		Metadata      libraw.Metadata
		Capabilities  libraw.Capabilities
	}{1, file.Metadata(), file.Capabilities()}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	return nil
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
