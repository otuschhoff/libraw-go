// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"github.com/otuschhoff/libraw-go/internal/tiff"
)

const (
	olympusHeaderBytes = 12
	tagMakerEquipment  = 0x2010
	tagMakerSettings   = 0x2020
	tagMakerProcessing = 0x2040
	tagMakerCameraID   = 0x0100
)

func (p *parser) makerAt(entry tiff.Entry, depth int64) error {
	base, start, ok, err := p.parseMakerHeader(entry)
	if err != nil || !ok {
		return err
	}
	root, err := p.parseMakerRoot(entry, start, base, depth)
	if err != nil {
		return err
	}
	for _, tag := range []uint16{tagMakerEquipment, tagMakerSettings, 0x2030, tagMakerProcessing, 0x2050} {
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
		isSubdir := tag >= tagMakerEquipment && tag <= 0x2050 && tag%0x10 == 0 && p.makerForm == makerFormOlympus
		return tag == 0x0200 || tag == 0x1012 || tag == 0x102c || isSubdir
	})
	if err != nil {
		return directory{}, err
	}
	if e, ok := root.entries[0x0200]; ok {
		values, err := numbers(e, tiff.Long, 3)
		if err != nil {
			return directory{}, err
		}
		p.mode = fmt.Sprintf("SpecialMode=%d %d %d", values[0], values[1], values[2])
	}
	if e, ok := root.entries[0x1012]; ok {
		if err := p.blackEntry(e); err != nil {
			return directory{}, err
		}
	}
	if e, ok := root.entries[0x102c]; ok {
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
	case tagMakerEquipment:
		if idEntry, ok := child.entries[tagMakerCameraID]; ok {
			value, err := p.text(idEntry)
			if err != nil {
				return err
			}
			p.cameraID, err = p.trimText(value)
			return err
		}
	case tagMakerSettings:
		return p.cameraSettings(child, base)
	case tagMakerProcessing:
		return p.imageProcessing(child)
	}
	return nil
}

func makerSelector(parent uint16) func(uint16) bool {
	return func(tag uint16) bool {
		switch parent {
		case tagMakerEquipment:
			return tag == tagMakerCameraID
		case tagMakerSettings:
			return tag == tagMakerCameraID || tag == 0x0101 || tag == 0x0102 || tag == 0x0600
		case tagMakerProcessing:
			return tag == tagMakerCameraID || tag == 0x0600 || (tag >= 0x0611 && tag <= 0x0615)
		}
		return false
	}
}

func (p *parser) blackEntry(e tiff.Entry) error {
	values, err := numbers(e, tiff.Short, 4)
	if err != nil {
		return err
	}
	value := [4]uint64{values[0], values[1], values[2], values[3]}
	if p.hasBlack && value != p.black {
		return badEntry(e, "conflicting Olympus black levels")
	}
	p.black, p.hasBlack = value, true
	return nil
}

func (p *parser) bitsEntry(e tiff.Entry) error {
	values, err := numbers(e, tiff.Short, 2)
	if err != nil {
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
	valid, exists := d.entries[tagMakerCameraID]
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
	start, startOK := d.entries[0x0101]
	length, lengthOK := d.entries[0x0102]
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
	e, ok := d.entries[0x0600]
	if !ok {
		return nil
	}
	if e.Type != tiff.Short || (e.Count != 2 && e.Count != 3) {
		return badEntry(e, "unevidenced DriveMode encoding")
	}
	values, err := numbers(e, tiff.Short, e.Count)
	if err != nil {
		return err
	}
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = strconv.FormatUint(value, 10)
	}
	p.mode += ";DriveMode=" + strings.Join(parts, " ")
	return nil
}

func (p *parser) imageProcessing(d directory) error {
	if err := p.imageProcessingWB(d); err != nil {
		return err
	}
	if e, ok := d.entries[0x0600]; ok {
		if err := p.blackEntry(e); err != nil {
			return err
		}
	}
	if e, ok := d.entries[0x0611]; ok {
		if err := p.bitsEntry(e); err != nil {
			return err
		}
	}
	return p.imageProcessingCrop(d)
}

func (p *parser) imageProcessingWB(d directory) error {
	e, ok := d.entries[tagMakerCameraID]
	if !ok {
		return nil
	}
	count := uint32(2)
	isEM5 := p.metadata.NormalizedMake == makeOlympus && p.metadata.NormalizedModel == modelEM5 && p.cameraID == cameraIDEM5
	if isEM5 && e.Count == 4 {
		count = 4
	}
	values, err := numbers(e, tiff.Short, count)
	if err != nil {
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
		e, ok := d.entries[uint16(0x0612+i)]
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
	values, err := numbers(e, tiff.Short, 2)
	if err != nil {
		return 0, err
	}
	if values[1] != 0 {
		return 0, badEntry(e, "unevidenced crop component")
	}
	return values[0], nil
}
