// Package chunks reads Minecraft Anvil region files (.mca) and reports
// per-chunk metadata such as InhabitedTime, on-disk size and the header
// timestamp.
package chunks

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	nbtlib "github.com/Tnze/go-mc/nbt"
)

const (
	// SectorSize is the size of one region file sector in bytes.
	SectorSize = 4096
	// HeaderSize is the size of the region header (locations + timestamps).
	HeaderSize = 2 * SectorSize
	// ChunksPerRegion is the number of chunk slots in a region (32x32).
	ChunksPerRegion = 1024
	// TicksPerSecond is the game tick rate InhabitedTime is counted in.
	TicksPerSecond = 20
)

// Compression types stored in the chunk payload header.
const (
	CompressionGzip         byte = 1
	CompressionZlib         byte = 2
	CompressionNone         byte = 3
	CompressionLZ4          byte = 4
	compressionExternalFlag byte = 0x80
)

// ErrUnsupportedCompression is returned for chunks using a compression type
// this package cannot decode (LZ4 or unknown).
var ErrUnsupportedCompression = errors.New("unsupported chunk compression")

// Region identifies a region file r.<X>.<Z>.mca.
type Region struct {
	Path string
	X, Z int32
}

var regionNameRE = regexp.MustCompile(`^r\.(-?\d+)\.(-?\d+)\.mca$`)

// ParseRegionName parses a region file name (r.<x>.<z>.mca).
func ParseRegionName(name string) (x, z int32, ok bool) {
	m := regionNameRE.FindStringSubmatch(name)
	if m == nil {
		return 0, 0, false
	}
	rx, err1 := strconv.ParseInt(m[1], 10, 32)
	rz, err2 := strconv.ParseInt(m[2], 10, 32)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return int32(rx), int32(rz), true
}

// RegionFileName returns the file name of the region at (x, z).
func RegionFileName(x, z int32) string {
	return fmt.Sprintf("r.%d.%d.mca", x, z)
}

// ChunkCoords returns the absolute chunk coordinates of slot i in the region.
func (r Region) ChunkCoords(i int) (x, z int32) {
	return r.X*32 + int32(i%32), r.Z*32 + int32(i/32)
}

// ExternalChunkPath returns the .mcc path an oversized chunk at absolute
// chunk coords (x, z) is stored in, next to the region file.
func (r Region) ExternalChunkPath(x, z int32) string {
	return ExternalChunkPath(filepath.Dir(r.Path), x, z)
}

// ExternalChunkPath returns dir/c.<x>.<z>.mcc.
func ExternalChunkPath(dir string, x, z int32) string {
	return filepath.Join(dir, fmt.Sprintf("c.%d.%d.mcc", x, z))
}

// ListRegions returns the region files in dir sorted by (X, Z). A missing dir
// yields no regions and no error.
func ListRegions(dir string) ([]Region, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var regions []Region
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		x, z, ok := ParseRegionName(e.Name())
		if !ok {
			continue
		}
		regions = append(regions, Region{Path: filepath.Join(dir, e.Name()), X: x, Z: z})
	}
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].X != regions[j].X {
			return regions[i].X < regions[j].X
		}
		return regions[i].Z < regions[j].Z
	})
	return regions, nil
}

// Location is one slot of the region header.
type Location struct {
	// Offset is the first sector of the chunk payload (0 = empty slot).
	Offset uint32
	// Sectors is the number of sectors the payload occupies.
	Sectors uint8
	// Timestamp is the last-save time from the header's timestamp table.
	Timestamp time.Time
}

// Empty reports whether the slot holds no chunk.
func (l Location) Empty() bool { return l.Offset == 0 && l.Sectors == 0 }

// Header is the parsed 8 KiB region header, indexed by slot (x%32 + z%32*32).
type Header [ChunksPerRegion]Location

// ReadHeader parses the region header. A zero-length file yields an empty
// header; a file shorter than HeaderSize is an error.
func ReadHeader(r io.ReaderAt) (*Header, error) {
	buf := make([]byte, HeaderSize)
	n, err := r.ReadAt(buf, 0)
	if n == 0 && (err == nil || errors.Is(err, io.EOF)) {
		return &Header{}, nil
	}
	if n < HeaderSize {
		if err == nil || errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("read region header: %w", err)
	}
	var h Header
	for i := 0; i < ChunksPerRegion; i++ {
		loc := binary.BigEndian.Uint32(buf[i*4:])
		ts := binary.BigEndian.Uint32(buf[SectorSize+i*4:])
		h[i] = Location{Offset: loc >> 8, Sectors: uint8(loc & 0xff)}
		if ts != 0 {
			h[i].Timestamp = time.Unix(int64(ts), 0)
		}
	}
	return &h, nil
}

// ReadChunkData reads and decompresses the NBT payload of one chunk. ext is
// the path of the chunk's .mcc file, used when the payload is stored
// externally (oversized chunks). It returns the decompressed NBT bytes and
// whether the payload was external.
func ReadChunkData(r io.ReaderAt, loc Location, ext string) (data []byte, external bool, err error) {
	if loc.Offset < 2 {
		return nil, false, fmt.Errorf("chunk offset %d overlaps header", loc.Offset)
	}
	if loc.Sectors == 0 {
		return nil, false, errors.New("chunk has zero sectors")
	}
	var head [5]byte
	if _, err := r.ReadAt(head[:], int64(loc.Offset)*SectorSize); err != nil {
		return nil, false, fmt.Errorf("read chunk header: %w", err)
	}
	length := binary.BigEndian.Uint32(head[:4])
	compression := head[4]

	if compression&compressionExternalFlag != 0 {
		raw, err := os.ReadFile(ext)
		if err != nil {
			return nil, true, fmt.Errorf("read external chunk: %w", err)
		}
		data, err := decompress(compression&^compressionExternalFlag, raw)
		return data, true, err
	}

	if length < 1 || int64(length)+4 > int64(loc.Sectors)*SectorSize {
		return nil, false, fmt.Errorf("chunk length %d does not fit in %d sectors", length, loc.Sectors)
	}
	raw := make([]byte, length-1)
	if _, err := r.ReadAt(raw, int64(loc.Offset)*SectorSize+5); err != nil {
		return nil, false, fmt.Errorf("read chunk payload: %w", err)
	}
	data, err = decompress(compression, raw)
	return data, false, err
}

func decompress(compression byte, raw []byte) ([]byte, error) {
	var rc io.ReadCloser
	var err error
	switch compression {
	case CompressionGzip:
		rc, err = gzip.NewReader(bytes.NewReader(raw))
	case CompressionZlib:
		rc, err = zlib.NewReader(bytes.NewReader(raw))
	case CompressionNone:
		return raw, nil
	case CompressionLZ4:
		return nil, fmt.Errorf("%w: lz4", ErrUnsupportedCompression)
	default:
		return nil, fmt.Errorf("%w: type %d", ErrUnsupportedCompression, compression)
	}
	if err != nil {
		return nil, fmt.Errorf("decompress: %w", err)
	}
	defer rc.Close()
	out, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("decompress: %w", err)
	}
	return out, nil
}

// chunkNBT holds the few fields read from a chunk. Chunks saved since 1.18
// keep them at the root; older ones nest them under Level.
type chunkNBT struct {
	InhabitedTime *int64 `nbt:"InhabitedTime"`
	XPos          *int32 `nbt:"xPos"`
	ZPos          *int32 `nbt:"zPos"`
	Level         *struct {
		InhabitedTime *int64 `nbt:"InhabitedTime"`
		XPos          *int32 `nbt:"xPos"`
		ZPos          *int32 `nbt:"zPos"`
	} `nbt:"Level"`
}

// ChunkInfo is the subset of a chunk's NBT this package decodes.
type ChunkInfo struct {
	InhabitedTicks int64
	// HasPos is true when the NBT carried xPos/zPos.
	HasPos     bool
	XPos, ZPos int32
}

// DecodeChunkInfo decodes InhabitedTime and xPos/zPos from uncompressed chunk
// NBT, handling both the 1.18+ (root) and older (Level) layouts. A chunk with
// no InhabitedTime reports 0 ticks.
func DecodeChunkInfo(data []byte) (ChunkInfo, error) {
	var c chunkNBT
	if err := nbtlib.Unmarshal(data, &c); err != nil {
		return ChunkInfo{}, err
	}
	inhabited, x, z := c.InhabitedTime, c.XPos, c.ZPos
	if c.Level != nil {
		if inhabited == nil {
			inhabited = c.Level.InhabitedTime
		}
		if x == nil {
			x, z = c.Level.XPos, c.Level.ZPos
		}
	}
	var info ChunkInfo
	if inhabited != nil {
		info.InhabitedTicks = *inhabited
	}
	if x != nil && z != nil {
		info.HasPos, info.XPos, info.ZPos = true, *x, *z
	}
	return info, nil
}

// Chunk is one chunk found while scanning a region.
type Chunk struct {
	// X, Z are absolute chunk coordinates (from the slot position).
	X, Z int32
	// Index is the slot in the region header (0..1023).
	Index int
	// InhabitedTicks is the chunk's InhabitedTime (20 ticks per second).
	InhabitedTicks int64
	// SizeBytes is the on-disk size: allocated sectors * 4096, plus the
	// .mcc file size for oversized chunks.
	SizeBytes int64
	// Timestamp is the header's last-save time (zero if unset).
	Timestamp time.Time
	// External is true when the payload lives in a c.<x>.<z>.mcc file.
	External bool
}

// Inhabited returns InhabitedTicks as a duration.
func (c Chunk) Inhabited() time.Duration {
	return time.Duration(c.InhabitedTicks) * time.Second / TicksPerSecond
}

// ChunkError is a chunk that could not be read. Scanning continues past it.
type ChunkError struct {
	Region string
	X, Z   int32
	Index  int
	// SizeBytes is the chunk's allocated size, as for Chunk.SizeBytes.
	SizeBytes int64
	Err       error
}

func (e *ChunkError) Error() string {
	return fmt.Sprintf("%s: chunk %d,%d: %v", filepath.Base(e.Region), e.X, e.Z, e.Err)
}

func (e *ChunkError) Unwrap() error { return e.Err }

// ScanRegion reads every chunk in a region file, calling fn for each one that
// decodes. Chunks that fail to read are returned as ChunkErrors; the returned
// error is only set when the file itself can't be read (open failure or a
// truncated header).
func ScanRegion(r Region, fn func(Chunk)) ([]*ChunkError, error) {
	f, err := os.Open(r.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	h, err := ReadHeader(f)
	if err != nil {
		return nil, err
	}

	var errs []*ChunkError
	for i, loc := range h {
		if loc.Empty() {
			continue
		}
		x, z := r.ChunkCoords(i)
		size := int64(loc.Sectors) * SectorSize
		ext := r.ExternalChunkPath(x, z)

		data, external, err := ReadChunkData(f, loc, ext)
		if external {
			if st, statErr := os.Stat(ext); statErr == nil {
				size += st.Size()
			}
		}
		var info ChunkInfo
		if err == nil {
			info, err = DecodeChunkInfo(data)
		}
		if err != nil {
			errs = append(errs, &ChunkError{Region: r.Path, X: x, Z: z, Index: i, SizeBytes: size, Err: err})
			continue
		}
		fn(Chunk{
			X: x, Z: z, Index: i,
			InhabitedTicks: info.InhabitedTicks,
			SizeBytes:      size,
			Timestamp:      loc.Timestamp,
			External:       external,
		})
	}
	return errs, nil
}

// RegionError is a region file that could not be read at all.
type RegionError struct {
	Region string
	Err    error
}

func (e *RegionError) Error() string {
	return fmt.Sprintf("%s: %v", filepath.Base(e.Region), e.Err)
}

func (e *RegionError) Unwrap() error { return e.Err }

// DirScan summarises a ScanDir run.
type DirScan struct {
	// Regions is the number of region files found.
	Regions int
	// ChunkErrors are chunks that couldn't be read.
	ChunkErrors []*ChunkError
	// RegionErrors are region files that couldn't be read at all.
	RegionErrors []*RegionError
}

// ScanDir scans every region file in dir, calling fn for each readable chunk.
// Unreadable chunks and region files are collected in the result rather than
// aborting the scan. The error is only set when dir can't be listed.
func ScanDir(dir string, fn func(Region, Chunk)) (*DirScan, error) {
	regions, err := ListRegions(dir)
	if err != nil {
		return nil, err
	}
	res := &DirScan{Regions: len(regions)}
	for _, r := range regions {
		r := r
		errs, err := ScanRegion(r, func(c Chunk) { fn(r, c) })
		res.ChunkErrors = append(res.ChunkErrors, errs...)
		if err != nil {
			res.RegionErrors = append(res.RegionErrors, &RegionError{Region: r.Path, Err: err})
		}
	}
	return res, nil
}
