// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import "github.com/otuschhoff/libraw-go/internal/fault"

// Sentinels classify errors through errors.Is, independently of wrapped I/O
// failures or cancellation. Error supplies additional context through errors.As.
var (
	ErrNotORF                 = fault.ErrNotORF
	ErrUnsupported            = fault.ErrUnsupported
	ErrCorrupt                = fault.ErrCorrupt
	ErrTruncated              = fault.ErrTruncated
	ErrLimitExceeded          = fault.ErrLimit
	ErrCalibrationUnavailable = fault.ErrCalibration
	ErrInvalidOptions         = fault.ErrOptions
	ErrNoPreview              = fault.ErrNoPreview
)

// Error identifies an operation, classification, cause, and optional location.
// Offset/IFD are byte offsets, Bit is a zero-based bit position within a byte,
// and Tag is a TIFF tag identifier. Context is present only when known.
type Error = fault.Error
