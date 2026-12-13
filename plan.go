// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/otuschhoff/libraw-go/internal/bounded"
	"github.com/otuschhoff/libraw-go/internal/tiff"
)

type stripPlan struct {
	offset int64
	length uint64
	row    uint64
	rows   uint64
}

// Plans are private, immutable, and independent of temporary TIFF entry buffers.
// Layout recognition is not a promise that a pixel decoder is implemented.
type decodePlan struct {
	layout        string
	strips        []stripPlan
	width, height int
	bits          uint8
	rightShift    uint8
	outputBytes   uint64
	scratchBytes  uint64
	geometry      Geometry
	cfa           CFA
	storageBits   uint8
	byteOrder     binary.ByteOrder
	bitOrder      string
	headerBytes   uint8
	rowBytes      uint64
}

func (p *parser) makePlan(d directory) (decodePlan, string, error) {
	m := p.metadata
	plan := decodePlan{
		width: m.Geometry.Width, height: m.Geometry.Height,
		bits: m.BitDepth.Value, geometry: m.Geometry, cfa: m.CFA.Value,
	}
	w, err := bounded.Uint64(int64(plan.width))
	if err != nil {
		return plan, "", err
	}
	h, err := bounded.Uint64(int64(plan.height))
	if err != nil {
		return plan, "", err
	}
	pixels, err := bounded.Mul(w, h)
	if err != nil {
		return plan, "", err
	}
	output, err := bounded.Mul(pixels, 2)
	if err != nil {
		return plan, "", err
	}
	plan.outputBytes = output
	if _, err := bounded.Int(output); err != nil {
		return plan, "", err
	}
	// No pixel allocation is performed here. DecodeRaw enforces the operation's
	// output, scratch and diagnostic storage quota before allocating.
	strips, word, reason, err := p.planStrips(d, plan.width, plan.height)
	if err != nil || reason != "" {
		return plan, reason, err
	}
	plan.strips = strips
	if reason, err := p.validateRawEncoding(d); err != nil || reason != "" {
		return plan, reason, err
	}
	plan.storageBits, plan.byteOrder = 16, binary.LittleEndian
	return p.selectLayout(plan, word)
}

func (p *parser) planStrips(d directory, width, height int) ([]stripPlan, bool, string, error) {
	offsets, hasOffsets := d.entries[tagStripOffsets]
	counts, hasCounts := d.entries[tagStripByteCounts]
	rowsEntry, hasRows := d.entries[tagRowsPerStrip]
	if hasOffsets != hasCounts {
		return nil, false, "", corrupt("strip descriptors", "incomplete offset/byte-count pair")
	}
	tiles, hasTiles := d.entries[tagTileOffsets]
	tileCounts, hasTileCounts := d.entries[tagTileByteCounts]
	if hasTiles != hasTileCounts {
		return nil, false, "", corrupt("tile descriptors", "incomplete offset/byte-count pair")
	}
	if hasTiles {
		if hasOffsets {
			return nil, false, "", corrupt("raw organization", "both strip and tile payload descriptors")
		}
		if err := p.payloadExtents(tiles, tileCounts); err != nil {
			return nil, false, "", err
		}
		return nil, false, "unsupported raw organization: tiled reconstruction is deferred", nil
	}
	if !hasOffsets {
		return nil, false, "unsupported raw organization: no evidenced payload descriptors", nil
	}
	if err := p.payloadExtents(offsets, counts); err != nil {
		return nil, false, "", err
	}
	if !hasRows {
		return nil, false, "", corrupt("strip descriptors", "missing rows per strip")
	}
	return p.buildStripPlans(offsets, counts, rowsEntry, width, height)
}

func (p *parser) buildStripPlans(offsets, counts, rowsEntry tiff.Entry, width, height int) ([]stripPlan, bool, string, error) {
	if offsets.Type != tiff.Long || counts.Type != tiff.Long || offsets.Count != counts.Count {
		return nil, false, "", badEntry(offsets, "strip offsets/counts require equal LONG arrays")
	}
	rows, err := scalar(rowsEntry, tiff.Short, tiff.Long)
	if err != nil {
		return nil, false, "", err
	}
	if rows == 0 {
		return nil, false, "", badEntry(rowsEntry, "zero rows per strip")
	}
	h, err := bounded.Uint64(int64(height))
	if err != nil {
		return nil, false, "", err
	}
	expected := (h + rows - 1) / rows
	if uint64(offsets.Count) != expected {
		return nil, false, "", badEntry(offsets, "strip count does not cover rows exactly")
	}
	if err := p.reader.Reserve(uint64(offsets.Count) * reserveStripPlan); err != nil {
		return nil, false, "", err
	}
	strips := make([]stripPlan, offsets.Count)
	word := true
	for i := range offsets.Count {
		if err := p.source.Check(); err != nil {
			return nil, false, "", err
		}
		strip, isWord, err := p.readStripEntry(offsets, counts, i, rows, width, height)
		if err != nil {
			return nil, false, "", err
		}
		strips[i] = strip
		if !isWord {
			word = false
		}
		// Initial evidence covers physically contiguous logical strips. Other
		// orders/gaps remain metadata-only; never concatenate on assumption.
		if i > 0 {
			previous := strips[i-1]
			if nonNegUint64(strip.offset) != nonNegUint64(previous.offset)+previous.length {
				word = false
			}
		}
	}
	return strips, word, "", nil
}

func (p *parser) readStripEntry(offsets, counts tiff.Entry, idx uint32, rows uint64, width, height int) (stripPlan, bool, error) {
	offset, err := offsets.Uint(idx)
	if err != nil {
		return stripPlan{}, false, err
	}
	length, err := counts.Uint(idx)
	if err != nil {
		return stripPlan{}, false, err
	}
	if offset < 8 || length == 0 {
		return stripPlan{}, false, badEntry(offsets, "strip overlaps header or has zero byte count")
	}
	off64, err := bounded.Int64(offset)
	if err != nil {
		return stripPlan{}, false, err
	}
	if err := p.source.Extent(off64, length); err != nil {
		return stripPlan{}, false, err
	}
	row := uint64(idx) * rows
	stripRows := min(rows, nonNegUint64(int64(height))-row)
	isWord := length == nonNegUint64(int64(width))*stripRows*2
	return stripPlan{offset: off64, length: length, row: row, rows: stripRows}, isWord, nil
}

func (p *parser) validateRawEncoding(d directory) (string, error) {
	bits, err := scalar(d.entries[tagBitsPerSample], tiff.Short)
	if err != nil {
		return "", err
	}
	compression, err := scalar(d.entries[tagCompression], tiff.Short)
	if err != nil {
		return "", err
	}
	photo, err := scalar(d.entries[tagPhotometric], tiff.Short)
	if err != nil {
		return "", err
	}
	if bits != 16 || compression != 1 || photo != 1 || p.validBits != 12 || !p.metadata.CFA.Present() {
		return "unsupported raw encoding: evidenced 16-bit container, compression=1, 12 valid bits and Bayer CFA required", nil
	}
	for _, control := range []struct {
		tag  uint16
		typ  tiff.Type
		name string
	}{
		{tagFillOrder, tiff.Short, "FillOrder"},
		{tagPlanarConfiguration, tiff.Short, "PlanarConfiguration"},
		{tagPredictor, tiff.Short, "Predictor"},
		{tagSampleFormat, tiff.Short, "SampleFormat"},
		{tagImageDepth, tiff.Long, "ImageDepth"},
	} {
		entry, ok := d.entries[control.tag]
		if !ok {
			continue
		}
		value, err := scalar(entry, control.typ)
		if err != nil {
			return "", err
		}
		if value != 1 {
			return fmt.Sprintf("unsupported raw encoding: %s=%d (only default 1 is evidenced)", control.name, value), nil
		}
	}
	return "", nil
}

func (p *parser) isSupportedCaptureMode(model, identity string, plan decodePlan) (em5 bool, ok bool) {
	expectedMode := modeSingle
	if model == "E-1" {
		expectedMode = modeE1Single
	}
	em5 = model == modelEM5 && identity == cameraIDEM5 &&
		plan.width == 4640 && plan.height == 3472 && em5CaptureMode(p.mode)
	e410Burst := model == modelE410 && p.mode == modeE410Burst
	return em5, p.mode == expectedMode || e410Burst || em5
}

func (p *parser) selectLayout(plan decodePlan, word bool) (decodePlan, string, error) {
	m := p.metadata
	model, identity := m.NormalizedModel, p.cameraID
	if m.NormalizedMake != makeOlympus {
		return plan, "unsupported camera make; no evidenced layout selector", nil
	}
	em5, supportedMode := p.isSupportedCaptureMode(model, identity, plan)
	if !supportedMode {
		return plan, "unsupported capture mode; only fixture-evidenced single stored Bayer frames are planned", nil
	}
	isWordModel := (model == "E-1" && identity == "D4040") || (model == "E-400" && identity == "S0009")
	if p.makerForm == makerFormOlymp && isWordModel && word {
		return p.selectWordLayout(plan)
	}
	isLegacyModel := (model == modelE410 && identity == "S0013") || (model == "E-510" && identity == "S0010") || em5
	if p.makerForm == makerFormOlympus && isLegacyModel && len(plan.strips) == 1 && !word {
		return p.selectLegacyLayout(plan)
	}
	return plan, "unsupported model/identity, MakerNote variant, or strip layout; no camera-name-only decoder guess", nil
}

func (p *parser) selectWordLayout(plan decodePlan) (decodePlan, string, error) {
	if p.metadata.CFA.Value != (CFA{{Green1, Red}, {Blue, Green2}}) {
		return plan, "unsupported raw CFA for evidenced word layout", nil
	}
	plan.layout, plan.rightShift = layoutWord16LEHigh12, 4
	plan.rowBytes = nonNegUint64(int64(plan.width)) * 2
	plan.scratchBytes = plan.rowBytes
	return plan, "identified " + layoutWord16LEHigh12, nil
}

func (p *parser) selectLegacyLayout(plan decodePlan) (decodePlan, string, error) {
	if plan.width%2 != 0 {
		return plan, "unsupported odd coded width for evidenced legacy predictive layout", nil
	}
	if p.metadata.CFA.Value != (CFA{{Red, Green1}, {Green2, Blue}}) {
		return plan, "unsupported raw CFA for evidenced predictive layout", nil
	}
	var prefix [7]byte
	if plan.strips[0].length < uint64(len(prefix)) {
		return plan, "", corrupt("legacy raw prefix", "compressed strip shorter than prefix")
	}
	if err := p.source.ReadAt(prefix[:], plan.strips[0].offset); err != nil {
		return plan, "", err
	}
	if !bytes.Equal(prefix[:], []byte{0, 0, 0, 0, 1, 0, 0}) {
		return plan, "unsupported compressed prefix; newer parameterized codecs are not legacy predictive", nil
	}
	plan.layout = layoutLegacyPredictive12
	plan.headerBytes, plan.bitOrder = 7, "MSB-first"
	plan.scratchBytes = legacyBufferBytes
	return plan, "identified " + layoutLegacyPredictive12, nil
}

func em5CaptureMode(mode string) bool {
	switch mode {
	case modeSingle,
		"SpecialMode=2 1 0;DriveMode=5 3 1", "SpecialMode=2 1 0;DriveMode=5 4 1",
		"SpecialMode=2 1 0;DriveMode=5 5 1", "SpecialMode=2 2 0;DriveMode=5 4 1",
		"SpecialMode=2 2 0;DriveMode=5 5 1", "SpecialMode=2 3 0;DriveMode=5 5 1":
		return true
	}
	for i := 1; i <= 14; i++ {
		if mode == fmt.Sprintf("SpecialMode=2 %d 0;DriveMode=1 %d 0", i, i) {
			return true
		}
	}
	for i := 1; i <= 5; i++ {
		if mode == fmt.Sprintf("SpecialMode=2 %d 0;DriveMode=5 %d 1", i, i) {
			return true
		}
	}
	return false
}

func (p *parser) payloadExtents(offsets, counts tiff.Entry) error {
	if offsets.Type != tiff.Long || counts.Type != tiff.Long || offsets.Count != counts.Count {
		return badEntry(offsets, "payload offsets/counts require equal LONG arrays")
	}
	if err := p.reader.Reserve(uint64(offsets.Count) * reserveStripPlan); err != nil {
		return err
	}
	spans := make([]fileExtent, offsets.Count)
	for i := range offsets.Count {
		if err := p.source.Check(); err != nil {
			return err
		}
		span, err := p.validatePayloadSpan(offsets, counts, i)
		if err != nil {
			return err
		}
		spans[i] = span
	}
	if err := p.sortExtents(spans); err != nil {
		return err
	}
	for i := 1; i < len(spans); i++ {
		if err := p.source.Check(); err != nil {
			return err
		}
		if spans[i].overlaps(spans[i-1]) {
			return badEntry(offsets, "overlapping payload extents")
		}
	}
	return nil
}

func (p *parser) validatePayloadSpan(offsets, counts tiff.Entry, idx uint32) (fileExtent, error) {
	offset, err := offsets.Uint(idx)
	if err != nil {
		return fileExtent{}, err
	}
	count, err := counts.Uint(idx)
	if err != nil {
		return fileExtent{}, err
	}
	if offset < 8 || count == 0 {
		return fileExtent{}, badEntry(offsets, "payload overlaps header or has zero byte count")
	}
	off64, err := bounded.Int64(offset)
	if err != nil {
		return fileExtent{}, err
	}
	if err := p.source.Extent(off64, count); err != nil {
		return fileExtent{}, err
	}
	span := fileExtent{offset: off64, length: count}
	if err := p.checkExtentsOverlap(offsets, span, p.tables, "payload overlaps a parsed directory table"); err != nil {
		return fileExtent{}, err
	}
	if err := p.checkExtentsOverlap(offsets, span, p.values, "payload overlaps materialized metadata"); err != nil {
		return fileExtent{}, err
	}
	for _, preview := range p.previews {
		if err := p.source.Check(); err != nil {
			return fileExtent{}, err
		}
		if span.overlaps(fileExtent{offset: preview.offset, length: preview.length}) {
			return fileExtent{}, badEntry(offsets, "raw payload overlaps an embedded JPEG extent")
		}
	}
	return span, nil
}

func (p *parser) checkExtentsOverlap(entry tiff.Entry, span fileExtent, extents []fileExtent, detail string) error {
	for _, ext := range extents {
		if err := p.source.Check(); err != nil {
			return err
		}
		if span.overlaps(ext) {
			return badEntry(entry, detail)
		}
	}
	return nil
}

// Bottom-up merge sorting permits cancellation during large descriptor sorts.
// The two 16-byte arrays fit the pre-reserved 64-byte-per-descriptor allowance.
func (p *parser) sortExtents(spans []fileExtent) error {
	if err := p.source.Check(); err != nil {
		return err
	}
	if len(spans) < 2 {
		return p.source.Check()
	}
	scratch := make([]fileExtent, len(spans))
	from, to := spans, scratch
	for width := 1; width < len(spans); width *= 2 {
		for start := 0; start < len(spans); start += 2 * width {
			middle, end := min(start+width, len(spans)), min(start+2*width, len(spans))
			if err := p.mergeExtentRun(from, to, start, middle, end); err != nil {
				return err
			}
		}
		from, to = to, from
	}
	for i := range spans {
		if i&cancelCheckMask == 0 {
			if err := p.source.Check(); err != nil {
				return err
			}
		}
		spans[i] = from[i]
	}
	return p.source.Check()
}

func (p *parser) mergeExtentRun(from, to []fileExtent, start, middle, end int) error {
	left, right := start, middle
	for i := start; i < end; i++ {
		if i&cancelCheckMask == 0 {
			if err := p.source.Check(); err != nil {
				return err
			}
		}
		if left < middle && (right == end || from[left].offset <= from[right].offset) {
			to[i], left = from[left], left+1
		} else {
			to[i], right = from[right], right+1
		}
	}
	return nil
}
