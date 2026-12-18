// Package chunkstest builds synthetic Anvil region files for tests.
package chunkstest

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	nbtlib "github.com/Tnze/go-mc/nbt"
)

// Compression types (mirrors pkg/chunks).
const (
	Gzip byte = 1
	Zlib byte = 2
	None byte = 3
	LZ4  byte = 4
)

const sectorSize = 4096

// Chunk describes one chunk to write into a region.
type Chunk struct {
	// X, Z are absolute chunk coordinates; they must fall inside the region.
	X, Z int32
	// InhabitedTicks is written as InhabitedTime.
	InhabitedTicks int64
	// Compression defaults to Zlib.
	Compression byte
	// External stores the payload in c.<x>.<z>.mcc (oversized chunk).
	External bool
	// Timestamp is the header timestamp (unix seconds).
	Timestamp uint32
	// Legacy nests the fields under a Level compound (pre-1.18 layout).
	Legacy bool
	// NoInhabitedTime omits the InhabitedTime tag.
	NoInhabitedTime bool
	// Padding adds a byte array of this length to the NBT, to make the
	// chunk span more sectors.
	Padding int
	// Payload, if set, is written verbatim as the compressed payload
	// (e.g. garbage to simulate a corrupt chunk).
	Payload []byte
}

type chunkFields struct {
	DataVersion   int32  `nbt:"DataVersion"`
	XPos          int32  `nbt:"xPos"`
	ZPos          int32  `nbt:"zPos"`
	InhabitedTime *int64 `nbt:"InhabitedTime,omitempty"`
	Status        string `nbt:"Status"`
	Padding       []byte `nbt:"Padding,omitempty"`
}

// NBT returns the uncompressed NBT for c.
func NBT(t testing.TB, c Chunk) []byte {
	t.Helper()
	f := chunkFields{DataVersion: 3953, XPos: c.X, ZPos: c.Z, Status: "minecraft:full"}
	if !c.NoInhabitedTime {
		v := c.InhabitedTicks
		f.InhabitedTime = &v
	}
	if c.Padding > 0 {
		f.Padding = make([]byte, c.Padding)
		for i := range f.Padding {
			f.Padding[i] = byte(i * 7919 >> 3) // not trivially compressible
		}
	}
	var v any = f
	if c.Legacy {
		v = struct {
			DataVersion int32       `nbt:"DataVersion"`
			Level       chunkFields `nbt:"Level"`
		}{DataVersion: 1343, Level: f}
	}
	data, err := nbtlib.Marshal(v)
	if err != nil {
		t.Fatalf("marshal chunk nbt: %v", err)
	}
	return data
}

// Compress compresses data with the given type (Gzip, Zlib or None).
func Compress(t testing.TB, compression byte, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch compression {
	case Gzip:
		w := gzip.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case Zlib:
		w := zlib.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case None:
		buf.Write(data)
	default:
		// Unsupported types: emit the raw bytes so readers see the type byte.
		buf.Write(data)
	}
	return buf.Bytes()
}

func floorDiv32(v int32) int32 {
	if v < 0 {
		return (v - 31) / 32
	}
	return v / 32
}

// WriteRegion writes r.<rx>.<rz>.mca (and any .mcc files) into dir and
// returns its path. Chunks outside the region fail the test.
func WriteRegion(t testing.TB, dir string, rx, rz int32, chunks ...Chunk) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 2*sectorSize)
	var body []byte
	nextSector := uint32(2)

	for _, c := range chunks {
		if floorDiv32(c.X) != rx || floorDiv32(c.Z) != rz {
			t.Fatalf("chunk %d,%d is not in region %d,%d", c.X, c.Z, rx, rz)
		}
		compression := c.Compression
		if compression == 0 {
			compression = Zlib
		}
		payload := c.Payload
		if payload == nil {
			payload = Compress(t, compression, NBT(t, c))
		}

		var rec []byte
		if c.External {
			mcc := filepath.Join(dir, fmt.Sprintf("c.%d.%d.mcc", c.X, c.Z))
			if err := os.WriteFile(mcc, payload, 0o644); err != nil {
				t.Fatal(err)
			}
			rec = []byte{0, 0, 0, 1, compression | 0x80}
		} else {
			rec = make([]byte, 5, 5+len(payload))
			binary.BigEndian.PutUint32(rec, uint32(len(payload)+1))
			rec[4] = compression
			rec = append(rec, payload...)
		}
		sectors := (len(rec) + sectorSize - 1) / sectorSize
		padded := make([]byte, sectors*sectorSize)
		copy(padded, rec)

		idx := int((c.X-rx*32)%32 + (c.Z-rz*32)%32*32)
		binary.BigEndian.PutUint32(header[idx*4:], nextSector<<8|uint32(sectors))
		binary.BigEndian.PutUint32(header[sectorSize+idx*4:], c.Timestamp)
		body = append(body, padded...)
		nextSector += uint32(sectors)
	}

	path := filepath.Join(dir, fmt.Sprintf("r.%d.%d.mca", rx, rz))
	if err := os.WriteFile(path, append(header, body...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
