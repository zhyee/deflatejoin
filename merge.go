package dfjoin

import (
	"bufio"
	"errors"
	"fmt"
	"io"

	zlib "github.com/zhyee/zlib-go"
)

func concat(w io.Writer, format streamFormat, opts Options, inputs []io.Reader) error {
	if len(inputs) == 0 {
		return errors.New("empty sources")
	}
	s, err := acquireStream(nil, opts)
	if err != nil {
		return err
	}
	defer s.release()
	// Preserve NewWriter's flush behavior for a caller-owned buffered writer.
	out := &s.writer
	if bw, ok := w.(*bufio.Writer); ok {
		out = bufio.NewWriter(bw)
	} else {
		s.sink.dst = w
		out.Reset(&s.sink)
	}
	if _, err = out.Write(format.header()); err != nil {
		return err
	}
	var sum, size uint32
	for i, input := range inputs {
		s.input.setSource(input)
		for member := 0; ; member++ {
			if err = s.startMember(format); err != nil {
				return fmt.Errorf("input %d member %d header: %w", i, member, err)
			}
			memberSum, memberSize, ex := s.copyMember(out, format)
			if ex != nil {
				return fmt.Errorf("input %d member %d: %w", i, member, ex)
			}
			if s.input.budget.members == 1 {
				sum = memberSum
			} else if format == gzipFormat {
				sum = IEEECrc32Combine(sum, memberSum, memberSize)
			} else {
				sum = Adler32Combine(sum, memberSum, memberSize)
			}
			size += uint32(memberSize)
			err = s.input.ensure()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("input %d: %w", i, err)
			}
			if format == zlibFormat {
				return ErrTrailingData
			}
		}
	}
	// Every copied member is non-final and byte aligned. Finish with an empty
	// stored block, so no look-ahead or buffering of an entire member is needed.
	if _, err = out.WriteString("\x01\x00\x00\xff\xff"); err != nil {
		return err
	}
	if _, err = out.Write(format.appendTrailer(s.input.scratch[:0], sum, size)); err != nil {
		return err
	}
	if err = s.input.budget.check(); err != nil {
		return err
	}
	return out.Flush()
}

func (s *stream) copyMember(w *bufio.Writer, format streamFormat) (uint32, int64, error) {
	in := &s.input
	start := in.pos
	alignedHeader := true
	sum := format.initialSum()
	var size int64
	drain := false
	for {
		if in.pos == in.end && !drain {
			if _, err := w.Write(in.data[start:in.pos:in.pos]); err != nil {
				return 0, 0, err
			}
			if err := in.ensure(); err != nil {
				return 0, 0, required(err)
			}
			start = in.pos
		}
		before := in.pos
		result, err := s.step(zlib.BlockFlush)
		if err != nil {
			return 0, 0, err
		}
		// Let the inflater see the original BFINAL before editing the copy.
		if alignedHeader {
			in.data[before] &^= 1
			alignedHeader = false
		}
		drain = result.NeedOutput
		n := result.Produced
		if err = in.budget.add(n); err != nil {
			return 0, 0, err
		}
		if n != 0 {
			sum = format.updateSum(sum, s.output[:n])
		}
		size += int64(n)
		if !result.BlockEnd {
			if result.StreamEnd {
				return 0, 0, errors.New("deflatejoin: missing final block boundary")
			}
			continue
		}
		bits := int(result.UnusedBits)
		if result.LastBlock {
			if in.pos <= start {
				return 0, 0, errors.New("deflatejoin: invalid final block position")
			}
			if _, err = w.Write(in.data[start : in.pos-1 : in.pos-1]); err != nil {
				return 0, 0, err
			}
			if err = alignMember(w, in.data[in.pos-1], bits); err != nil {
				return 0, 0, err
			}
			if err = format.readTrailer(in, sum, uint32(size)); err != nil {
				return 0, 0, err
			}
			return sum, size, nil
		}
		alignedHeader = bits == 0
		if !alignedHeader {
			if in.pos == 0 {
				return 0, 0, errors.New("deflatejoin: invalid block position")
			}
			// The inflater already holds the next block's BFINAL in its bit buffer.
			in.data[in.pos-1] &^= 1 << (8 - bits)
		}
	}
}

// Append empty non-final blocks to align the next member to a byte boundary.
// This is the block alignment algorithm from Mark Adler's gzjoin example.
func alignMember(w *bufio.Writer, last byte, bits int) error {
	if bits == 0 {
		return w.WriteByte(last)
	}
	last &= byte((int(0x100) >> bits) - 1)
	if bits&1 != 0 {
		if err := w.WriteByte(last); err != nil {
			return err
		}
		if bits == 1 {
			if err := w.WriteByte(0); err != nil {
				return err
			}
		}
		_, err := w.WriteString("\x00\x00\xff\xff")
		return err
	}
	for ; bits >= 2; bits -= 2 {
		if err := w.WriteByte(last | byte(1<<(9-bits))); err != nil {
			return err
		}
		last = 0
	}
	return w.WriteByte(0)
}
