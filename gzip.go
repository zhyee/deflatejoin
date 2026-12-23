package dfjoin

import "io"

// ConcatGzip joins all members of inputs into one validated gzip member without
// recompressing their deflate data. Even a single input is validated. On error,
// the writer may contain incomplete output, which must be discarded.
func ConcatGzip(w io.Writer, inputs ...io.Reader) error {
	return ConcatGzipWithOptions(w, Options{}, inputs...)
}

// ConcatGzipWithOptions is ConcatGzip with resource limits and cancellation.
func ConcatGzipWithOptions(w io.Writer, opts Options, inputs ...io.Reader) error {
	return concat(w, gzipFormat, opts, inputs)
}

// NewGzipReader reads and validates all gzip members in r. Close returns the
// decoder and buffers to the pool without closing r. Read to EOF to validate
// all trailers. The reader implements io.WriterTo for direct buffered writes
// via io.Copy. Read, WriteTo and Close must not be called concurrently.
func NewGzipReader(r io.Reader) (io.ReadCloser, error) {
	return NewGzipReaderWithOptions(r, Options{})
}

// NewGzipReaderWithOptions is NewGzipReader with resource limits and cancellation.
func NewGzipReaderWithOptions(r io.Reader, opts Options) (io.ReadCloser, error) {
	return newReader(r, gzipFormat, opts)
}

// CGOTest is a no-op retained for compatibility.
func CGOTest() {}
