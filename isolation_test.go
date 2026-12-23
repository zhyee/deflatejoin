package dfjoin

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"testing"
)

type inputFunc func([]byte) (int, error)

func (f inputFunc) Read(p []byte) (int, error) { return f(p) }

func TestRegressionInputIsolation(t *testing.T) {
	gzip := regressionFormats[0]
	zlib := regressionFormats[1]
	first := gzip.pack(t, []byte("first"), 0)
	second := zlib.pack(t, []byte("second"), 0)
	// Read may use all of p for scratch, even when returning a short read
	// or no data. A later source must not see any of those bytes.
	dirty := func(data []byte, err error) io.Reader {
		return inputFunc(func(p []byte) (int, error) {
			for i := range p {
				p[i] = 0xa5
			}
			return copy(p, data), err
		})
	}
	check := func(t *testing.T, data []byte) io.Reader {
		return inputFunc(func(p []byte) (int, error) {
			for i, b := range p[:cap(p)] {
				if b != 0 {
					t.Fatalf("new source saw stale data at offset %d", i)
				}
			}
			return copy(p, data), io.EOF
		})
	}
	t.Run("between-inputs", func(t *testing.T) {
		out, err := gzip.join(Options{}, dirty(first, io.EOF), check(t, first))
		if err != nil {
			t.Fatal(err)
		}
		assertStandard(t, gzip, out, []byte("firstfirst"))
	})
	t.Run("early-close", func(t *testing.T) {
		r, err := NewGzipReader(dirty(first, io.EOF))
		if err != nil {
			t.Fatal(err)
		}
		if err = r.Close(); err != nil {
			t.Fatal(err)
		}
		if err = ConcatZlib(io.Discard, check(t, second)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("header-error", func(t *testing.T) {
		if _, err := NewGzipReader(dirty(nil, io.ErrClosedPipe)); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
		r, err := NewZlibReader(check(t, second))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if _, err := io.Copy(io.Discard, r); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRegressionConcatWriteIsolation(t *testing.T) {
	for _, f := range regressionFormats {
		t.Run(f.name, func(t *testing.T) {
			plain := bytes.Repeat([]byte("private"), 200)
			data := f.pack(t, plain, 0)
			if err := concat(regressionWriter{err: io.ErrClosedPipe}, f.format, Options{}, []io.Reader{bytes.NewReader(data)}); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
			for _, size := range []int{1, BufSize / 2, BufSize * 2} {
				payload := bytes.Repeat([]byte("x"), size)
				packed := f.pack(t, payload, 0)
				var dst bytes.Buffer
				w := writeToFunc(func(p []byte) (int, error) {
					if cap(p) != len(p) {
						t.Errorf("write exposed spare capacity: len=%d cap=%d", len(p), cap(p))
					}
					return dst.Write(p)
				})
				if err := concat(w, f.format, Options{}, []io.Reader{bytes.NewReader(packed)}); err != nil {
					t.Fatal(err)
				}
				assertStandard(t, f, dst.Bytes(), payload)
			}
		})
	}
}

func TestRegressionBufferedDirectWriteIsolation(t *testing.T) {
	// The caller owns the buffered writer, but large writes can bypass its
	// buffer and pass the pooled input directly to the underlying destination.
	var dst bytes.Buffer
	var w *bufio.Writer
	var direct bool
	w = bufio.NewWriter(writeToFunc(func(p []byte) (int, error) {
		if len(p) > w.Size() {
			direct = true
			if cap(p) != len(p) {
				t.Errorf("direct write exposed spare capacity: len=%d cap=%d", len(p), cap(p))
			}
		}
		return dst.Write(p)
	}))
	f := regressionFormats[0]
	plain := bytes.Repeat([]byte("x"), BufSize/2)
	if err := ConcatGzip(w, bytes.NewReader(f.pack(t, plain, 0))); err != nil {
		t.Fatal(err)
	}
	if !direct {
		t.Fatal("expected a direct write")
	}
	assertStandard(t, f, dst.Bytes(), plain)
}

func TestRegressionStreamReset(t *testing.T) {
	// Inspect reset directly, independent of whether sync.Pool returns the
	// same stream to the next request. End with a short read and short flush.
	f := regressionFormats[0]
	plain := bytes.Repeat([]byte("x"), 2*BufSize+17)
	src := bytes.NewReader(f.pack(t, plain, 0))
	r, err := NewGzipReader(inputFunc(src.Read))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if n, err := io.Copy(io.Discard, r); err != nil || n != int64(len(plain)) {
		t.Fatalf("read %d bytes: %v", n, err)
	}
	s := r.(*streamReader).stream
	s.sink.dst = io.Discard
	s.writer.Reset(&s.sink)
	if _, err := s.writer.WriteString("previous flush"); err != nil {
		t.Fatal(err)
	}
	if err := s.writer.Flush(); err != nil {
		t.Fatal(err)
	}
	s.sink.dst = regressionWriter{err: io.ErrClosedPipe}
	if _, err := s.writer.WriteString("short"); err != nil {
		t.Fatal(err)
	}
	if err := s.writer.Flush(); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	s.reset()
	if s.input.r != nil || s.sink.dst != nil || s.writer.Buffered() != 0 {
		t.Fatal("reset retained a source, destination or pending write")
	}
	for name, buf := range map[string][]byte{
		"input":  s.input.data,
		"output": s.output,
		"writer": s.writer.AvailableBuffer(),
	} {
		for i, b := range buf[:cap(buf)] {
			if b != 0 {
				t.Fatalf("reset left data in %s at offset %d", name, i)
			}
		}
	}
}
