// SPDX-License-Identifier: LGPL-2.1-only

// Package bounded supplies checked file extents and allocation arithmetic.
package bounded

import (
	"context"
	"io"
	"math"
	"reflect"

	"github.com/otuschhoff/libraw-go/internal/fault"
)

const opRead = "read"

// Add returns a+b or an overflow error.
func Add(a, b uint64) (uint64, error) {
	if b > math.MaxUint64-a {
		return 0, &fault.Error{Op: "add", Kind: fault.ErrCorrupt, Detail: "unsigned addition overflow"}
	}
	return a + b, nil
}

// Mul returns a*b or an overflow error.
func Mul(a, b uint64) (uint64, error) {
	if a != 0 && b > math.MaxUint64/a {
		return 0, &fault.Error{Op: "multiply", Kind: fault.ErrCorrupt, Detail: "unsigned multiplication overflow"}
	}
	return a * b, nil
}

// Int checks a byte or element count before using it as a Go allocation/index.
func Int(n uint64) (int, error) {
	if n > uint64(^uint(0)>>1) {
		return 0, &fault.Error{Op: "index", Kind: fault.ErrLimit, Detail: "count exceeds platform int"}
	}
	return int(n), nil
}

// Uint64 converts a non-negative int64 to uint64.
func Uint64(n int64) (uint64, error) {
	if n < 0 {
		return 0, &fault.Error{Op: "convert", Kind: fault.ErrCorrupt, Detail: "negative integer value"}
	}
	return uint64(n), nil
}

// Int64 converts a uint64 to int64 after checking against math.MaxInt64.
func Int64(n uint64) (int64, error) {
	if n > math.MaxInt64 {
		return 0, &fault.Error{Op: "convert", Kind: fault.ErrCorrupt, Detail: "unsigned value exceeds int64"}
	}
	return int64(n), nil
}

// Reader is immutable and safe for concurrent calls when its borrowed input is.
// The caller owns the input and must keep it unchanged for the reader's lifetime.
type Reader struct {
	input io.ReaderAt
	size  int64
	ctx   context.Context
}

// New validates input, declared size, and maxInput before constructing a Reader.
func New(input io.ReaderAt, size, maxInput int64) (*Reader, error) {
	if input == nil || nilValue(input) || size < 0 || maxInput <= 0 {
		return nil, &fault.Error{Op: "input", Kind: fault.ErrOptions, Detail: "nil reader, negative size, or nonpositive input limit"}
	}
	if size > maxInput {
		return nil, &fault.Error{Op: "input", Kind: fault.ErrLimit, Detail: "declared input exceeds size limit"}
	}
	return &Reader{input: input, size: size, ctx: context.Background()}, nil
}

// WithContext borrows the same input but scopes cancellation to one operation.
func (r *Reader) WithContext(ctx context.Context) *Reader {
	clone := *r
	clone.ctx = ctx
	return &clone
}

// Check returns a wrapped error if the reader's context has been canceled.
func (r *Reader) Check() error {
	if err := r.ctx.Err(); err != nil {
		return &fault.Error{Op: opRead, Cause: err}
	}
	return nil
}

// Context returns the context scoped to this reader.
func (r *Reader) Context() context.Context { return r.ctx }

func nilValue(input io.ReaderAt) bool {
	value := reflect.ValueOf(input)
	//nolint:exhaustive // non-nilable kinds cannot hold a typed nil value
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// Size returns the validated input byte length.
func (r *Reader) Size() int64 { return r.size }

// Offset resolves a relative offset against an explicit base without overflow.
func (r *Reader) Offset(base int64, relative uint64) (int64, error) {
	if base < 0 {
		return 0, &fault.Error{Op: "offset", Kind: fault.ErrCorrupt, Detail: "negative offset base"}
	}
	sum, err := Add(uint64(base), relative)
	if err != nil {
		return 0, err
	}
	if sum > math.MaxInt64 {
		return 0, &fault.Error{Op: "offset", Kind: fault.ErrCorrupt, Detail: "offset exceeds int64"}
	}
	offset := int64(sum)
	if err := r.Extent(offset, 0); err != nil {
		return 0, err
	}
	return offset, nil
}

// Extent permits an empty range at EOF, but never a range beyond declared size.
func (r *Reader) Extent(offset int64, length uint64) error {
	if offset < 0 {
		position := offset
		return &fault.Error{Op: "extent", Kind: fault.ErrCorrupt, Offset: &position, Detail: "negative offset"}
	}
	//nolint:gosec // offset is validated in [0, r.size] before subtracting from r.size
	if offset > r.size || length > uint64(r.size-offset) {
		position := offset
		return &fault.Error{Op: "extent", Kind: fault.ErrTruncated, Offset: &position, Detail: "range exceeds declared input"}
	}
	return nil
}

// ReadAt fills data from offset in bounded chunks while checking cancellation.
func (r *Reader) ReadAt(data []byte, offset int64) error {
	if err := r.Check(); err != nil {
		return err
	}
	if err := r.Extent(offset, uint64(len(data))); err != nil {
		return err
	}
	for len(data) > 0 {
		size := min(len(data), 32<<10)
		if err := r.readChunk(data[:size], offset); err != nil {
			return err
		}
		data, offset = data[size:], offset+int64(size)
	}
	return r.Check()
}

func (r *Reader) readChunk(data []byte, offset int64) error {
	if err := r.Check(); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	n, err := r.input.ReadAt(data, offset)
	if canceled := r.Check(); canceled != nil {
		return canceled
	}
	if n < 0 || n > len(data) {
		position := offset
		return &fault.Error{
			Op: opRead, Kind: fault.ErrCorrupt, Cause: err, Offset: &position,
			Detail: "ReaderAt returned invalid byte count",
		}
	}
	// A full read with EOF is permitted by ReaderAt. Other failures remain real
	// failures even if the implementation returned all requested bytes.
	if n == len(data) && (err == nil || err == io.EOF) {
		return nil
	}
	if n != len(data) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		position := offset
		return &fault.Error{Op: opRead, Kind: fault.ErrTruncated, Cause: err, Offset: &position, Detail: "short ReaderAt read"}
	}
	position := offset
	return &fault.Error{Op: opRead, Cause: err, Offset: &position}
}

// Bytes validates the extent, platform int, and caller budget before allocation.
func (r *Reader) Bytes(offset int64, length, maxBytes uint64) ([]byte, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	if err := r.Extent(offset, length); err != nil {
		return nil, err
	}
	if length > maxBytes {
		return nil, &fault.Error{Op: "allocate", Kind: fault.ErrLimit, Offset: &offset, Detail: "buffer exceeds byte budget"}
	}
	count, err := Int(length)
	if err != nil {
		return nil, err
	}
	data := make([]byte, count)
	if err := r.ReadAt(data, offset); err != nil {
		return nil, err
	}
	return data, nil
}
