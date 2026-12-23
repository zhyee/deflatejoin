package dfjoin

import (
	"bytes"
	"compress/gzip"
	stdzlib "compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"

	zlib "github.com/zhyee/zlib-go"
)

var (
	ErrHeader       = gzip.ErrHeader
	ErrChecksum     = gzip.ErrChecksum
	ErrCheckSize    = errors.New("gzip: invalid trailer size")
	ErrZlibHeader   = errors.New("zlib: invalid header")
	ErrZlibSum      = errors.New("zlib: invalid checksum")
	ErrDictionary   = stdzlib.ErrDictionary
	ErrTrailingData = errors.New("zlib: trailing data after stream")
)

type streamFormat bool

const (
	zlibFormat streamFormat = false
	gzipFormat streamFormat = true
)

func (f streamFormat) initialSum() uint32 {
	if f == gzipFormat {
		return 0
	}
	return 1
}

func (f streamFormat) updateSum(sum uint32, p []byte) uint32 {
	if f == gzipFormat {
		return zlib.UpdateCRC32(sum, p)
	}
	return zlib.UpdateAdler32(sum, p)
}

var (
	gzipHeader = [...]byte{31, 139, 8, 0, 0, 0, 0, 0, 0, 255}
	zlibHeader = [...]byte{120, 156}
)

func (f streamFormat) header() []byte {
	if f == gzipFormat {
		return gzipHeader[:]
	}
	return zlibHeader[:]
}

type headerReader struct {
	in    *compressedInput
	count int64
	crc   uint32
	fhcrc bool
}

func (h *headerReader) account(p []byte) {
	h.count += int64(len(p))
	if h.fhcrc {
		h.crc = zlib.UpdateCRC32(h.crc, p)
	}
}

func (h *headerReader) read(p []byte) error {
	limit := h.in.budget.MaxHeaderBytes
	if limit > 0 && int64(len(p)) > limit-h.count {
		return ErrLimitExceeded
	}
	if err := h.in.readFull(p); err != nil {
		return err
	}
	h.account(p)
	return nil
}

func (h *headerReader) skip(n int) error {
	in := h.in
	if limit := in.budget.MaxHeaderBytes; limit > 0 && int64(n) > limit-h.count {
		return ErrLimitExceeded
	}
	for n > 0 {
		if err := in.ensure(); err != nil {
			return required(err)
		}
		count := min(n, in.end-in.pos)
		h.account(in.data[in.pos : in.pos+count])
		in.pos += count
		n -= count
	}
	return nil
}

func (h *headerReader) text() error {
	in := h.in
	limit := in.budget.MaxHeaderBytes
	for {
		if limit > 0 && h.count >= limit {
			return ErrLimitExceeded
		}
		if err := in.ensure(); err != nil {
			return required(err)
		}
		p := in.data[in.pos:in.end]
		if limit > 0 && int64(len(p)) > limit-h.count {
			p = p[:limit-h.count]
		}
		end := bytes.IndexByte(p, 0)
		if end >= 0 {
			p = p[:end+1]
		}
		in.pos += len(p)
		h.account(p)
		if end >= 0 {
			return nil
		}
	}
}

func (f streamFormat) readHeader(in *compressedInput) error {
	if err := in.budget.nextMember(); err != nil {
		return err
	}
	h := headerReader{in: in}
	p := in.scratch[:]
	in.windowBits = 15
	if f == zlibFormat {
		if err := h.read(p[:2]); err != nil {
			return err
		}
		if p[0]&15 != 8 || p[0]>>4 > 7 || binary.BigEndian.Uint16(p[:2])%31 != 0 {
			return ErrZlibHeader
		}
		if p[1]&32 != 0 {
			return ErrDictionary
		}
		in.windowBits = 8 + int(p[0]>>4)
		return nil
	}
	if err := h.read(p); err != nil {
		return err
	}
	if p[0] != 31 || p[1] != 139 || p[2] != 8 || p[3]&0xe0 != 0 {
		return ErrHeader
	}
	flags := p[3]
	if flags&2 != 0 {
		h.fhcrc = true
		h.crc = zlib.CRC32(p)
	}
	if flags&4 != 0 {
		if err := h.read(p[:2]); err != nil {
			return err
		}
		if err := h.skip(int(binary.LittleEndian.Uint16(p[:2]))); err != nil {
			return err
		}
	}
	if flags&8 != 0 {
		if err := h.text(); err != nil {
			return err
		}
	}
	if flags&16 != 0 {
		if err := h.text(); err != nil {
			return err
		}
	}
	if h.fhcrc {
		h.fhcrc = false
		if err := h.read(p[:2]); err != nil {
			return err
		}
		if binary.LittleEndian.Uint16(p[:2]) != uint16(h.crc) {
			return ErrHeader
		}
	}
	return nil
}

func (f streamFormat) readTrailer(in *compressedInput, sum, size uint32) error {
	var p [8]byte
	n := 4
	if f == gzipFormat {
		n = 8
	}
	if err := in.readFull(p[:n]); err != nil {
		return fmt.Errorf("read trailer: %w", err)
	}
	if f == gzipFormat {
		if binary.LittleEndian.Uint32(p[:4]) != sum {
			return ErrChecksum
		}
		if binary.LittleEndian.Uint32(p[4:]) != size {
			return ErrCheckSize
		}
	} else if binary.BigEndian.Uint32(p[:4]) != sum {
		return ErrZlibSum
	}
	return nil
}

func (f streamFormat) appendTrailer(p []byte, sum, size uint32) []byte {
	if f == gzipFormat {
		p = binary.LittleEndian.AppendUint32(p, sum)
		return binary.LittleEndian.AppendUint32(p, size)
	}
	return binary.BigEndian.AppendUint32(p, sum)
}
