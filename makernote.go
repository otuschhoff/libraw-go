// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"github.com/otuschhoff/libraw-go/internal/tiff"
)

const olympusHeaderBytes = 12

func (p *parser) makerAt(entry tiff.Entry, depth int64) error {
	base, start, ok, err := p.parseMakerHeader(entry)
	if err != nil || !ok {
		return err
	}
	root, err := p.parseMakerRoot(entry, start, base, depth)
	if err != nil {
		return err
	}
	subdirs := []uint16{
		tagOlympusEquipment,
		tagOlympusCameraSettings,
		tagOlympusRawDevelopment,
		tagOlympusImgProcessing,
		tagOlympusFocusInfo,
	}
	for _, tag := range subdirs {
		e, exists := root.entries[tag]
		if !exists {
			continue
		}
		if err := p.parseMakerSubdir(tag, e, base, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (p *parser) parseMakerHeader(entry tiff.Entry) (base, start int64, ok bool, err error) {
	if entry.Count < 8 {
		return 0, 0, false, badEntry(entry, "short Olympus MakerNote header")
	}
	var header [olympusHeaderBytes]byte
	if err := p.source.ReadAt(header[:8], entry.Offset); err != nil {
		return 0, 0, false, err
	}
	switch string(header[:8]) {
	case "OLYMP\x00\x02\x00":
		p.makerForm = makerFormOlymp
		return 0, entry.Offset + 8, true, nil
	case "OLYMPUS\x00":
		if entry.Count < olympusHeaderBytes {
			return 0, 0, false, badEntry(entry, "short OLYMPUS header")
		}
		if err := p.source.ReadAt(header[8:], entry.Offset+8); err != nil {
			return 0, 0, false, err
		}
		if string(header[8:]) != "II\x03\x00" {
			return 0, 0, false, p.diagnostic("unsupported-makernote", "unevidenced Olympus MakerNote order/version", "EXIF/0x927c")
		}
		p.makerForm = makerFormOlympus
		return entry.Offset, entry.Offset + olympusHeaderBytes, true, nil
	default:
		return 0, 0, false, p.diagnostic("unsupported-makernote", "unevidenced Olympus MakerNote signature", "EXIF/0x927c")
	}
}

func (p *parser) parseMakerRoot(entry tiff.Entry, start, base, depth int64) (directory, error) {
	var count [2]byte
	if err := p.source.ReadAt(count[:], start); err != nil {
		return directory{}, err
	}
	//nolint:gosec // start >= entry.Offset is guaranteed by parseMakerHeader
	needed := uint64(start-entry.Offset) + 2 + uint64(binary.LittleEndian.Uint16(count[:]))*12
	if needed > uint64(entry.Count) {
		return directory{}, badEntry(entry, "MakerNote root directory exceeds declared block")
	}
	root, err := p.directory(start, base, depth, false, p.reader, func(tag uint16) bool {
		isSubdir := tag >= tagOlympusEquipment && tag <= tagOlympusFocusInfo && tag%0x10 == 0 && p.makerForm == makerFormOlympus
		return tag == tagOlympusSpecialMode || tag == tagOlympusBlackLevel || tag == tagOlympusValidBits || isSubdir
	})
	if err != nil {
		return directory{}, err
	}
	if e, ok := root.entries[tagOlympusSpecialMode]; ok {
		var values [3]uint64
		if err := numbers(e, tiff.Long, values[:]); err != nil {
			return directory{}, err
		}
		p.mode = fmt.Sprintf("SpecialMode=%d %d %d", values[0], values[1], values[2])
	}
	if e, ok := root.entries[tagOlympusBlackLevel]; ok {
		if err := p.blackEntry(e); err != nil {
			return directory{}, err
		}
	}
	if e, ok := root.entries[tagOlympusValidBits]; ok {
		if err := p.bitsEntry(e); err != nil {
			return directory{}, err
		}
	}
	return root, nil
}

func (p *parser) makerSubdirOffset(tag uint16, e tiff.Entry, base int64) (int64, error) {
	if p.makerForm != makerFormOlymp {
		relative, err := scalar(e, tiff.IFDType)
		if err != nil {
			return 0, err
		}
		if relative == 0 {
			return 0, badEntry(e, "null Olympus subdirectory reference")
		}
		return p.source.Offset(base, relative)
	}
	if e.Type != tiff.Undefined {
		return 0, badEntry(e, "old Olympus subdirectory must be UNDEFINED")
	}
	var count [2]byte
	if err := p.source.ReadAt(count[:], e.Offset); err != nil {
		return 0, err
	}
	expected := uint64(binary.LittleEndian.Uint16(count[:])) * 12
	switch uint64(e.Count) {
	case expected:
		err := p.diagnostic(
			"olympus-short-directory",
			"old Olympus block length omits its two-byte entry count; physical table is file-bounded",
			fmt.Sprintf("Olympus/0x%04x", tag),
		)
		if err != nil {
			return 0, err
		}
	case expected + 2:
	default:
		return 0, badEntry(e, "old Olympus subdirectory length is neither exact nor the evidenced two-byte omission")
	}
	return e.Offset, nil
}

func (p *parser) parseMakerSubdir(tag uint16, e tiff.Entry, base, depth int64) error {
	offset, err := p.makerSubdirOffset(tag, e, base)
	if err != nil {
		return err
	}
	child, err := p.directory(offset, base, depth, false, p.reader, makerSelector(tag))
	if err != nil {
		return err
	}
	switch tag {
	case tagOlympusEquipment:
		if idEntry, ok := child.entries[tagOlympusCameraID]; ok {
			value, err := p.text(idEntry)
			if err != nil {
				return err
			}
			p.cameraID, err = p.trimText(value)
			return err
		}
	case tagOlympusCameraSettings:
		return p.cameraSettings(child, base)
	case tagOlympusImgProcessing:
		return p.imageProcessing(child)
	}
	return nil
}

func makerSelector(parent uint16) func(uint16) bool {
	return func(tag uint16) bool {
		switch parent {
		case tagOlympusEquipment:
			return tag == tagOlympusCameraID
		case tagOlympusCameraSettings:
			return tag == tagOlympusPreviewValid || tag == tagOlympusPreviewStart ||
				tag == tagOlympusPreviewLength || tag == tagOlympusDriveMode
		case tagOlympusImgProcessing:
			return tag == tagOlympusWBLevels || tag == tagOlympusIPBlackLevel ||
				(tag >= tagOlympusIPValidBits && tag <= tagOlympusCropHeight)
		}
		return false
	}
}

func (p *parser) blackEntry(e tiff.Entry) error {
	var value [4]uint64
	if err := numbers(e, tiff.Short, value[:]); err != nil {
		return err
	}
	if p.hasBlack && value != p.black {
		return badEntry(e, "conflicting Olympus black levels")
	}
	p.black, p.hasBlack = value, true
	return nil
}

func (p *parser) bitsEntry(e tiff.Entry) error {
	var values [2]uint64
	if err := numbers(e, tiff.Short, values[:]); err != nil {
		return err
	}
	if values[0] == 0 || values[1] != 0 {
		return badEntry(e, "invalid or unevidenced ValidBits components")
	}
	if p.validBits != 0 && p.validBits != values[0] {
		return badEntry(e, "conflicting Olympus ValidBits values")
	}
	p.validBits = values[0]
	return nil
}

func (p *parser) cameraSettings(d directory, base int64) error {
	if err := p.cameraSettingsPreview(d, base); err != nil {
		return err
	}
	return p.cameraSettingsDriveMode(d)
}

func (p *parser) cameraSettingsPreview(d directory, base int64) error {
	valid, exists := d.entries[tagOlympusPreviewValid]
	if !exists {
		return nil
	}
	value, err := scalar(valid, tiff.Long)
	if err != nil {
		return err
	}
	if value == 0 {
		return nil
	}
	if value != 1 {
		return badEntry(valid, "invalid PreviewImageValid")
	}
	start, startOK := d.entries[tagOlympusPreviewStart]
	length, lengthOK := d.entries[tagOlympusPreviewLength]
	if !startOK || !lengthOK {
		return badEntry(valid, "valid preview lacks start/length")
	}
	relative, err := scalar(start, tiff.Long)
	if err != nil {
		return err
	}
	count, err := scalar(length, tiff.Long)
	if err != nil {
		return err
	}
	offset, err := p.source.Offset(base, relative)
	if err != nil {
		return err
	}
	return p.addPreview(offset, count, Value[Orientation]{}, "Olympus/CameraSettings")
}

func (p *parser) cameraSettingsDriveMode(d directory) error {
	e, ok := d.entries[tagOlympusDriveMode]
	if !ok {
		return nil
	}
	if e.Type != tiff.Short || (e.Count != 2 && e.Count != 3) {
		return badEntry(e, "unevidenced DriveMode encoding")
	}
	var values [3]uint64
	if err := numbers(e, tiff.Short, values[:e.Count]); err != nil {
		return err
	}
	var b strings.Builder
	b.Grow(len(p.mode) + len(";DriveMode=") + int(e.Count)*6)
	b.WriteString(p.mode)
	b.WriteString(";DriveMode=")
	var scratch [20]byte
	for i := range e.Count {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.Write(strconv.AppendUint(scratch[:0], values[i], 10))
	}
	p.mode = b.String()
	return nil
}

func (p *parser) imageProcessing(d directory) error {
	if err := p.imageProcessingWB(d); err != nil {
		return err
	}
	if e, ok := d.entries[tagOlympusIPBlackLevel]; ok {
		if err := p.blackEntry(e); err != nil {
			return err
		}
	}
	if e, ok := d.entries[tagOlympusIPValidBits]; ok {
		if err := p.bitsEntry(e); err != nil {
			return err
		}
	}
	return p.imageProcessingCrop(d)
}

func (p *parser) imageProcessingWB(d directory) error {
	e, ok := d.entries[tagOlympusWBLevels]
	if !ok {
		return nil
	}
	count := uint32(2)
	isEM5 := p.metadata.NormalizedMake == makeOlympus && p.metadata.NormalizedModel == modelEM5 && p.cameraID == cameraIDEM5
	if isEM5 && e.Count == 4 {
		count = 4
	}
	var values [4]uint64
	if err := numbers(e, tiff.Short, values[:count]); err != nil {
		return err
	}
	if count == 4 && (values[2] != 256 || values[3] != 256) {
		return badEntry(e, "unevidenced E-M5 green-reference WB components")
	}
	p.wb, p.hasWB = [2]uint64{values[0], values[1]}, true
	return nil
}

func (p *parser) imageProcessingCrop(d directory) error {
	for i := range 4 {
		e, ok := d.entries[tagOlympusCropLeft+uint16(i)]
		if !ok {
			continue
		}
		value, err := cropComponent(e, i < 2)
		if err != nil {
			return err
		}
		p.crop[i] = value
		p.cropFields++
	}
	return nil
}

func cropComponent(e tiff.Entry, pairedShort bool) (uint64, error) {
	if !pairedShort {
		return scalar(e, tiff.Long)
	}
	var values [2]uint64
	if err := numbers(e, tiff.Short, values[:]); err != nil {
		return 0, err
	}
	if values[1] != 0 {
		return 0, badEntry(e, "unevidenced crop component")
	}
	return values[0], nil
}
