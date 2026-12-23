# deflatejoin

Join gzip members or zlib streams into a single stream without recompression.
The library inflates each input once to validate it, then reuses its compressed
blocks using the alignment algorithm from Mark Adler's
[gzjoin.c](https://github.com/madler/zlib/blob/develop/examples/gzjoin.c).

Requires Go 1.22 or later. The decoder and checksums use
[github.com/zhyee/zlib-go](https://github.com/zhyee/zlib-go).
Builds work with `CGO_ENABLED=0` and require no C compiler or system zlib.

## Install

```shell
go get github.com/zhyee/deflatejoin
```

## Example

`func ConcatGzip(w io.Writer, inputs ...io.Reader) error`

`func ConcatZlib(w io.Writer, inputs ...io.Reader) error`

```go
package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"log"
	"os"
	"strings"

	"github.com/zhyee/deflatejoin"
)

func gzCompress(s string) io.Reader {
	out := new(bytes.Buffer)
	gw := gzip.NewWriter(out)
	if _, err := io.WriteString(gw, s); err != nil {
		panic(err)
	}

	if err := gw.Close(); err != nil {
		panic(err)
	}
	return out
}

func main() {
	gz1 := gzCompress(strings.Repeat("hello world\n", 10))
	gz2 := gzCompress(strings.Repeat("hello deflate\n", 10))
	gz3 := gzCompress(strings.Repeat("hello gzip\n", 10))

	joined := new(bytes.Buffer)
	// for zlib files concatenating you can use dfjoin.ConcatZlib instead.
	if err := dfjoin.ConcatGzip(joined, gz1, gz2, gz3); err != nil {
		log.Fatalf("unable to concat gzip files: %v", err)
	}

	gr, err := gzip.NewReader(joined)
	if err != nil {
		log.Fatalf("unable to decompress: %v", err)
	}
	defer gr.Close()

	if _, err = io.Copy(os.Stdout, gr); err != nil {
		log.Fatalf("decompress: %v", err)
	}
}
```

## Validation and streaming behavior

- All inputs are validated, including calls with only one input. gzip header
  CRC, data CRC and ISIZE, and zlib Adler-32 are checked. Truncated streams fail.
- `ConcatGzip` includes every member of every input. It produces one gzip member.
  `NewGzipReader` reads all members, like Go's default gzip reader.
- The decoder enforces the window declared by zlib CINFO for all matches,
  including matches within the current output buffer.
- Each `ConcatZlib` input must contain exactly one zlib stream. Trailing bytes
  and preset dictionaries are rejected (`ErrTrailingData`, `ErrDictionary`).
  `NewZlibReader` reads one stream and may read ahead in its underlying reader.
- Output headers are normalized, so names, comments and timestamps are not
  preserved. Compressed output bytes can change even for a single input. An
  empty final deflate block completes the output; data is never recompressed.
- An error can occur after output has been written. Discard incomplete output;
  callers needing atomic file replacement should write to a temporary file.
- Read to EOF to validate all data. Closing early releases resources without
  validating unread data. Close is idempotent, does not close the source, and
  subsequent reads return `ErrClosed`. A reader must not be used concurrently.
  Independent readers and concatenations can run concurrently.
- Call `Close` even after EOF or an error to return the decoder and buffers
  to the pool. Each member starts with a fresh decoding state. Concatenation
  returns these resources automatically on success and failure.
- Readers also implement `io.WriterTo`: `io.Copy(dst, reader)` writes directly
  from the internal decompression buffer, avoiding an intermediate copy through
  `Read`. `Read` and `WriteTo` can be interleaved sequentially. `WriteTo` validates
  trailers and returns nil at EOF; after a destination error, unwritten buffered
  data remains available. A short write without an error returns `io.ErrShortWrite`.
  `WriteTo` leaves both streams open. Calling it after `Close` returns `ErrClosed`.
- A saved terminal error or EOF remains stable if the context is later canceled.
  Bytes produced together with a decoding error are returned before that error.
  Cancellation during an active read stops delivery of otherwise buffered data.
- Reads can return available data without filling a 32 KiB input buffer. gzip
  readers need source EOF to know there are no more members; concatenation
  requires EOF on each input to detect additional members or trailing bytes.
- `IEEECrc32Combine` and `Adler32Combine` require a nonnegative second-input
  length. They panic on a negative length rather than loop indefinitely.

### Optional resource limits

Existing APIs have unlimited defaults. For external input, the `WithOptions`
variants accept a context, total compressed- and uncompressed-byte limits,
a member-count limit, and a per-header byte limit. Zero means unlimited;
negative limits are rejected. For example:

```go
err := dfjoin.ConcatGzipWithOptions(dst, dfjoin.Options{
    Context: ctx,
    MaxUncompressedBytes: 128 << 20,
    MaxCompressedBytes: 32 << 20,
    MaxMembers: 1000,
    MaxHeaderBytes: 64 << 10,
}, inputs...)
```

`NewGzipReaderWithOptions`, `NewZlibReaderWithOptions`, and
`ConcatZlibWithOptions` accept the same options. Limits apply across all inputs
and members in an operation; exceeding a limit returns `ErrLimitExceeded`.
`MaxMembers` counts each gzip member, including empty members, or each zlib
input stream. `MaxCompressedBytes` includes headers, trailers and source
read-ahead; `NewZlibReader` still reads only one stream, so trailing bytes already
read into its buffer count toward that limit as well. `MaxHeaderBytes` is per
header, rather than a total across members.

Input reads and inflate output buffers are sized to the remaining byte budget.
At an exact byte limit, at most one additional byte may be read or inflated to
distinguish a complete stream from excess data. A compressed probe byte is not
decoded, and an uncompressed probe byte is not returned by a Reader. Failed
concatenations still require callers to discard any partial compressed output.
An exactly sized, valid input succeeds, including any empty final blocks or
members that fit the other limits. Like all input reads, an EOF probe can block.

Context cancellation is checked between reads, writes and inflate calls, but
cannot interrupt a blocked underlying read or write. Configure transport
timeouts/deadlines as well when using network streams.

### Verification

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=1 go test -race ./... -run 'TestRegression|TestCorrectness|TestReaderWriteTo'
go test . -run '^$' -fuzz '^FuzzRawDeflate$' -fuzztime=30s
go test . -run '^$' -fuzz '^FuzzConcatRoundTrip$' -fuzztime=30s
go test . -run '^$' -fuzz '^FuzzDeclaredWindow$' -fuzztime=30s
```

The regression suite covers block and buffer boundaries, short reads, header
and trailer corruption, multiple members, resource limits, writer failures,
partial data on errors, and closed-reader behavior. Some legacy tests expand
more than 4 GiB of data to check gzip ISIZE wrapping and can take longer.
The Go race detector requires cgo. For a pure Go cross-build, use
`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./...`.

To test changes in a sibling checkout of zlib-go, run
`go work init . ../zlib-go` in a checkout without a workspace.
Use `GOWORK=off CGO_ENABLED=0 go test ./...` to verify the version in `go.mod`.

## Benchmarks

`BenchmarkSmallStreams` measures 64-byte inputs, both individually and in batches
of 512. It measures 512 gzip members in a single input separately from 512
independent inputs. It reuses the source readers to isolate library allocations.
`BenchmarkReaderCopy` compares `WriteTo` with 8 KiB and 32 KiB `Read` buffers
on 1 MiB inputs and reports the number of destination writes.

```sh
CGO_ENABLED=0 go test . -run '^$' -bench '^BenchmarkSmallStreams$' -benchmem -count=5
CGO_ENABLED=0 go test . -run '^$' -bench '^Benchmark(ReaderCopy|ConcatGzip|ConcatZlib)$' -benchmem
```
