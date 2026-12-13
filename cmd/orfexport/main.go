// SPDX-License-Identifier: LGPL-2.1-only

// Command orfexport demonstrates independent preview, sensor-code and PNG export.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	libraw "github.com/otuschhoff/libraw-go"
)

const (
	formatRaw     = "raw"
	formatPreview = "preview"
	formatPNG     = "png"
)

func printStderr(w io.Writer, args ...any) {
	//nolint:errcheck // best-effort diagnostic output to stderr
	_, _ = fmt.Fprintln(w, args...)
}

func closeJoin(err *error, c io.Closer) {
	*err = errors.Join(*err, c.Close())
}

func run(ctx context.Context, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("orfexport", flag.ContinueOnError)
	flags.SetOutput(stderr)
	format := flags.String("format", "", "raw (u16le), preview (original JPEG), or png (16-bit sRGB)")
	output := flags.String("output", "", "new output file; existing files are never replaced")
	allow := flags.Bool("allow-estimated-white", false, "explicitly permit estimated white levels for PNG rendering")
	ev := flags.Float64("exposure", 0, "linear exposure compensation in EV (PNG only)")
	preserve := flags.Bool("preserve-orientation", false, "retain sensor orientation (PNG only)")
	flags.Usage = func() {
		printStderr(stderr, "usage: orfexport -format raw|preview|png -output FILE [options] INPUT.orf")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 || *output == "" || (*format != formatRaw && *format != formatPreview && *format != formatPNG) ||
		(*format != formatPNG && (*allow || *ev != 0 || *preserve)) {
		flags.Usage()
		return 2
	}
	if err := export(ctx, flags.Arg(0), *output, *format, libraw.RenderOptions{
		AllowEstimatedWhite: *allow, ExposureEV: *ev, PreserveOrientation: *preserve,
	}); err != nil {
		printStderr(stderr, "orfexport:", err)
		return 1
	}
	return 0
}

func export(ctx context.Context, path, output, format string, opts libraw.RenderOptions) (err error) {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", libraw.ErrInvalidOptions)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("export context: %w", err)
	}
	//nolint:gosec // CLI intentionally opens user-specified input ORF path
	input, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open input: %w", err)
	}
	defer closeJoin(&err, input)
	info, err := input.Stat()
	if err != nil {
		return fmt.Errorf("stat input: %w", err)
	}
	file, err := libraw.Open(ctx, input, info.Size(), libraw.OpenOptions{})
	if err != nil {
		return fmt.Errorf("open ORF: %w", err)
	}
	defer closeJoin(&err, file)
	if format == formatPreview {
		return exportPreview(ctx, file, output)
	}
	return exportRawOrPNG(ctx, file, output, format, opts)
}

func exportPreview(ctx context.Context, file *libraw.File, output string) (err error) {
	preview, err := file.Preview(ctx)
	if err != nil {
		return fmt.Errorf("extract preview: %w", err)
	}
	defer closeJoin(&err, preview)
	return publish(ctx, output, func(w io.Writer) error {
		if _, err := io.Copy(w, bytes.NewReader(preview.JPEG)); err != nil {
			return fmt.Errorf("write preview: %w", err)
		}
		return nil
	})
}

func exportRawOrPNG(ctx context.Context, file *libraw.File, output, format string, opts libraw.RenderOptions) (err error) {
	raw, err := file.DecodeRaw(ctx)
	if err != nil {
		return fmt.Errorf("decode raw: %w", err)
	}
	defer closeJoin(&err, raw)
	if format == formatRaw {
		return publish(ctx, output, func(w io.Writer) error { return writeRaw(ctx, w, raw) })
	}
	rgb, err := libraw.Render(ctx, raw, opts)
	if err != nil {
		return fmt.Errorf("render PNG: %w", err)
	}
	defer closeJoin(&err, rgb)
	return publish(ctx, output, func(w io.Writer) error {
		if err := png.Encode(w, rgb); err != nil {
			return fmt.Errorf("encode PNG: %w", err)
		}
		return nil
	})
}

func writeRaw(ctx context.Context, out io.Writer, raw *libraw.RawImage) error {
	row := make([]byte, raw.Width*2)
	for y := range raw.Height {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("write raw context: %w", err)
		}
		for x := range raw.Width {
			binary.LittleEndian.PutUint16(row[x*2:], raw.Pixels[y*raw.Stride+x])
		}
		n, err := out.Write(row)
		if err != nil {
			return fmt.Errorf("write raw row: %w", err)
		}
		if n != len(row) {
			return io.ErrShortWrite
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("write raw context: %w", err)
	}
	return nil
}

type contextWriter struct {
	ctx context.Context
	out io.Writer
}

func (w contextWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, fmt.Errorf("write context: %w", err)
	}
	n, err := w.out.Write(data)
	if err != nil {
		return n, fmt.Errorf("write output: %w", err)
	}
	return n, nil
}

// Link only after successful write/close: publication is atomic and never
// replaces an existing destination on the supported Linux/macOS filesystems.
func publish(ctx context.Context, path string, write func(io.Writer) error) (err error) {
	temp, err := os.CreateTemp(filepath.Dir(path), ".orfexport-*")
	if err != nil {
		return fmt.Errorf("create temp output: %w", err)
	}
	defer func() { err = errors.Join(err, os.Remove(temp.Name())) }()
	writeErr := write(contextWriter{ctx: ctx, out: temp})
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return fmt.Errorf("finalize temp output: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("publish context: %w", err)
	}
	if err := os.Link(temp.Name(), path); err != nil {
		return fmt.Errorf("link output: %w", err)
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}
