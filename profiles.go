// SPDX-License-Identifier: LGPL-2.1-only

package libraw

// Coefficients derive from LibRaw 0.21.4 colordata.cpp, copyright
// 2019-2021 LibRaw LLC and 1997-2018 Dave Coffin; see THIRD_PARTY.md.
type cameraProfile struct {
	width, height, white int
	origin               Origin
	coefficients         [9]int
}

type profileSpec struct {
	model, cameraID, layout string
	matchMode               func(string) bool
	profile                 cameraProfile
}

func exactMode(want string) func(string) bool {
	return func(mode string) bool { return mode == want }
}

func (p *parser) lookupProfile(plan decodePlan) (cameraProfile, bool) {
	m := &p.metadata
	if m.NormalizedMake != makeOlympus || plan.bits != 12 {
		return cameraProfile{}, false
	}
	specs := []profileSpec{
		{
			model: "E-1", cameraID: "D4040", layout: layoutWord16LEHigh12, matchMode: exactMode(modeE1Single),
			profile: cameraProfile{
				width: 2624, height: 1966, white: 4095, origin: OriginEstimate,
				coefficients: [9]int{11846, -4767, -945, -7027, 15878, 1089, -2699, 4122, 8311},
			},
		},
		{
			model: "E-400", cameraID: "S0009", layout: layoutWord16LEHigh12, matchMode: exactMode(modeSingle),
			profile: cameraProfile{
				width: 3768, height: 2840, white: 4095, origin: OriginEstimate,
				coefficients: [9]int{6169, -1483, -21, -7107, 14761, 2536, -2904, 3580, 8568},
			},
		},
		{
			model: modelE410, cameraID: "S0013", layout: layoutLegacyPredictive12, matchMode: exactMode(modeE410Burst),
			profile: cameraProfile{
				width: 3720, height: 2800, white: 3946, origin: OriginProfile,
				coefficients: [9]int{8856, -2582, -1026, -7761, 15766, 2082, -2009, 2575, 7469},
			},
		},
		{
			model: "E-510", cameraID: "S0010", layout: layoutLegacyPredictive12, matchMode: exactMode(modeSingle),
			profile: cameraProfile{
				width: 3720, height: 2800, white: 3946, origin: OriginProfile,
				coefficients: [9]int{8785, -2529, -1033, -7639, 15624, 2112, -1783, 2300, 7817},
			},
		},
		{
			model: modelEM5, cameraID: cameraIDEM5, layout: layoutLegacyPredictive12, matchMode: em5CaptureMode,
			profile: cameraProfile{
				width: 4640, height: 3472, white: 4065, origin: OriginProfile,
				coefficients: [9]int{8380, -2630, -639, -2887, 10725, 2496, -627, 1427, 5438},
			},
		},
	}
	for _, spec := range specs {
		if m.NormalizedModel == spec.model && p.cameraID == spec.cameraID &&
			plan.layout == spec.layout && spec.matchMode(p.mode) {
			return spec.profile, true
		}
	}
	return cameraProfile{}, false
}

func (p *parser) applyProfile(plan decodePlan) error {
	m := &p.metadata
	if prof, ok := p.lookupProfile(plan); ok && plan.width == prof.width && plan.height == prof.height {
		if err := p.populateProfileCalibration(prof); err != nil {
			return err
		}
	}
	if !m.Calibration.White.Present() {
		if err := p.diagnostic(
			"white-level-unavailable",
			"no verified per-file white level or approved production profile",
			sourceCalibration,
		); err != nil {
			return err
		}
	} else if m.Calibration.White.Origin == OriginEstimate {
		if err := p.diagnostic(
			"white-level-estimated",
			"reference bit-depth default, not measured saturation; rendering requires explicit consent or override",
			m.Calibration.White.Source,
		); err != nil {
			return err
		}
	}
	if !m.Calibration.Color.Present() {
		return p.diagnostic(
			"color-transform-unavailable",
			"no verified camera RGB to XYZ transform for this identity/mode/geometry",
			sourceCalibration,
		)
	}
	return nil
}

func (p *parser) populateProfileCalibration(prof cameraProfile) error {
	m := &p.metadata
	source := "LibRaw-0.21.4/" + m.NormalizedModel + "/fixture-mode-profile"
	if !m.Calibration.White.Present() {
		whiteSource := source + "/colordata-maximum"
		if prof.origin == OriginEstimate {
			whiteSource = source + "/12-bit-default-not-measured"
		}
		w := float64(prof.white)
		m.Calibration.White = Value[Levels]{
			Value:  Levels{{w, w}, {w, w}},
			Origin: prof.origin,
			Source: whiteSource,
		}
	}
	if !m.Calibration.Color.Present() {
		color, ok := profileColor(prof.coefficients)
		if !ok {
			return &Error{Op: "camera profile", Kind: ErrCalibrationUnavailable, Detail: "invalid approved profile transform"}
		}
		m.Calibration.Color = Value[ColorTransform]{Value: color, Origin: OriginProfile, Source: source}
	}
	return nil
}

func profileColor(coefficients [9]int) (ColorTransform, bool) {
	var xyzToCamera matrix3
	for i := range 3 {
		for j := range 3 {
			xyzToCamera[i][j] = float64(float32(coefficients[3*i+j]) / 10000)
		}
	}
	inverse, ok := inverse3(xyzToCamera)
	if !ok {
		return ColorTransform{}, false
	}
	// Normalize the XYZ-to-camera rows at D65 before inversion: the public
	// transform consumes white-balanced camera RGB, not unbalanced sensor RGB.
	response := transform3(xyzToCamera, d65White())
	for i := range 3 {
		if !finite(response[i]) || response[i] <= 0 {
			return ColorTransform{}, false
		}
		for j := range 3 {
			inverse[j][i] *= response[i]
		}
	}
	return ColorTransform{CameraToXYZ: [3][3]float64(inverse), ReferenceWhite: d65White()}, true
}
