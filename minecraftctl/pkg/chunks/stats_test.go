package chunks_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/chunks/chunkstest"
)

const (
	sec  = 20
	mins = 60 * sec
	hour = 60 * mins
)

func TestBucketIndex(t *testing.T) {
	tests := []struct {
		ticks int64
		want  string
	}{
		{-5, "0"},
		{0, "0"},
		{1, "<1m"},
		{mins - 1, "<1m"},
		{mins, "1-5m"},
		{5*mins - 1, "1-5m"},
		{5 * mins, "5-30m"},
		{30 * mins, "30m-2h"},
		{2*hour - 1, "30m-2h"},
		{2 * hour, "2h-10h"},
		{10*hour - 1, "2h-10h"},
		{10 * hour, ">=10h"},
		{1 << 50, ">=10h"},
	}
	for _, tt := range tests {
		i := chunks.BucketIndex(chunks.DefaultBuckets, tt.ticks)
		if i < 0 || chunks.DefaultBuckets[i].Label != tt.want {
			t.Errorf("ticks %d: got bucket %d, want %q", tt.ticks, i, tt.want)
		}
	}
}

func TestDimensionDir(t *testing.T) {
	mk := func(t *testing.T, dirs ...string) string {
		t.Helper()
		w := t.TempDir()
		for _, d := range dirs {
			if err := os.MkdirAll(filepath.Join(w, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	tests := []struct {
		name   string
		dirs   []string
		dim    string
		want   string
		wantOK bool
	}{
		{"namespaced overworld", []string{"dimensions/minecraft/overworld/region"}, "overworld", "dimensions/minecraft/overworld", true},
		{"namespaced nether", []string{"dimensions/minecraft/the_nether/region"}, "nether", "dimensions/minecraft/the_nether", true},
		{"namespaced end by id", []string{"dimensions/minecraft/the_end/region"}, "1", "dimensions/minecraft/the_end", true},
		{"legacy overworld", []string{"region"}, "overworld", "", true},
		{"legacy nether", []string{"DIM-1/region"}, "nether", "DIM-1", true},
		{"legacy end", []string{"DIM1/region"}, "end", "DIM1", true},
		{"namespaced wins", []string{"region", "dimensions/minecraft/overworld/region"}, "overworld", "dimensions/minecraft/overworld", true},
		{"namespaced without region falls back", []string{"region", "dimensions/minecraft/overworld/data"}, "overworld", "", true},
		{"missing", nil, "end", "DIM1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := mk(t, tt.dirs...)
			got, ok := chunks.DimensionDir(w, tt.dim)
			if got != filepath.Join(w, tt.want) || ok != tt.wantOK {
				t.Errorf("got (%q, %v), want (%q, %v)", got, ok, filepath.Join(w, tt.want), tt.wantOK)
			}
			rd, _ := chunks.RegionDir(w, tt.dim)
			if rd != filepath.Join(got, "region") {
				t.Errorf("RegionDir = %q", rd)
			}
		})
	}
}

func TestScanDimension(t *testing.T) {
	layouts := map[string]string{
		"namespaced": "dimensions/minecraft/the_nether/region",
		"legacy":     "DIM-1/region",
	}
	for name, regionDir := range layouts {
		t.Run(name, func(t *testing.T) {
			w := t.TempDir()
			dir := filepath.Join(w, regionDir)
			chunkstest.WriteRegion(t, dir, 0, 0,
				chunkstest.Chunk{X: 0, Z: 0, InhabitedTicks: 0},
				chunkstest.Chunk{X: 1, Z: 0, InhabitedTicks: 0},
				chunkstest.Chunk{X: 2, Z: 0, InhabitedTicks: 30 * sec},
				chunkstest.Chunk{X: 3, Z: 0, InhabitedTicks: 11 * hour, Compression: chunkstest.None, Padding: 5000},
				chunkstest.Chunk{X: 4, Z: 0, Payload: []byte("garbage")},
			)
			chunkstest.WriteRegion(t, dir, -1, -1, chunkstest.Chunk{X: -1, Z: -1, InhabitedTicks: 3 * mins})

			s, err := chunks.ScanDimension(w, "nether", chunks.DefaultBuckets)
			if err != nil {
				t.Fatal(err)
			}
			if !s.Found || s.RegionDir != dir {
				t.Errorf("Found=%v RegionDir=%q", s.Found, s.RegionDir)
			}
			if s.Regions != 2 || s.Chunks != 5 || s.Unreadable != 1 || s.UnreadableBytes != chunks.SectorSize {
				t.Errorf("regions=%d chunks=%d unreadable=%d/%d", s.Regions, s.Chunks, s.Unreadable, s.UnreadableBytes)
			}
			if s.SizeBytes != 6*chunks.SectorSize {
				t.Errorf("SizeBytes = %d", s.SizeBytes)
			}
			want := map[string]int{"0": 2, "<1m": 1, "1-5m": 1, ">=10h": 1}
			for _, b := range s.Buckets {
				if b.Chunks != want[b.Label] {
					t.Errorf("bucket %s: %d chunks, want %d", b.Label, b.Chunks, want[b.Label])
				}
			}
			if b := s.Buckets[0]; b.Percent != 40 || b.SizeBytes != 2*chunks.SectorSize {
				t.Errorf("bucket 0: %+v", b)
			}
			if b := s.Buckets[len(s.Buckets)-1]; b.SizeBytes != 2*chunks.SectorSize {
				t.Errorf("last bucket size = %d", b.SizeBytes)
			}
		})
	}
}

func TestScanDimensionMissingAndUnknown(t *testing.T) {
	s, err := chunks.ScanDimension(t.TempDir(), "end", chunks.DefaultBuckets)
	if err != nil || s.Found || s.Chunks != 0 {
		t.Errorf("missing: %v %+v", err, s)
	}
	if _, err := chunks.ScanDimension(t.TempDir(), "moon", chunks.DefaultBuckets); err == nil {
		t.Error("unknown dimension should error")
	}
}
