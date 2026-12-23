package dfjoin

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	zlib "github.com/zhyee/zlib-go"
)

const BufSize = 1 << 15

// Keep the per-source clearing cost small for streams of unknown length.
const initialInputSize = 1 << 10

// compressedInput retains read-ahead bytes for trailers and subsequent members.
type compressedInput struct {
	r          io.Reader
	data       []byte
	pos, end   int
	pending    error
	budget     budget
	windowBits int
	scratch    [10]byte // largest fixed-size header field
}

// setSource clears the entire slice offered to the previous reader. Read may
// use all of it as scratch space, even on short reads and errors.
func (in *compressedInput) setSource(r io.Reader) {
	clear(in.data)
	in.r, in.pos, in.end, in.pending = r, 0, 0, nil

	// Known in-memory sources can use the right size on the first read.
	size := initialInputSize
	switch src := r.(type) {
	case *bytes.Reader:
		size = src.Len()
	case *bytes.Buffer:
		size = src.Len()
	case *strings.Reader:
		size = src.Len()
	}
	in.data = in.data[:min(cap(in.data), max(1, size))]
}

func (in *compressedInput) ensure() error {
	if err := in.budget.check(); err != nil {
		return err
	}
	if in.pos < in.end {
		return nil
	}
	if in.pending != nil {
		return in.pending
	}
	// Restore the full buffer for streaming sources that fill the first read.
	if in.end == initialInputSize && len(in.data) == initialInputSize {
		in.data = in.data[:cap(in.data)]
	}
	for attempts := 0; attempts < 100; attempts++ {
		if err := in.budget.check(); err != nil {
			return err
		}
		capacity, probe := allowance(in.budget.MaxCompressedBytes, in.budget.compressed, len(in.data))
		n, err := in.r.Read(in.data[:capacity:capacity])
		if n < 0 || n > capacity {
			return errors.New("deflatejoin: invalid reader count")
		}
		if probe && n > 0 {
			in.pos, in.end, in.pending = 0, 0, ErrLimitExceeded
			return ErrLimitExceeded
		}
		in.budget.compressed += int64(n)
		in.pos, in.end, in.pending = 0, n, err
		if n > 0 {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return io.ErrNoProgress
}

// readFull copies fixed-size wrapper fields without making the caller's
// scratch space escape through io.Reader.
func (in *compressedInput) readFull(p []byte) error {
	for len(p) > 0 {
		if err := in.ensure(); err != nil {
			return required(err)
		}
		n := copy(p, in.data[in.pos:in.end])
		in.pos += n
		p = p[n:]
	}
	return nil
}

func required(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// bufio.Writer may forward either its own buffer or a large input slice.
// Expose only the bytes in this write to the destination.
type boundedWriter struct {
	dst  io.Writer
	used int // largest flush or direct write, including failed writes
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	w.used = max(w.used, len(p))
	return w.dst.Write(p[:len(p):len(p)])
}

// Only internal state is pooled. A public reader owns one stream until Close.
type stream struct {
	input      compressedInput
	output     []byte
	outputUsed int // largest prefix written by the inflater since acquisition
	decoder    zlib.Inflater
	writer     bufio.Writer
	sink       boundedWriter
}

var streamPool = sync.Pool{
	New: func() any {
		return &stream{
			input:  compressedInput{data: make([]byte, 0, BufSize)},
			output: make([]byte, BufSize),
		}
	},
}

func acquireStream(r io.Reader, opts Options) (*stream, error) {
	b, err := newBudget(opts)
	if err != nil {
		return nil, err
	}
	if err = b.check(); err != nil {
		return nil, err
	}
	s := streamPool.Get().(*stream)
	s.input.budget = b
	if r != nil {
		s.input.setSource(r)
	}
	return s, nil
}

func (s *stream) reset() {
	// Drop the source, context, pending error and destination. Inflater retains
	// neither slice passed to Inflate. Reset at the next header reuses its window.
	clear(s.input.data)
	s.input = compressedInput{data: s.input.data[:0]}
	clear(s.output[:s.outputUsed])
	s.outputUsed = 0
	if s.sink.dst != nil || s.writer.Buffered() != 0 {
		// Include bytes still buffered on error as well as previous flushes.
		// Direct writes can exceed the size of the internal buffer.
		used := max(s.writer.Buffered(), s.sink.used)
		s.writer.Reset(nil)
		buf := s.writer.AvailableBuffer()
		clear(buf[:min(used, cap(buf))])
		s.sink = boundedWriter{}
	}
}

func (s *stream) release() {
	s.reset()
	streamPool.Put(s)
}

func (s *stream) startMember(format streamFormat) error {
	if err := format.readHeader(&s.input); err != nil {
		return err
	}
	return s.decoder.Reset(s.input.windowBits)
}

// step leaves consumed bytes in place so concat can edit the block flags.
func (s *stream) step(flush zlib.FlushMode) (zlib.InflateResult, error) {
	in := &s.input
	if err := in.budget.check(); err != nil {
		return zlib.InflateResult{}, err
	}
	capacity, _ := allowance(in.budget.MaxUncompressedBytes, in.budget.total, len(s.output))
	result, err := s.decoder.Inflate(s.output[:capacity], in.data[in.pos:in.end], flush)
	s.outputUsed = max(s.outputUsed, result.Produced)
	in.pos += result.Consumed
	if err != nil {
		return result, fmt.Errorf("deflatejoin: inflate failed: %w", err)
	}
	return result, nil
}
