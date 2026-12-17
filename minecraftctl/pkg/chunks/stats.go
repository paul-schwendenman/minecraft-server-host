package chunks

import (
	"fmt"
	"time"
)

// Bucket is a half-open InhabitedTime range [Min, Max) in ticks.
type Bucket struct {
	Label string `json:"label"`
	// MinTicks is inclusive.
	MinTicks int64 `json:"min_ticks"`
	// MaxTicks is exclusive; 0 means unbounded.
	MaxTicks int64 `json:"max_ticks,omitempty"`
}

// Contains reports whether ticks falls in the bucket. Negative ticks are
// treated as 0.
func (b Bucket) Contains(ticks int64) bool {
	if ticks < 0 {
		ticks = 0
	}
	return ticks >= b.MinTicks && (b.MaxTicks == 0 || ticks < b.MaxTicks)
}

func ticks(d time.Duration) int64 { return int64(d / time.Second * TicksPerSecond) }

// DefaultBuckets are the InhabitedTime ranges reported by `world chunks`.
var DefaultBuckets = []Bucket{
	{Label: "0", MinTicks: 0, MaxTicks: 1},
	{Label: "<1m", MinTicks: 1, MaxTicks: ticks(time.Minute)},
	{Label: "1-5m", MinTicks: ticks(time.Minute), MaxTicks: ticks(5 * time.Minute)},
	{Label: "5-30m", MinTicks: ticks(5 * time.Minute), MaxTicks: ticks(30 * time.Minute)},
	{Label: "30m-2h", MinTicks: ticks(30 * time.Minute), MaxTicks: ticks(2 * time.Hour)},
	{Label: "2h-10h", MinTicks: ticks(2 * time.Hour), MaxTicks: ticks(10 * time.Hour)},
	{Label: ">=10h", MinTicks: ticks(10 * time.Hour)},
}

// BucketIndex returns the index in buckets that ticks falls in, or -1.
func BucketIndex(buckets []Bucket, ticks int64) int {
	for i, b := range buckets {
		if b.Contains(ticks) {
			return i
		}
	}
	return -1
}

// BucketStats is the chunk count and size for one bucket.
type BucketStats struct {
	Bucket
	Chunks    int     `json:"chunks"`
	Percent   float64 `json:"percent"`
	SizeBytes int64   `json:"size_bytes"`
}

// DimensionStats summarises the chunks of one dimension.
type DimensionStats struct {
	Dimension string `json:"dimension"`
	RegionDir string `json:"region_dir"`
	// Found is false when the dimension has no region directory.
	Found     bool  `json:"found"`
	Regions   int   `json:"regions"`
	Chunks    int   `json:"chunks"`
	SizeBytes int64 `json:"size_bytes"`
	// External counts oversized chunks stored in .mcc files.
	External int `json:"external_chunks"`
	// Unreadable counts chunks that couldn't be read or decoded; their size
	// is in UnreadableBytes, not SizeBytes.
	Unreadable      int   `json:"unreadable_chunks"`
	UnreadableBytes int64 `json:"unreadable_size_bytes"`
	// UnreadableRegions counts region files that couldn't be read at all.
	UnreadableRegions int           `json:"unreadable_regions"`
	Buckets           []BucketStats `json:"buckets"`
	// Errors holds a message per unreadable chunk/region.
	Errors []string `json:"errors,omitempty"`
}

// NewDimensionStats returns empty stats over the given buckets.
func NewDimensionStats(dimension string, buckets []Bucket) *DimensionStats {
	s := &DimensionStats{Dimension: dimension, Buckets: make([]BucketStats, len(buckets))}
	for i, b := range buckets {
		s.Buckets[i].Bucket = b
	}
	return s
}

// Add counts one chunk.
func (s *DimensionStats) Add(c Chunk) {
	s.Chunks++
	s.SizeBytes += c.SizeBytes
	if c.External {
		s.External++
	}
	for i := range s.Buckets {
		if s.Buckets[i].Contains(c.InhabitedTicks) {
			s.Buckets[i].Chunks++
			s.Buckets[i].SizeBytes += c.SizeBytes
			break
		}
	}
}

func (s *DimensionStats) finish(scan *DirScan) {
	s.Regions = scan.Regions
	for _, e := range scan.ChunkErrors {
		s.Unreadable++
		s.UnreadableBytes += e.SizeBytes
		s.Errors = append(s.Errors, e.Error())
	}
	for _, e := range scan.RegionErrors {
		s.UnreadableRegions++
		s.Errors = append(s.Errors, e.Error())
	}
	for i := range s.Buckets {
		if s.Chunks > 0 {
			s.Buckets[i].Percent = float64(s.Buckets[i].Chunks) * 100 / float64(s.Chunks)
		}
	}
}

// ScanDimension scans a dimension of the world at worldDir (the directory
// holding level.dat) and buckets its chunks by InhabitedTime. A dimension
// with no region directory returns stats with Found false.
func ScanDimension(worldDir, dimension string, buckets []Bucket) (*DimensionStats, error) {
	if !KnownDimension(dimension) {
		return nil, fmt.Errorf("unknown dimension %q (want overworld, nether or end)", dimension)
	}
	s := NewDimensionStats(dimension, buckets)
	dir, ok := RegionDir(worldDir, dimension)
	s.RegionDir, s.Found = dir, ok
	if !ok {
		s.finish(&DirScan{})
		return s, nil
	}
	scan, err := ScanDir(dir, func(_ Region, c Chunk) { s.Add(c) })
	if err != nil {
		return nil, fmt.Errorf("scan %s: %w", dir, err)
	}
	s.finish(scan)
	return s, nil
}
