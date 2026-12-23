package dfjoin

import (
	"bytes"
	"fmt"
	"io"
	"testing"
)

// Reuse the sources so allocations come from the operation being measured.
func BenchmarkSmallStreams(b *testing.B) {
	plain := bytes.Repeat([]byte("x"), 64)
	for _, f := range regressionFormats {
		data := f.pack(b, plain, -1)
		b.Run(f.name+"/Read", func(b *testing.B) {
			var src bytes.Reader
			b.ReportAllocs()
			b.SetBytes(int64(len(plain)))
			for i := 0; i < b.N; i++ {
				src.Reset(data)
				r, err := newReader(&src, f.format, Options{})
				if err != nil {
					b.Fatal(err)
				}
				n, err := io.Copy(io.Discard, r)
				closeErr := r.Close()
				if n != int64(len(plain)) || err != nil || closeErr != nil {
					b.Fatalf("read %d bytes, copy %v, close %v", n, err, closeErr)
				}
			}
		})
		if f.format == gzipFormat {
			b.Run("gzip/MultiMember/512", func(b *testing.B) {
				members := bytes.Repeat(data, 512)
				var src bytes.Reader
				b.ReportAllocs()
				b.SetBytes(int64(len(plain) * 512))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					src.Reset(members)
					if err := ConcatGzip(io.Discard, &src); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		for _, count := range []int{1, 512} {
			b.Run(fmt.Sprintf("%s/Concat/%d", f.name, count), func(b *testing.B) {
				readers := make([]bytes.Reader, count)
				inputs := make([]io.Reader, count)
				for j := range readers {
					inputs[j] = &readers[j]
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(plain) * count))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					for j := range readers {
						readers[j].Reset(data)
					}
					if err := concat(io.Discard, f.format, Options{}, inputs); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
