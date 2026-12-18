package chunks_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/chunks/chunkstest"
)

func scan(t *testing.T, path string) (map[[2]int32]chunks.Chunk, []*chunks.ChunkError) {
	t.Helper()
	x, z, ok := chunks.ParseRegionName(filepath.Base(path))
	if !ok {
		t.Fatalf("bad region name %s", path)
	}
	got := map[[2]int32]chunks.Chunk{}
	errs, err := chunks.ScanRegion(chunks.Region{Path: path, X: x, Z: z}, func(c chunks.Chunk) {
		got[[2]int32{c.X, c.Z}] = c
	})
	if err != nil {
		t.Fatalf("ScanRegion: %v", err)
	}
	return got, errs
}

func TestScanRegionCompression(t *testing.T) {
	tests := []struct {
		name  string
		chunk chunkstest.Chunk
	}{
		{"gzip", chunkstest.Chunk{Compression: chunkstest.Gzip}},
		{"zlib", chunkstest.Chunk{Compression: chunkstest.Zlib}},
		{"none", chunkstest.Chunk{Compression: chunkstest.None}},
		{"legacy level layout", chunkstest.Chunk{Legacy: true}},
		{"external mcc", chunkstest.Chunk{External: true}},
		{"external mcc gzip", chunkstest.Chunk{External: true, Compression: chunkstest.Gzip}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.chunk
			c.X, c.Z, c.InhabitedTicks, c.Timestamp = -5, 40, 12345, 1700000000
			path := chunkstest.WriteRegion(t, t.TempDir(), -1, 1, c)

			got, errs := scan(t, path)
			if len(errs) != 0 {
				t.Fatalf("unexpected errors: %v", errs)
			}
			ch, ok := got[[2]int32{-5, 40}]
			if !ok || len(got) != 1 {
				t.Fatalf("got %v, want one chunk at -5,40", got)
			}
			if ch.InhabitedTicks != 12345 {
				t.Errorf("InhabitedTicks = %d", ch.InhabitedTicks)
			}
			if !ch.Timestamp.Equal(time.Unix(1700000000, 0)) {
				t.Errorf("Timestamp = %v", ch.Timestamp)
			}
			if ch.External != c.External {
				t.Errorf("External = %v", ch.External)
			}
			if ch.SizeBytes < chunks.SectorSize {
				t.Errorf("SizeBytes = %d", ch.SizeBytes)
			}
			if c.External {
				mcc, err := os.Stat(filepath.Join(filepath.Dir(path), "c.-5.40.mcc"))
				if err != nil {
					t.Fatal(err)
				}
				if ch.SizeBytes != chunks.SectorSize+mcc.Size() {
					t.Errorf("SizeBytes = %d, want sector + mcc %d", ch.SizeBytes, mcc.Size())
				}
			}
		})
	}
}

func TestScanRegionSlotsAndSizes(t *testing.T) {
	path := chunkstest.WriteRegion(t, t.TempDir(), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0, InhabitedTicks: 1},
		chunkstest.Chunk{X: 31, Z: 31, InhabitedTicks: 2},
		chunkstest.Chunk{X: 3, Z: 1, Compression: chunkstest.None, Padding: 5000},
		chunkstest.Chunk{X: 4, Z: 1, NoInhabitedTime: true},
	)
	got, errs := scan(t, path)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(got) != 4 {
		t.Fatalf("got %d chunks, want 4 (empty slots skipped)", len(got))
	}
	if got[[2]int32{31, 31}].Index != 1023 {
		t.Errorf("index of 31,31 = %d", got[[2]int32{31, 31}].Index)
	}
	if got[[2]int32{3, 1}].SizeBytes != 2*chunks.SectorSize {
		t.Errorf("padded chunk size = %d, want 2 sectors", got[[2]int32{3, 1}].SizeBytes)
	}
	if got[[2]int32{4, 1}].InhabitedTicks != 0 {
		t.Errorf("missing InhabitedTime should be 0")
	}
}

func TestScanRegionCorruptChunks(t *testing.T) {
	path := chunkstest.WriteRegion(t, t.TempDir(), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0, InhabitedTicks: 100},
		chunkstest.Chunk{X: 1, Z: 0, Payload: []byte("not zlib at all")},
		chunkstest.Chunk{X: 2, Z: 0, Compression: chunkstest.LZ4, Payload: []byte("lz4ish")},
		chunkstest.Chunk{X: 3, Z: 0, Compression: chunkstest.None, Payload: []byte{0xff, 0x00}},
		chunkstest.Chunk{X: 4, Z: 0, InhabitedTicks: 200},
	)
	got, errs := scan(t, path)
	if len(got) != 2 {
		t.Errorf("got %d good chunks, want 2", len(got))
	}
	if len(errs) != 3 {
		t.Fatalf("got %d errors, want 3: %v", len(errs), errs)
	}
	var lz4 bool
	for _, e := range errs {
		if e.X == 2 && errors.Is(e, chunks.ErrUnsupportedCompression) {
			lz4 = true
		}
		if e.SizeBytes != chunks.SectorSize {
			t.Errorf("error size = %d", e.SizeBytes)
		}
	}
	if !lz4 {
		t.Error("lz4 chunk should report ErrUnsupportedCompression")
	}
}

func TestScanRegionMissingMCC(t *testing.T) {
	dir := t.TempDir()
	path := chunkstest.WriteRegion(t, dir, 0, 0, chunkstest.Chunk{X: 1, Z: 1, External: true})
	os.Remove(filepath.Join(dir, "c.1.1.mcc"))
	got, errs := scan(t, path)
	if len(got) != 0 || len(errs) != 1 {
		t.Fatalf("got %d chunks / %d errors, want 0 / 1", len(got), len(errs))
	}
}

func TestScanRegionBadHeaderEntry(t *testing.T) {
	dir := t.TempDir()
	path := chunkstest.WriteRegion(t, dir, 0, 0, chunkstest.Chunk{X: 0, Z: 0})
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Slot 1 points past the end of the file; slot 2 points into the header.
	f.WriteAt([]byte{0, 0, 50, 1, 0, 0, 1, 1}, 4)
	f.Close()
	got, errs := scan(t, path)
	if len(got) != 1 || len(errs) != 2 {
		t.Fatalf("got %d chunks / %d errors, want 1 / 2", len(got), len(errs))
	}
}

func TestScanDir(t *testing.T) {
	dir := t.TempDir()
	chunkstest.WriteRegion(t, dir, 0, 0, chunkstest.Chunk{X: 0, Z: 0})
	chunkstest.WriteRegion(t, dir, -1, 0, chunkstest.Chunk{X: -1, Z: 0}, chunkstest.Chunk{X: -32, Z: 31})
	// Empty region files are normal; a truncated header is a region error.
	os.WriteFile(filepath.Join(dir, "r.5.5.mca"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "r.6.6.mca"), []byte("short"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)

	var n int
	res, err := chunks.ScanDir(dir, func(r chunks.Region, c chunks.Chunk) { n++ })
	if err != nil {
		t.Fatal(err)
	}
	if res.Regions != 4 || n != 3 || len(res.RegionErrors) != 1 || len(res.ChunkErrors) != 0 {
		t.Errorf("regions=%d chunks=%d regionErrs=%d chunkErrs=%d", res.Regions, n, len(res.RegionErrors), len(res.ChunkErrors))
	}

	res, err = chunks.ScanDir(filepath.Join(dir, "missing"), func(chunks.Region, chunks.Chunk) {})
	if err != nil || res.Regions != 0 {
		t.Errorf("missing dir: %v %+v", err, res)
	}
}

func TestParseRegionName(t *testing.T) {
	tests := []struct {
		name string
		x, z int32
		ok   bool
	}{
		{"r.0.0.mca", 0, 0, true},
		{"r.-3.12.mca", -3, 12, true},
		{"r.1.2.mcr", 0, 0, false},
		{"c.1.2.mcc", 0, 0, false},
		{"r.a.2.mca", 0, 0, false},
	}
	for _, tt := range tests {
		x, z, ok := chunks.ParseRegionName(tt.name)
		if x != tt.x || z != tt.z || ok != tt.ok {
			t.Errorf("%s: got (%d,%d,%v)", tt.name, x, z, ok)
		}
	}
}

func TestChunkCoords(t *testing.T) {
	r := chunks.Region{X: -2, Z: 3}
	tests := []struct {
		i    int
		x, z int32
	}{{0, -64, 96}, {31, -33, 96}, {32, -64, 97}, {1023, -33, 127}}
	for _, tt := range tests {
		if x, z := r.ChunkCoords(tt.i); x != tt.x || z != tt.z {
			t.Errorf("slot %d: got %d,%d want %d,%d", tt.i, x, z, tt.x, tt.z)
		}
	}
}
