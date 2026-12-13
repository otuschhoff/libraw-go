// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import (
	"context"
	"encoding/binary"

	"github.com/otuschhoff/libraw-go/internal/bounded"
)

// rawResources checks explicit per-call buffers. Shared Budget accounting also
// retains File metadata and other live results, but not Go runtime RSS.
// The diagnostic allowance covers each slice
// element (three strings) on both 32- and 64-bit platforms.
func (f *File) rawResources() (pixels, rowBytes, diagnostics int, err error) {
	diagnostics = len(f.metadata.Diagnostics)
	if !f.metadata.Geometry.ActiveArea.Present() {
		diagnostics++
	}
	diagnosticBytes, err := bounded.Mul(uint64(diagnostics), reserveDiagnosticElem)
	if err != nil {
		return 0, 0, 0, err
	}
	working, err := bounded.Add(f.plan.outputBytes, f.plan.scratchBytes)
	if err != nil {
		return 0, 0, 0, err
	}
	working, err = bounded.Add(working, diagnosticBytes)
	if err != nil {
		return 0, 0, 0, err
	}
	if working > f.limits.workingBytes() {
		return 0, 0, 0, &Error{
			Op: opDecodeRaw, Kind: ErrLimitExceeded, Layout: f.plan.layout,
			Detail: "output plane, codec scratch and diagnostics exceed working buffer quota",
		}
	}
	pixels, err = bounded.Int(f.plan.outputBytes / 2)
	if err != nil {
		return 0, 0, 0, err
	}
	// Check bytes as well as uint16 elements before a platform allocation.
	if _, err := bounded.Int(f.plan.outputBytes); err != nil {
		return 0, 0, 0, err
	}
	rowBytes, err = bounded.Int(f.plan.scratchBytes)
	return pixels, rowBytes, diagnostics, err
}

func (f *File) decodeWithReservation(
	ctx context.Context, fill func(pixels []uint16, scratch []byte) error,
) (*RawImage, error) {
	count, scratchBytes, diagnosticCount, err := f.rawResources()
	if err != nil {
		return nil, err
	}
	account, err := f.reserveRaw()
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			account.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, &Error{Op: opDecodeRaw, Cause: err}
	}
	pixels := make([]uint16, count)
	scratch := make([]byte, scratchBytes)
	if err := fill(pixels, scratch); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, &Error{Op: opDecodeRaw, Cause: err, Layout: f.plan.layout}
	}
	raw := f.rawImage(pixels, diagnosticCount)
	account.Release(f.plan.scratchBytes)
	raw.budget, raw.account = f.budget, account
	raw.owner = f.owner
	raw.owner.retain()
	success = true
	return raw, nil
}

func (f *File) decodeWord(ctx context.Context) (*RawImage, error) {
	return f.decodeWithReservation(ctx, func(pixels []uint16, row []byte) error {
		source := f.source.WithContext(ctx)
		for _, strip := range f.plan.strips {
			if err := f.decodeWordStrip(ctx, source, strip, row, pixels); err != nil {
				return err
			}
		}
		return nil
	})
}

func (f *File) decodeWordStrip(
	ctx context.Context, source *bounded.Reader, strip stripPlan, row []byte, pixels []uint16,
) error {
	for y := range strip.rows {
		if err := ctx.Err(); err != nil {
			return &Error{Op: opDecodeRaw, Cause: err, Layout: f.plan.layout}
		}
		//nolint:gosec // strip offset and rowBytes are validated against file size in makePlan
		offset := strip.offset + int64(y*f.plan.rowBytes)
		if err := source.ReadAt(row, offset); err != nil {
			position := offset
			return &Error{Op: "decode raw row", Cause: err, Offset: &position, Layout: f.plan.layout}
		}
		//nolint:gosec // total pixel count is validated by bounded.Int in rawResources
		start := int((strip.row + y) * uint64(f.plan.width))
		output := pixels[start : start+f.plan.width]
		for x := range output {
			if x&cancelCheckMask == 0 {
				if err := ctx.Err(); err != nil {
					return &Error{Op: opDecodeRaw, Cause: err}
				}
			}
			output[x] = binary.LittleEndian.Uint16(row[x*2:]) >> f.plan.rightShift
		}
	}
	return nil
}

func (f *File) reserveRaw() (*bounded.Account, error) {
	_, account, err := operationAccount(f.budget, f.limits.WorkingBytes)
	if err != nil {
		return nil, err
	}
	// rawResources checked the overflow-safe sum and platform allocation sizes.
	diagnostics := len(f.metadata.Diagnostics)
	if !f.metadata.Geometry.ActiveArea.Present() {
		diagnostics++
	}
	if err := account.Reserve(f.plan.outputBytes + f.plan.scratchBytes + uint64(diagnostics)*reserveDiagnosticElem); err != nil {
		return nil, err
	}
	return account, nil
}

func (f *File) rawImage(pixels []uint16, diagnosticCount int) *RawImage {
	m := f.metadata
	diagnostics := make([]Diagnostic, diagnosticCount)
	copy(diagnostics, m.Diagnostics)
	if !m.Geometry.ActiveArea.Present() {
		diagnostics[len(diagnostics)-1] = Diagnostic{
			Code:    "active-area-unavailable",
			Message: "no verified active crop; all decoded sensor pixels are retained",
			Source:  "raw geometry",
		}
	}
	return &RawImage{
		Pixels: pixels, Width: f.plan.width, Height: f.plan.height, Stride: f.plan.width,
		ActiveArea: m.Geometry.ActiveArea.Value, CFA: f.plan.cfa, BitDepth: f.plan.bits,
		Calibration: m.Calibration, Orientation: m.Orientation.Value, Diagnostics: diagnostics,
	}
}
