// SPDX-License-Identifier: LGPL-2.1-only

package libraw

const (
	opOpen      = "open"
	opDecodeRaw = "decode raw"
	opRender    = "render"
	opPreview   = "preview"
	opOptions   = "options"
	opBudget    = "budget"
	opIFDGraph  = "IFD graph"

	detailNilContext = "nil context"

	layoutWord16LEHigh12     = "olympus-word16le-high12"
	layoutLegacyPredictive12 = "olympus-legacy-predictive12"

	makerFormOlymp   = "OLYMP"
	makerFormOlympus = "OLYMPUS"

	makeOlympus   = "Olympus"
	modelE410     = "E-410"
	modelEM5      = "E-M5"
	cameraIDEM5   = "S0036"
	modeSingle    = "SpecialMode=0 0 0;DriveMode=0 0 0"
	modeE1Single  = "SpecialMode=0 0 0;DriveMode=0 0"
	modeE410Burst = "SpecialMode=2 1 0;DriveMode=1 1 0"

	diagPreviewLimit   = "preview-limit"
	diagInvalidPreview = "invalid-preview"
	diagUnsupportedCFA = "unsupported-cfa"
	sourceExifCFA      = "EXIF/0xa302"
	sourceCalibration  = "calibration"

	// cancelCheckMask gates periodic context checks in tight loops.
	cancelCheckMask = 255

	// Conservative parser and result accounting allowances (bytes).
	reserveParserBase     = 2048
	reserveDirectoryBase  = 512
	reserveDirectoryEntry = 256
	reservePreviewPlan    = 256
	reserveDiagnosticBase = 192
	reserveDiagnosticElem = 64
	reserveStripPlan      = 64

	// Classic TIFF and EXIF tags inspected by the ORF parser.
	tagNewSubfileType        uint16 = 0x00fe
	tagImageWidth            uint16 = 0x0100
	tagImageLength           uint16 = 0x0101
	tagBitsPerSample         uint16 = 0x0102
	tagCompression           uint16 = 0x0103
	tagPhotometric           uint16 = 0x0106
	tagFillOrder             uint16 = 0x010a
	tagMake                  uint16 = 0x010f
	tagModel                 uint16 = 0x0110
	tagStripOffsets          uint16 = 0x0111
	tagOrientation           uint16 = 0x0112
	tagSamplesPerPixel       uint16 = 0x0115
	tagRowsPerStrip          uint16 = 0x0116
	tagStripByteCounts       uint16 = 0x0117
	tagPlanarConfiguration   uint16 = 0x011c
	tagSoftware              uint16 = 0x0131
	tagPredictor             uint16 = 0x013d
	tagTileWidth             uint16 = 0x0142
	tagTileLength            uint16 = 0x0143
	tagTileOffsets           uint16 = 0x0144
	tagTileByteCounts        uint16 = 0x0145
	tagSubIFDs               uint16 = 0x014a
	tagSampleFormat          uint16 = 0x0153
	tagJPEGInterchangeOffset uint16 = 0x0201
	tagJPEGInterchangeLength uint16 = 0x0202
	tagImageDepth            uint16 = 0x80e5
	tagExposureTime          uint16 = 0x829a
	tagFNumber               uint16 = 0x829d
	tagExifIFD               uint16 = 0x8769
	tagISOSpeedRatings       uint16 = 0x8827
	tagFocalLength           uint16 = 0x920a
	tagMakerNote             uint16 = 0x927c
	tagCFAPattern            uint16 = 0xa302

	// Olympus MakerNote root and subdirectory tags.
	tagOlympusSpecialMode    uint16 = 0x0200
	tagOlympusBlackLevel     uint16 = 0x1012
	tagOlympusValidBits      uint16 = 0x102c
	tagOlympusEquipment      uint16 = 0x2010
	tagOlympusCameraSettings uint16 = 0x2020
	tagOlympusRawDevelopment uint16 = 0x2030
	tagOlympusImgProcessing  uint16 = 0x2040
	tagOlympusFocusInfo      uint16 = 0x2050
	tagOlympusCameraID       uint16 = 0x0100
	tagOlympusPreviewValid   uint16 = 0x0100
	tagOlympusPreviewStart   uint16 = 0x0101
	tagOlympusPreviewLength  uint16 = 0x0102
	tagOlympusDriveMode      uint16 = 0x0600
	tagOlympusWBLevels       uint16 = 0x0100
	tagOlympusIPBlackLevel   uint16 = 0x0600
	tagOlympusIPValidBits    uint16 = 0x0611
	tagOlympusCropLeft       uint16 = 0x0612
	tagOlympusCropHeight     uint16 = 0x0615
)
