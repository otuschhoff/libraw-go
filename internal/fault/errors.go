// SPDX-License-Identifier: LGPL-2.1-only

// Package fault defines internal sentinel errors and structured failure metadata.
package fault

import (
	"errors"
	"fmt"
	"strings"
)

// Sentinel errors classify parser, decoder, and resource failures.
var (
	ErrNotORF      = errors.New("not an ORF container")
	ErrUnsupported = errors.New("unsupported layout or mode")
	ErrCorrupt     = errors.New("corrupt input")
	ErrTruncated   = errors.New("truncated input")
	ErrLimit       = errors.New("resource limit exceeded")
	ErrCalibration = errors.New("required calibration unavailable")
	ErrOptions     = errors.New("invalid options")
	ErrNoPreview   = errors.New("no supported embedded JPEG preview")
)

// Error preserves both classification and the underlying cause. Location is
// optional: use nil rather than offset zero to indicate an unknown location.
type Error struct {
	Op     string
	Kind   error
	Cause  error
	Offset *int64
	Bit    *uint8
	Tag    *uint16
	IFD    *int64
	Layout string
	Detail string
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Op)
	if e.Layout != "" {
		b.WriteString(" layout=")
		b.WriteString(e.Layout)
	}
	if e.IFD != nil {
		fmt.Fprintf(&b, " IFD=%d", *e.IFD)
	}
	if e.Tag != nil {
		fmt.Fprintf(&b, " tag=0x%04x", *e.Tag)
	}
	if e.Offset != nil {
		fmt.Fprintf(&b, " offset=%d", *e.Offset)
	}
	if e.Bit != nil {
		fmt.Fprintf(&b, " bit=%d", *e.Bit)
	}
	if e.Kind != nil {
		b.WriteString(": ")
		b.WriteString(e.Kind.Error())
	}
	if e.Detail != "" {
		b.WriteString(": ")
		b.WriteString(e.Detail)
	}
	if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(e.Cause.Error())
	}
	return b.String()
}

func (e *Error) Unwrap() []error {
	var causes []error
	if e.Kind != nil {
		causes = append(causes, e.Kind)
	}
	if e.Cause != nil {
		causes = append(causes, e.Cause)
	}
	return causes
}
