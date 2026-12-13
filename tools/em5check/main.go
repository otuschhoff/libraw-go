// SPDX-License-Identifier: LGPL-2.1-only

// Command em5check performs explicit, local-only validation of private E-M5 files.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	libraw "github.com/otuschhoff/libraw-go"
)

type sample struct {
	path     string
	rel      string
	metadata libraw.Metadata
	render   bool
}

type report struct {
	Files            int            `json:"files"`
	Modes            map[string]int `json:"capture_modes"`
	RawFiles         int64          `json:"raw_files_compared"`
	Samples          int64          `json:"exact_raw_samples"`
	Rendered         int64          `json:"rendered_parity_cases"`
	GoVersion        string         `json:"go_version"`
	Platform         string         `json:"platform"`
	DistinctRendered map[string]int `json:"distinct_representatives_per_mode"`
}

type nativeMetadata struct {
	Version  string     `json:"libraw_version"`
	Decoder  string     `json:"decoder"`
	CameraID string     `json:"camera_id"`
	Width    int        `json:"raw_width"`
	Height   int        `json:"raw_height"`
	Export   [4]int     `json:"export_region"`
	Crop     [4]int     `json:"inset_crop"`
	Bits     uint8      `json:"valid_bits"`
	Count    int        `json:"sample_count"`
	Black    float64    `json:"black"`
	CBlack   []float64  `json:"cblack"`
	WB       [4]float64 `json:"cam_mul"`
	Maximum  float64    `json:"maximum"`
	Errors   int        `json:"data_errors"`
}

const (
	opaqueAlpha16  = 65535
	em5CameraID    = "S0036"
	em5Width       = 4640
	em5Height      = 3472
	em5BitDepth    = 12
	em5ProgressMod = 100
)

func closeJoin(err *error, c io.Closer) {
	*err = errors.Join(*err, c.Close())
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "em5check:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, stderr io.Writer) (err error) {
	flags := flag.NewFlagSet("em5check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", "", "private photo directory; required, never downloaded")
	reference := flags.String("reference", "", "local pinned LibRaw 0.21.4 reference-export executable; required")
	all := flags.Bool("all", false, "compare every RAW plane, not only distinct representative originals")
	workers := flags.Int("workers", 2, "parallel checks (1..8); working limits apply per worker")
	perMode := flags.Int(
		"per-mode", 2,
		"maximum distinct originals per observed mode to render (at least 2); scarcity is reported, not certification",
	)
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if *root == "" || *reference == "" || flags.NArg() != 0 || *workers < 1 || *workers > 8 || *perMode < 2 {
		return errors.New("required: -root DIRECTORY -reference EXECUTABLE [-all] [-workers 1..8] [-per-mode N>=2]")
	}
	cases, result, err := inventory(ctx, *root, *perMode)
	if err != nil {
		return err
	}
	if !*all {
		cases = filterRendered(cases)
	}
	rootDir, err := os.OpenRoot(*root)
	if err != nil {
		return fmt.Errorf("open root %s: %w", *root, err)
	}
	defer closeJoin(&err, rootDir)
	temp, err := os.MkdirTemp("", "em5-private-check-")
	if err != nil {
		return fmt.Errorf("create scratch dir: %w", err)
	}
	// Only named per-worker scratch files are created; never remove a photo tree.
	defer func() { err = errors.Join(err, os.Remove(temp)) }()
	rawFiles, samples, rendered, err := runWorkers(ctx, rootDir, cases, *reference, temp, *workers, stderr)
	if err != nil {
		return err
	}
	result.RawFiles, result.Samples, result.Rendered = rawFiles, samples, rendered
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	return nil
}

func filterRendered(cases []sample) []sample {
	selected := cases[:0]
	for _, s := range cases {
		if s.render {
			selected = append(selected, s)
		}
	}
	return selected
}

type workerState struct {
	rootDir   *os.Root
	cases     []sample
	reference string
	temp      string
	stderr    io.Writer
	cancel    context.CancelFunc
	cursor    atomic.Int64
	rawCount  atomic.Int64
	total     atomic.Int64
	rendered  atomic.Int64
	mu        sync.Mutex
	firstErr  error
}

func (w *workerState) runWorker(ctx context.Context, worker int) {
	scratch := filepath.Join(w.temp, fmt.Sprintf("worker-%d.u16le", worker))
	for ctx.Err() == nil {
		i := int(w.cursor.Add(1) - 1)
		if i >= len(w.cases) {
			return
		}
		s := w.cases[i]
		n, checkErr := check(ctx, w.rootDir, s, w.reference, scratch)
		if checkErr != nil {
			w.recordError(s.path, checkErr)
			return
		}
		w.total.Add(int64(n))
		if s.render {
			w.rendered.Add(1)
		}
		if done := w.rawCount.Add(1); done%em5ProgressMod == 0 {
			w.mu.Lock()
			//nolint:errcheck // best-effort progress output to stderr
			_, _ = fmt.Fprintf(w.stderr, "verified %d/%d RAW planes\n", done, len(w.cases))
			w.mu.Unlock()
		}
	}
}

func (w *workerState) recordError(path string, checkErr error) {
	w.mu.Lock()
	if w.firstErr == nil {
		w.firstErr = fmt.Errorf("%s: %w", path, checkErr)
	}
	w.mu.Unlock()
	w.cancel()
}

func runWorkers(
	ctx context.Context, rootDir *os.Root, cases []sample, reference, temp string, workers int, stderr io.Writer,
) (rawFiles, samples, renderedCount int64, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	state := &workerState{
		rootDir:   rootDir,
		cases:     cases,
		reference: reference,
		temp:      temp,
		stderr:    stderr,
		cancel:    cancel,
	}
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() { state.runWorker(ctx, worker) })
	}
	wg.Wait()
	if state.firstErr != nil {
		return 0, 0, 0, state.firstErr
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("worker context: %w", err)
	}
	if state.rawCount.Load() != int64(len(cases)) {
		return 0, 0, 0, errors.New("incomplete RAW validation; refusing a partial success report")
	}
	return state.rawCount.Load(), state.total.Load(), state.rendered.Load(), nil
}

func inventory(ctx context.Context, root string, perMode int) (cases []sample, result report, err error) {
	result = report{
		Modes:     map[string]int{},
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return nil, result, fmt.Errorf("open root %s: %w", root, err)
	}
	defer closeJoin(&err, rootDir)

	selected := map[string]map[[32]byte]bool{}
	orientations := map[libraw.Orientation]bool{}
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, walkInErr error) error {
		if walkInErr != nil {
			return walkInErr
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("inventory context: %w", err)
		}
		if !d.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".orf") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("relative path %s: %w", path, err)
		}
		s, err := inspectSample(ctx, rootDir, rel, path, perMode, result.Modes, selected, orientations)
		if err != nil {
			return err
		}
		cases = append(cases, s)
		return nil
	})
	if walkErr != nil {
		return nil, result, fmt.Errorf("walk %s: %w", root, walkErr)
	}
	if len(cases) == 0 {
		return nil, result, errors.New("no private ORFs found; no checks silently skipped")
	}
	result.DistinctRendered = map[string]int{}
	for mode, hashes := range selected {
		result.DistinctRendered[mode] = len(hashes)
	}
	result.Files = len(cases)
	return cases, result, nil
}

func inspectSample(
	ctx context.Context, rootDir *os.Root, rel, path string, perMode int,
	modes map[string]int, selected map[string]map[[32]byte]bool, orientations map[libraw.Orientation]bool,
) (item sample, err error) {
	input, err := rootDir.Open(rel)
	if err != nil {
		return sample{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer closeJoin(&err, input)
	stat, err := input.Stat()
	if err != nil {
		return sample{}, fmt.Errorf("stat %s: %w", path, err)
	}
	file, err := libraw.Open(ctx, input, stat.Size(), libraw.OpenOptions{})
	if err != nil {
		return sample{}, fmt.Errorf("%s: %w", path, err)
	}
	defer closeJoin(&err, file)
	m := file.Metadata().Clone()
	if !isEvidencedEM5(m, file.Capabilities()) {
		return sample{}, fmt.Errorf("%s: outside evidenced E-M5 scope or missing operation capability: %+v", path, file.Capabilities())
	}
	mode := m.CaptureMode.Value
	modes[mode]++
	modeHashes := selected[mode]
	if modeHashes == nil {
		modeHashes = map[[32]byte]bool{}
		selected[mode] = modeHashes
	}
	render, err := shouldRenderSample(input, perMode, m.Orientation.Value, modeHashes, orientations)
	if err != nil {
		return sample{}, err
	}
	return sample{path: path, rel: rel, metadata: m, render: render}, nil
}

func isEvidencedEM5(m libraw.Metadata, caps libraw.Capabilities) bool {
	return m.NormalizedMake == "Olympus" && m.NormalizedModel == "E-M5" && m.CameraID.Value == em5CameraID &&
		m.Geometry.Width == em5Width && m.Geometry.Height == em5Height && m.BitDepth.Value == em5BitDepth &&
		m.Geometry.ActiveArea.Value == image.Rect(8, 8, 4616, 3464) &&
		m.CFA.Value == (libraw.CFA{{libraw.Red, libraw.Green1}, {libraw.Green2, libraw.Blue}}) &&
		caps.Raw.Available && caps.Render.Available && caps.Preview.Available
}

func shouldRenderSample(
	input io.Reader, perMode int, orientation libraw.Orientation,
	modeHashes map[[32]byte]bool, orientations map[libraw.Orientation]bool,
) (bool, error) {
	render := false
	if len(modeHashes) < perMode {
		h := sha256.New()
		if _, err := io.Copy(h, input); err != nil {
			return false, fmt.Errorf("hash input: %w", err)
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		if !modeHashes[sum] {
			modeHashes[sum] = true
			render = true
		}
	}
	if !orientations[orientation] {
		orientations[orientation] = true
		render = true
	}
	return render, nil
}

func check(ctx context.Context, rootDir *os.Root, s sample, reference, scratch string) (count int, err error) {
	defer func() {
		removeErr := os.Remove(scratch)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	native, err := runNativeReference(ctx, reference, s.path, scratch)
	if err != nil {
		return 0, err
	}
	input, err := rootDir.Open(s.rel)
	if err != nil {
		return 0, fmt.Errorf("open ORF: %w", err)
	}
	defer closeJoin(&err, input)
	info, err := input.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat ORF: %w", err)
	}
	file, err := libraw.Open(ctx, input, info.Size(), libraw.OpenOptions{})
	if err != nil {
		return 0, fmt.Errorf("open libraw: %w", err)
	}
	defer closeJoin(&err, file)
	if !reflect.DeepEqual(file.Metadata(), s.metadata) {
		return 0, errors.New("input metadata changed during validation")
	}
	raw, err := file.DecodeRaw(ctx)
	if err != nil {
		return 0, fmt.Errorf("decode raw: %w", err)
	}
	defer closeJoin(&err, raw)
	if err := verifyNativeMetadata(native, raw); err != nil {
		return 0, err
	}
	if err := compareGoldenSamples(ctx, scratch, raw); err != nil {
		return 0, err
	}
	if s.render {
		if err := parity(ctx, input, file, raw); err != nil {
			return 0, err
		}
	}
	return len(raw.Pixels), nil
}

func runNativeReference(ctx context.Context, reference, path, scratch string) (nativeMetadata, error) {
	//nolint:gosec // local developer tool invokes user-supplied pinned reference-export binary
	command := exec.CommandContext(ctx, reference, path, scratch)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	data, err := command.Output()
	if err != nil {
		return nativeMetadata{}, errors.Join(ctx.Err(), fmt.Errorf("independent local reference: %w: %s", err, &stderr))
	}
	var native nativeMetadata
	if err := json.Unmarshal(data, &native); err != nil {
		return nativeMetadata{}, fmt.Errorf("unmarshal reference metadata: %w", err)
	}
	return native, nil
}

func verifyNativeMetadata(native nativeMetadata, raw *libraw.RawImage) error {
	expectedExport := [4]int{0, 0, raw.Width, raw.Height}
	expectedCrop := [4]int{raw.ActiveArea.Min.X, raw.ActiveArea.Min.Y, raw.ActiveArea.Dx(), raw.ActiveArea.Dy()}
	if native.Version != "0.21.4-Release" || native.Decoder != "olympus_load_raw()" ||
		native.CameraID != em5CameraID || native.Errors != 0 || native.Width != raw.Width || native.Height != raw.Height ||
		native.Bits != raw.BitDepth || native.Count != len(raw.Pixels) || native.Export != expectedExport ||
		native.Crop != expectedCrop || len(native.CBlack) < 4 {
		return errors.New("independent decoder, geometry, crop, depth or initialized-region mismatch")
	}
	colorIndices := [2][2]int{{0, 1}, {3, 2}}
	for y := range 2 {
		for x := range 2 {
			color := colorIndices[y][x]
			gain := native.WB[color]
			if color == 3 && gain == 0 {
				gain = native.WB[1]
			}
			cal := raw.Calibration
			if math.Abs(cal.Black.Value[y][x]-(native.Black+native.CBlack[color])) > 1e-6 ||
				math.Abs(cal.WhiteBalance.Value[y][x]-gain) > 1e-6 || cal.White.Value[y][x] != native.Maximum {
				return errors.New("independent black/WB/white calibration mismatch")
			}
		}
	}
	return nil
}

func compareGoldenSamples(ctx context.Context, scratch string, raw *libraw.RawImage) (err error) {
	//nolint:gosec // scratch is a tool-created file inside os.MkdirTemp
	golden, err := os.Open(scratch)
	if err != nil {
		return fmt.Errorf("open reference samples: %w", err)
	}
	defer closeJoin(&err, golden)
	row := make([]byte, raw.Width*2)
	mismatches, maxError, first := 0, 0, -1
	for y := range raw.Height {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("compare samples context: %w", err)
		}
		if _, err := io.ReadFull(golden, row); err != nil {
			return fmt.Errorf("read reference row: %w", err)
		}
		for x := range raw.Width {
			i := y*raw.Width + x
			delta := int(raw.Pixels[i]) - int(binary.LittleEndian.Uint16(row[x*2:]))
			if delta < 0 {
				delta = -delta
			}
			if delta > 0 {
				mismatches++
				if first < 0 {
					first = i
				}
				maxError = max(maxError, delta)
			}
		}
	}
	var trailing [1]byte
	if n, readErr := golden.Read(trailing[:]); n != 0 || !errors.Is(readErr, io.EOF) {
		return errors.New("unexpected independent sample extent")
	}
	if mismatches != 0 {
		return fmt.Errorf("RAW mismatches=%d max_error=%d first=(%d,%d)", mismatches, maxError, first%raw.Width, first/raw.Width)
	}
	return nil
}

func parity(ctx context.Context, input *os.File, file *libraw.File, raw *libraw.RawImage) (err error) {
	if _, err := input.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek input: %w", err)
	}
	data, err := io.ReadAll(input)
	if err != nil {
		return fmt.Errorf("read input: %w", err)
	}
	before := sha256.Sum256(data)
	memory, err := libraw.Open(ctx, bytes.NewReader(data), int64(len(data)), libraw.OpenOptions{})
	if err != nil {
		return fmt.Errorf("open memory ORF: %w", err)
	}
	defer closeJoin(&err, memory)
	if !reflect.DeepEqual(memory.Metadata(), file.Metadata()) || memory.Capabilities() != file.Capabilities() {
		return errors.New("metadata/capability ReaderAt parity failure")
	}
	return checkOutputParity(ctx, file, memory, raw, data, before)
}

func checkOutputParity(
	ctx context.Context, file, memory *libraw.File, raw *libraw.RawImage, data []byte, before [32]byte,
) (err error) {
	preview, err := file.Preview(ctx)
	if err != nil {
		return fmt.Errorf("extract preview: %w", err)
	}
	defer closeJoin(&err, preview)
	otherPreview, err := memory.Preview(ctx)
	if err != nil {
		return fmt.Errorf("extract memory preview: %w", err)
	}
	defer closeJoin(&err, otherPreview)
	if !bytes.Equal(preview.JPEG, otherPreview.JPEG) || preview.Width != otherPreview.Width ||
		preview.Height != otherPreview.Height || preview.Orientation != otherPreview.Orientation ||
		!reflect.DeepEqual(preview.Diagnostics, otherPreview.Diagnostics) {
		return errors.New("preview ReaderAt parity failure")
	}
	otherRaw, err := memory.DecodeRaw(ctx)
	if err != nil {
		return fmt.Errorf("decode memory raw: %w", err)
	}
	defer closeJoin(&err, otherRaw)
	if !reflect.DeepEqual(rawData(raw), rawData(otherRaw)) {
		return errors.New("RAW ReaderAt parity failure")
	}
	rgb, err := libraw.Render(ctx, raw, libraw.RenderOptions{})
	if err != nil {
		return fmt.Errorf("render raw: %w", err)
	}
	defer closeJoin(&err, rgb)
	otherRGB, err := libraw.Render(ctx, otherRaw, libraw.RenderOptions{})
	if err != nil {
		return fmt.Errorf("render memory raw: %w", err)
	}
	defer closeJoin(&err, otherRGB)
	if !reflect.DeepEqual(rgb.NRGBA64, otherRGB.NRGBA64) {
		return errors.New("render ReaderAt parity failure")
	}
	return verifyRenderAndIsolation(raw, otherRaw, rgb, otherRGB, preview, otherPreview, data, before)
}

func verifyRenderAndIsolation(
	raw, otherRaw *libraw.RawImage, rgb, otherRGB *libraw.RenderedImage,
	preview, otherPreview *libraw.Preview, data []byte, before [32]byte,
) error {
	width, height := raw.ActiveArea.Dx(), raw.ActiveArea.Dy()
	if raw.Orientation >= libraw.OrientationLeftTop {
		width, height = height, width
	}
	if rgb.Rect != image.Rect(0, 0, width, height) {
		return errors.New("rendered crop/orientation shape mismatch")
	}
	for i := 6; i < len(rgb.Pix); i += 8 {
		if binary.BigEndian.Uint16(rgb.Pix[i:]) != opaqueAlpha16 {
			return errors.New("nonopaque rendering")
		}
	}
	if err := png.Encode(io.Discard, rgb); err != nil {
		return fmt.Errorf("encode PNG: %w", err)
	}
	otherRaw.Pixels[0] ^= 1
	otherRGB.Pix[0] ^= 1
	otherPreview.JPEG[0] ^= 1
	if raw.Pixels[0] == otherRaw.Pixels[0] || rgb.Pix[0] == otherRGB.Pix[0] ||
		preview.JPEG[0] == otherPreview.JPEG[0] || sha256.Sum256(data) != before {
		return errors.New("input mutation or result aliasing")
	}
	return nil
}

func rawData(raw *libraw.RawImage) libraw.RawImage {
	return libraw.RawImage{
		Pixels: raw.Pixels, Width: raw.Width, Height: raw.Height, Stride: raw.Stride,
		ActiveArea: raw.ActiveArea, CFA: raw.CFA, BitDepth: raw.BitDepth,
		Calibration: raw.Calibration, Orientation: raw.Orientation, Diagnostics: raw.Diagnostics,
	}
}
