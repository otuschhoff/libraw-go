// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import (
	"encoding/binary"
	"fmt"
	"image"
	"slices"
	"strings"

	"github.com/otuschhoff/libraw-go/internal/bounded"
	"github.com/otuschhoff/libraw-go/internal/tiff"
)

type directory struct {
	entries map[uint16]tiff.Entry
	offset  int64
	depth   int64
	next    uint32
}

type parser struct {
	source     *bounded.Reader
	reader     *tiff.Reader
	limits     Limits
	visited    map[int64]bool
	images     []directory
	metadata   Metadata
	previews   []previewPlan
	makerForm  string
	cameraID   string
	validBits  uint64
	crop       [4]uint64
	cropFields int
	black      [4]uint64
	hasBlack   bool
	wb         [2]uint64
	hasWB      bool
	mode       string
	tables     []fileExtent
	values     []fileExtent
}

type fileExtent struct {
	offset int64
	length uint64
}

func (a fileExtent) overlaps(b fileExtent) bool {
	if a.offset < 0 || b.offset < 0 {
		return false
	}
	aStart, bStart := uint64(a.offset), uint64(b.offset)
	return aStart < bStart+b.length && bStart < aStart+a.length
}

func openORF(source *bounded.Reader, limits Limits, account *bounded.Account) (*File, error) {
	first, err := readORFHeader(source)
	if err != nil {
		return nil, err
	}
	reader, err := tiff.New(source, binary.LittleEndian, limits.entriesPerIFD(), limits.metadataBytes())
	if err != nil {
		return nil, err
	}
	reader.SetAccount(account)
	if err := reader.Reserve(reserveParserBase); err != nil {
		return nil, err
	}
	p := &parser{source: source, reader: reader, limits: limits, visited: map[int64]bool{}}
	if err := p.imagesAt(int64(first), 1); err != nil {
		return nil, err
	}
	selected, err := p.selectRawDirectory()
	if err != nil {
		return nil, err
	}
	if err := p.imageMetadata(*selected); err != nil {
		return nil, err
	}
	if err := p.parseExifPointer(*selected); err != nil {
		return nil, err
	}
	if err := p.finishCalibration(); err != nil {
		return nil, err
	}
	plan, reason, err := p.makePlan(*selected)
	if err != nil {
		return nil, err
	}
	if plan.layout != "" {
		p.metadata.Layout = Value[string]{Value: plan.layout, Origin: OriginProfile, Source: "phase0/evidenced-layout-selector"}
		if p.metadata.NormalizedModel == modelEM5 && p.cameraID == cameraIDEM5 {
			p.metadata.Layout.Source = "E-M5/S0036/private-corpus-layout-selector"
		}
	}
	if err := p.applyProfile(plan); err != nil {
		return nil, err
	}
	preview, err := p.selectPreview()
	if err != nil {
		return nil, err
	}
	f := &File{source: source, limits: limits, metadata: p.metadata, plan: plan, preview: preview}
	f.caps = buildFileCapabilities(f, plan, reason, preview, limits)
	return f, nil
}

func readORFHeader(source *bounded.Reader) (uint32, error) {
	var header [8]byte
	if err := source.ReadAt(header[:4], 0); err != nil {
		return 0, err
	}
	switch string(header[:4]) {
	case "IIRO":
	case "IIRS", "MMOR":
		return 0, &Error{Op: "recognize ORF", Kind: ErrUnsupported, Detail: "ORF signature lacks fixture-backed parser support"}
	default:
		return 0, &Error{Op: "recognize ORF", Kind: ErrNotORF}
	}
	if err := source.ReadAt(header[4:], 4); err != nil {
		return 0, err
	}
	first := binary.LittleEndian.Uint32(header[4:])
	if first < 8 {
		return 0, &Error{Op: "ORF header", Kind: ErrCorrupt, Detail: "first IFD overlaps header"}
	}
	return first, nil
}

func (p *parser) selectRawDirectory() (*directory, error) {
	var selected *directory
	for i := range p.images {
		if err := p.source.Check(); err != nil {
			return nil, err
		}
		candidate, err := rawCandidate(p.images[i])
		if err != nil {
			return nil, err
		}
		if candidate {
			if selected != nil {
				return nil, &Error{Op: "select raw IFD", Kind: ErrCorrupt, Detail: "ambiguous sensor directories"}
			}
			selected = &p.images[i]
		}
	}
	if selected == nil {
		return nil, &Error{Op: "select raw IFD", Kind: ErrUnsupported, Detail: "no unambiguous supported sensor-IFD structure"}
	}
	return selected, nil
}

func (p *parser) parseExifPointer(selected directory) error {
	exif, ok := selected.entries[tagExifIFD]
	if !ok {
		return nil
	}
	offset, err := scalar(exif, tiff.Long, tiff.IFDType)
	if err != nil {
		return err
	}
	if offset == 0 {
		return corrupt("EXIF pointer", "null directory reference")
	}
	exifOffset, err := bounded.Int64(offset)
	if err != nil {
		return err
	}
	return p.exifAt(exifOffset, selected.depth+1)
}

func buildFileCapabilities(f *File, plan decodePlan, reason string, preview *previewPlan, limits Limits) Capabilities {
	caps := Capabilities{
		Metadata: Capability{Available: true},
		Raw:      Capability{Reason: reason},
		Render:   Capability{Reason: "RAW decoding unavailable"},
		Preview:  Capability{Available: preview != nil, Reason: "no validated JPEG preview within configured limits"},
	}
	if preview != nil {
		caps.Preview.Reason = ""
	}
	if plan.layout == layoutWord16LEHigh12 || plan.layout == layoutLegacyPredictive12 {
		if _, _, _, err := f.rawResources(); err != nil {
			caps.Raw.Reason = err.Error()
		} else {
			caps.Raw = Capability{Available: true}
		}
	}
	if caps.Raw.Available {
		raw := &RawImage{
			Width: plan.width, Height: plan.height, Stride: plan.width, BitDepth: plan.bits,
			ActiveArea: f.metadata.Geometry.ActiveArea.Value, CFA: plan.cfa,
			Calibration: f.metadata.Calibration, Orientation: f.metadata.Orientation.Value,
		}
		if _, err := makeRenderPlan(raw, RenderOptions{Limits: limits}, false); err != nil {
			caps.Render.Reason = err.Error()
		} else {
			caps.Render = Capability{Available: true}
		}
	}
	return caps
}

func (p *parser) directory(offset, base, depth int64, classic bool, reader *tiff.Reader, selectTag func(uint16) bool) (directory, error) {
	if depth > p.limits.Depth || int64(len(p.visited)) >= p.limits.IFDs {
		ifdOffset := offset
		return directory{}, &Error{
			Op: opIFDGraph, Kind: ErrLimitExceeded, IFD: &ifdOffset,
			Detail: "depth or total directory quota exceeded",
		}
	}
	if p.visited[offset] {
		ifdOffset := offset
		return directory{}, &Error{Op: opIFDGraph, Kind: ErrCorrupt, IFD: &ifdOffset, Detail: "cyclic or aliased directory reference"}
	}
	if offset < 8 {
		ifdOffset := offset
		return directory{}, &Error{Op: opIFDGraph, Kind: ErrCorrupt, IFD: &ifdOffset, Detail: "directory overlaps ORF header"}
	}
	p.visited[offset] = true
	if err := reader.Reserve(reserveDirectoryBase); err != nil {
		return directory{}, err
	}
	ifd, err := reader.ReadDirectory(offset, base, classic, selectTag)
	if err != nil {
		return directory{}, err
	}
	// Include map capacity rounding and selected-value extent storage, not
	// merely the size of one key/value pair at full occupancy.
	if err := reader.Reserve(uint64(len(ifd.Entries)) * reserveDirectoryEntry); err != nil {
		return directory{}, err
	}
	length := uint64(2 + len(ifd.Entries)*12)
	if classic {
		length += 4
	}
	current := fileExtent{offset: offset, length: length}
	for _, table := range p.tables {
		if err := p.source.Check(); err != nil {
			return directory{}, err
		}
		if current.overlaps(table) {
			ifdOffset := offset
			return directory{}, &Error{Op: opIFDGraph, Kind: ErrCorrupt, IFD: &ifdOffset, Detail: "overlapping directory tables"}
		}
	}
	p.tables = append(p.tables, current)
	d := directory{entries: make(map[uint16]tiff.Entry, len(ifd.Entries)), offset: offset, depth: depth, next: ifd.Next}
	for _, entry := range ifd.Entries {
		if err := p.source.Check(); err != nil {
			return directory{}, err
		}
		if _, exists := d.entries[entry.Tag]; exists {
			ifdOffset, tag := offset, entry.Tag
			return directory{}, &Error{Op: "IFD entries", Kind: ErrCorrupt, IFD: &ifdOffset, Tag: &tag, Detail: "duplicate tag"}
		}
		d.entries[entry.Tag] = entry
		if len(entry.Data) > 4 {
			p.values = append(p.values, fileExtent{offset: entry.Offset, length: uint64(len(entry.Data))})
		}
	}
	return d, nil
}

func imageTag(tag uint16) bool {
	switch tag {
	case tagNewSubfileType, tagImageWidth, tagImageLength, tagBitsPerSample, tagCompression,
		tagPhotometric, tagMake, tagModel, tagStripOffsets, tagOrientation,
		tagSamplesPerPixel, tagRowsPerStrip, tagStripByteCounts, tagSoftware, tagSubIFDs,
		tagJPEGInterchangeOffset, tagJPEGInterchangeLength, tagExifIFD,
		tagTileWidth, tagTileLength, tagTileOffsets, tagTileByteCounts,
		tagFillOrder, tagPlanarConfiguration, tagPredictor, tagSampleFormat, tagImageDepth:
		return true
	}
	return false
}

func (p *parser) imagesAt(offset, depth int64) error {
	for offset != 0 {
		d, err := p.directory(offset, 0, depth, true, p.reader, imageTag)
		if err != nil {
			return err
		}
		p.images = append(p.images, d)
		if err := p.tiffPreview(d); err != nil {
			return err
		}
		if err := p.parseSubIFDs(d, depth+1); err != nil {
			return err
		}
		offset = int64(d.next)
	}
	return nil
}

func (p *parser) parseSubIFDs(d directory, depth int64) error {
	subs, ok := d.entries[tagSubIFDs]
	if !ok {
		return nil
	}
	if subs.Type != tiff.Long && subs.Type != tiff.IFDType {
		return badEntry(subs, "SubIFDs must contain LONG/IFD offsets")
	}
	for i := range subs.Count {
		sub, err := subs.Uint(i)
		if err != nil {
			return err
		}
		if sub == 0 {
			return badEntry(subs, "null SubIFD reference")
		}
		subOffset, err := bounded.Int64(sub)
		if err != nil {
			return err
		}
		if err := p.imagesAt(subOffset, depth); err != nil {
			return err
		}
	}
	return nil
}

func rawCandidate(d directory) (bool, error) {
	for _, tag := range []uint16{tagImageWidth, tagImageLength, tagBitsPerSample, tagCompression, tagPhotometric, tagSamplesPerPixel} {
		if _, ok := d.entries[tag]; !ok {
			return false, nil
		}
	}
	photo, err := scalar(d.entries[tagPhotometric], tiff.Short)
	if err != nil {
		return false, err
	}
	samples, err := scalar(d.entries[tagSamplesPerPixel], tiff.Short)
	if err != nil {
		return false, err
	}
	compression, err := scalar(d.entries[tagCompression], tiff.Short)
	if err != nil {
		return false, err
	}
	if reduced, ok := d.entries[tagNewSubfileType]; ok {
		value, err := scalar(reduced, tiff.Long)
		if err != nil {
			return false, err
		}
		if value != 0 {
			return false, nil
		}
	}
	return samples == 1 && (photo == 1 || photo == 32803) && compression != 6, nil
}

func (p *parser) imageMetadata(d directory) error {
	m := &p.metadata
	for _, field := range []struct {
		tag uint16
		dst *string
	}{{tagMake, &m.Make}, {tagModel, &m.Model}} {
		if entry, ok := d.entries[field.tag]; ok {
			text, err := p.text(entry)
			if err != nil {
				return err
			}
			*field.dst = text
		}
	}
	var err error
	m.NormalizedModel, err = p.trimText(m.Model)
	if err != nil {
		return err
	}
	makeName, err := p.trimText(m.Make)
	if err != nil {
		return err
	}
	switch makeName {
	case "OLYMPUS CORPORATION", "OLYMPUS IMAGING CORP.":
		m.NormalizedMake = makeOlympus
	case "OM Digital Solutions", "OM SYSTEM":
		m.NormalizedMake = "OM System"
	default:
		m.NormalizedMake = makeName
	}
	if e, ok := d.entries[tagSoftware]; ok {
		value, err := p.text(e)
		if err != nil {
			return err
		}
		m.Software = fileValue(value, "IFD/0x0131")
	}
	width, err := scalar(d.entries[tagImageWidth], tiff.Long, tiff.Short)
	if err != nil {
		return err
	}
	height, err := scalar(d.entries[tagImageLength], tiff.Long, tiff.Short)
	if err != nil {
		return err
	}
	if err := p.dimensions(width, height); err != nil {
		return err
	}
	w, err := bounded.Int(width)
	if err != nil {
		return err
	}
	h, err := bounded.Int(height)
	if err != nil {
		return err
	}
	m.Geometry = Geometry{StoredWidth: w, StoredHeight: h, Width: w, Height: h}
	if e, ok := d.entries[tagOrientation]; ok {
		value, err := scalar(e, tiff.Short)
		if err != nil {
			return err
		}
		if value < 1 || value > 8 {
			return badEntry(e, "orientation outside EXIF 1..8")
		}
		m.Orientation = fileValue(Orientation(value), "IFD/0x0112")
	}
	return nil
}

func (p *parser) dimensions(width, height uint64) error {
	if width == 0 || height == 0 {
		return corrupt("geometry", "zero sensor dimension")
	}
	pixels, err := bounded.Mul(width, height)
	if err != nil {
		return err
	}
	if width > p.limits.dimension() || height > p.limits.dimension() || pixels > p.limits.pixels() {
		return &Error{Op: "geometry", Kind: ErrLimitExceeded, Detail: "dimensions or pixel count exceed quota"}
	}
	if _, err := bounded.Int(pixels); err != nil {
		return err
	}
	return nil
}

func (p *parser) text(e tiff.Entry) (string, error) {
	if err := p.reader.Reserve(uint64(len(e.Data))); err != nil {
		return "", err
	}
	return e.Text()
}

func (p *parser) trimText(text string) (string, error) {
	left, right := 0, len(text)
	for left < right && strings.IndexByte(" \t\n\v\f\r", text[left]) >= 0 {
		if left&4095 == 0 {
			if err := p.source.Check(); err != nil {
				return "", err
			}
		}
		left++
	}
	for right > left && strings.IndexByte(" \t\n\v\f\r", text[right-1]) >= 0 {
		if right&4095 == 0 {
			if err := p.source.Check(); err != nil {
				return "", err
			}
		}
		right--
	}
	return text[left:right], p.source.Check()
}

func (p *parser) exifAt(offset, depth int64) error {
	d, err := p.directory(offset, 0, depth, true, p.reader, func(tag uint16) bool {
		switch tag {
		case tagExposureTime, tagFNumber, tagISOSpeedRatings, tagFocalLength, tagCFAPattern:
			return true
		}
		return false
	})
	if err != nil {
		return err
	}
	if d.next != 0 {
		return corrupt("EXIF", "unexpected next-IFD link")
	}
	if err := p.parseExifRationals(d); err != nil {
		return err
	}
	if e, ok := d.entries[tagISOSpeedRatings]; ok {
		value, err := scalar(e, tiff.Short)
		if err != nil {
			return err
		}
		p.metadata.ISO = fileValue(float64(value), "EXIF/0x8827")
	}
	if e, ok := d.entries[tagCFAPattern]; ok {
		if err := p.parseExifCFA(e); err != nil {
			return err
		}
	}
	if maker, ok := d.entries[tagMakerNote]; ok {
		if maker.Type != tiff.Undefined {
			return badEntry(maker, "MakerNote must be UNDEFINED bytes")
		}
		return p.makerAt(maker, depth+1)
	}
	return nil
}

func (p *parser) parseExifRationals(d directory) error {
	for _, field := range []struct {
		tag uint16
		dst *Value[float64]
	}{
		{tagExposureTime, &p.metadata.ExposureTime},
		{tagFNumber, &p.metadata.FNumber},
		{tagFocalLength, &p.metadata.FocalLength},
	} {
		e, ok := d.entries[field.tag]
		if !ok {
			continue
		}
		if e.Type != tiff.Rational || e.Count != 1 {
			return badEntry(e, "expected one unsigned rational")
		}
		value, err := e.Real(0)
		if err != nil {
			return err
		}
		if value <= 0 {
			return badEntry(e, "exposure, aperture, or focal length must be positive")
		}
		*field.dst = fileValue(value, fmt.Sprintf("EXIF/0x%04x", field.tag))
	}
	return nil
}

func (p *parser) parseExifCFA(e tiff.Entry) error {
	if e.Type != tiff.Undefined || e.Count != 8 || len(e.Data) != 8 {
		return badEntry(e, "expected 2x2 EXIF CFA encoding")
	}
	if binary.LittleEndian.Uint16(e.Data) != 2 || binary.LittleEndian.Uint16(e.Data[2:]) != 2 {
		return p.diagnostic(diagUnsupportedCFA, "EXIF CFA is not 2x2 Bayer", sourceExifCFA)
	}
	cfa, ok := decodeBayerCFA(e.Data[4:8])
	if !ok {
		return p.diagnostic(diagUnsupportedCFA, "EXIF CFA is not regular Bayer", sourceExifCFA)
	}
	p.metadata.CFA = fileValue(cfa, sourceExifCFA)
	return nil
}

func decodeBayerCFA(pattern []byte) (CFA, bool) {
	var cfa CFA
	greens := 0
	counts := [3]int{}
	for i, value := range pattern {
		if value > 2 {
			return CFA{}, false
		}
		counts[value]++
		color := Red
		switch value {
		case 1:
			color = Green1
			if greens != 0 {
				color = Green2
			}
			greens++
		case 2:
			color = Blue
		}
		cfa[i/2][i%2] = color
	}
	greenDiagonal := (pattern[0] == 1 && pattern[3] == 1) || (pattern[1] == 1 && pattern[2] == 1)
	return cfa, counts == [3]int{1, 2, 1} && greenDiagonal
}

func fileValue[T any](value T, source string) Value[T] {
	return Value[T]{Value: value, Origin: OriginFile, Source: source}
}

func corrupt(op, detail string) error { return &Error{Op: op, Kind: ErrCorrupt, Detail: detail} }

func badEntry(e tiff.Entry, detail string) error {
	tag, offset := e.Tag, e.Offset
	return &Error{Op: "metadata", Kind: ErrCorrupt, Tag: &tag, Offset: &offset, Detail: detail}
}

func scalar(e tiff.Entry, types ...tiff.Type) (uint64, error) {
	if e.Count != 1 {
		return 0, badEntry(e, "expected one scalar")
	}
	if slices.Contains(types, e.Type) {
		return e.Uint(0)
	}
	return 0, badEntry(e, "unexpected scalar type")
}

func numbers(e tiff.Entry, typ tiff.Type, count uint32) ([]uint64, error) {
	if e.Type != typ || e.Count != count {
		return nil, badEntry(e, "unexpected numeric array type/count")
	}
	values := make([]uint64, count)
	for i := range count {
		value, err := e.Uint(i)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

func (p *parser) diagnostic(code, message, source string) error {
	// Double the element allowance covers append capacity growth and both
	// old/new arrays during replacement. Strings may be parser-generated.
	if err := p.reader.Reserve(reserveDiagnosticBase + uint64(len(code)) + uint64(len(message)) + uint64(len(source))); err != nil {
		return err
	}
	p.metadata.Diagnostics = append(p.metadata.Diagnostics, Diagnostic{Code: code, Message: message, Source: source})
	return nil
}

func (p *parser) finishCalibration() error {
	m := &p.metadata
	if p.validBits != 0 {
		if p.validBits > 16 {
			return corrupt("valid bits", "sensor depth exceeds uint16 storage")
		}
		m.BitDepth = fileValue(uint8(p.validBits), "Olympus/ValidBits")
	}
	if err := p.finishCrop(); err != nil {
		return err
	}
	if err := p.finishCFACalibration(); err != nil {
		return err
	}
	if p.cameraID != "" {
		m.CameraID = fileValue(p.cameraID, "Olympus/Equipment/0x0100")
	}
	if p.mode != "" {
		m.CaptureMode = fileValue(p.mode, "Olympus/SpecialMode;CameraSettings/DriveMode")
	}
	return nil
}

func (p *parser) finishCrop() error {
	if p.cropFields == 0 {
		return nil
	}
	if p.cropFields != 4 {
		return corrupt("crop", "incomplete Olympus crop rectangle")
	}
	m := &p.metadata
	left, top, width, height := p.crop[0], p.crop[1], p.crop[2], p.crop[3]
	//nolint:gosec // Geometry.Width and Height are validated positive ints
	if width == 0 || height == 0 || left+width > uint64(m.Geometry.Width) || top+height > uint64(m.Geometry.Height) {
		return corrupt("crop", "active rectangle outside decoded geometry")
	}
	//nolint:gosec // left, top, left+width, top+height are bounded by Geometry.Width/Height
	rect := image.Rect(int(left), int(top), int(left+width), int(top+height))
	m.Geometry.ActiveArea = fileValue(rect, "Olympus/ImageProcessing/0x0612..0x0615")
	return nil
}

func (p *parser) finishCFACalibration() error {
	m := &p.metadata
	if !m.CFA.Present() {
		return nil
	}
	black, wb := p.mapCFACalibration(m.CFA.Value)
	if p.hasBlack {
		if p.validBits != 0 {
			maximum := uint64(1)<<p.validBits - 1
			for _, value := range p.black {
				if value > maximum {
					return corrupt("black level", "calibration exceeds the sensor-code domain")
				}
			}
		}
		m.Calibration.Black = fileValue(black, "Olympus/BlackLevel (R,G1,G2,B)")
	}
	if p.hasWB {
		if p.wb[0] == 0 || p.wb[1] == 0 {
			return corrupt("white balance", "zero red/blue gain")
		}
		m.Calibration.WhiteBalance = fileValue(wb, "Olympus/WB_RBLevels / 256")
	}
	return nil
}

func (p *parser) mapCFACalibration(cfa CFA) (black, wb Levels) {
	for y := range 2 {
		for x := range 2 {
			switch cfa[y][x] {
			case Red:
				black[y][x], wb[y][x] = float64(p.black[0]), float64(p.wb[0])/256
			case Green1:
				black[y][x], wb[y][x] = float64(p.black[1]), 1
			case Green2:
				black[y][x], wb[y][x] = float64(p.black[2]), 1
			case Blue:
				black[y][x], wb[y][x] = float64(p.black[3]), float64(p.wb[1])/256
			case ColorUnknown:
			}
		}
	}
	return black, wb
}
