package dfjoin

import (
	"math/bits"

	zlib "github.com/zhyee/zlib-go"
)

const AdlerBase = 65521

// x2nTable[k] is the CRC operator for 2^k bits. Reuse these powers across members.
var x2nTable = [32]uint32{
	0x40000000, 0x20000000, 0x08000000, 0x00800000, 0x00008000,
	0xedb88320, 0xb1e6b092, 0xa06a2517, 0xed627dae, 0x88d14467,
	0xd7bbfe6a, 0xec447f11, 0x8e7ea170, 0x6427800e, 0x4d47bae0,
	0x09fe548f, 0x83852d0f, 0x30362f1a, 0x7b5a9cc3, 0x31fec169,
	0x9fec022a, 0x6c8dedc4, 0x15d6874d, 0x5fde7a4e, 0xbad90e37,
	0x2e4e5eef, 0x4eaba214, 0xa8a472c0, 0x429a969e, 0x148d302a,
	0xc40ba6d0, 0xc4e22c3c,
}

// IEEECrc32Combine combines IEEE CRC-32 checksums. crc2SourceLen is the
// uncompressed length of the second input and must be nonnegative; otherwise it panics.
func IEEECrc32Combine(crc1, crc2 uint32, crc2SourceLen int64) uint32 {
	if crc2SourceLen < 0 {
		panic("deflatejoin: negative source length")
	}
	// Apply one precomputed shift per set bit in the byte count.
	for n := uint64(crc2SourceLen); n != 0; n &= n - 1 {
		op := x2nTable[(bits.TrailingZeros64(n)+3)&31]
		crc1 = zlib.CRC32CombineOp(crc1, 0, op)
	}
	return crc1 ^ crc2
}

// Adler32Combine combines Adler-32 checksums. adler2SourceLen must be
// nonnegative; otherwise it panics.
func Adler32Combine(adler1, adler2 uint32, adler2SourceLen int64) uint32 {
	if adler2SourceLen < 0 {
		panic("deflatejoin: negative source length")
	}
	return zlib.Adler32Combine(adler1, adler2, adler2SourceLen)
}
