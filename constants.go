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
)
