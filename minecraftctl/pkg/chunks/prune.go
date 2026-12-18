package chunks

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// BlockBox is an inclusive rectangle of block X/Z coordinates.
type BlockBox struct {
	MinX int32 `json:"min_x"`
	MinZ int32 `json:"min_z"`
	MaxX int32 `json:"max_x"`
	MaxZ int32 `json:"max_z"`
}

// ParseBlockBox parses "x1,z1,x2,z2" (block coordinates, any corner order).
func ParseBlockBox(s string) (BlockBox, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return BlockBox{}, fmt.Errorf("invalid box %q: want x1,z1,x2,z2", s)
	}
	var v [4]int32
	for i, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 32)
		if err != nil {
			return BlockBox{}, fmt.Errorf("invalid box %q: %q is not a block coordinate", s, p)
		}
		v[i] = int32(n)
	}
	return BlockBox{
		MinX: min(v[0], v[2]), MinZ: min(v[1], v[3]),
		MaxX: max(v[0], v[2]), MaxZ: max(v[1], v[3]),
	}, nil
}

func (b BlockBox) String() string {
	return fmt.Sprintf("%d,%d,%d,%d", b.MinX, b.MinZ, b.MaxX, b.MaxZ)
}

// chunkBounds returns the inclusive block range covered by chunk (cx, cz).
func chunkBounds(cx, cz int32) (x0, z0, x1, z1 int64) {
	x0, z0 = int64(cx)*16, int64(cz)*16
	return x0, z0, x0 + 15, z0 + 15
}

// OverlapsChunk reports whether any block of chunk (cx, cz) is in the box.
func (b BlockBox) OverlapsChunk(cx, cz int32) bool {
	x0, z0, x1, z1 := chunkBounds(cx, cz)
	return x0 <= int64(b.MaxX) && x1 >= int64(b.MinX) && z0 <= int64(b.MaxZ) && z1 >= int64(b.MinZ)
}

// KeepRadius is a circle of blocks around a point, e.g. world spawn.
type KeepRadius struct {
	X      int32 `json:"x"`
	Z      int32 `json:"z"`
	Radius int32 `json:"radius"`
}

// OverlapsChunk reports whether any block of chunk (cx, cz) is within Radius
// blocks of (X, Z). A non-positive radius protects nothing.
func (k KeepRadius) OverlapsChunk(cx, cz int32) bool {
	if k.Radius <= 0 {
		return false
	}
	x0, z0, x1, z1 := chunkBounds(cx, cz)
	dx := clamp(int64(k.X), x0, x1) - int64(k.X)
	dz := clamp(int64(k.Z), z0, z1) - int64(k.Z)
	r := int64(k.Radius)
	return dx*dx+dz*dz <= r*r
}

func clamp(v, lo, hi int64) int64 {
	return max(lo, min(v, hi))
}

// Protection lists areas whose chunks are never pruned.
type Protection struct {
	// Spawn, when set, protects chunks overlapping a circle around spawn.
	Spawn *KeepRadius
	// Boxes protects chunks overlapping any of these block boxes.
	Boxes []BlockBox
}

// Protects reports whether chunk (cx, cz) overlaps a protected area.
func (p Protection) Protects(cx, cz int32) bool {
	if p.Spawn != nil && p.Spawn.OverlapsChunk(cx, cz) {
		return true
	}
	for _, b := range p.Boxes {
		if b.OverlapsChunk(cx, cz) {
			return true
		}
	}
	return false
}

// PruneCriteria decides which chunks are pruned.
type PruneCriteria struct {
	// MaxInhabitedTicks prunes chunks with InhabitedTime strictly below it.
	MaxInhabitedTicks int64
	Protect           Protection
}

// Eligible reports whether c is below the InhabitedTime threshold.
func (pc PruneCriteria) Eligible(c Chunk) bool {
	return c.InhabitedTicks < pc.MaxInhabitedTicks
}

// RegionPlan is what pruning does to one region file.
type RegionPlan struct {
	Region Region `json:"-"`
	File   string `json:"file"`
	// Prune are the chunks to remove.
	Prune       []Chunk `json:"-"`
	PruneChunks int     `json:"prune_chunks"`
	PruneBytes  int64   `json:"prune_bytes"`
	// KeepChunks counts every chunk left in the file: above the threshold,
	// protected, or unreadable.
	KeepChunks int `json:"keep_chunks"`
	// Protected counts eligible chunks kept because they are protected.
	Protected      int   `json:"protected"`
	ProtectedBytes int64 `json:"protected_bytes"`
	Unreadable     int   `json:"unreadable"`
	// Delete is set when no chunk remains, so the file is removed.
	Delete bool `json:"delete"`
}

// PlanRegion decides which of a region's chunks to prune. chunks are the
// readable chunks and unreadable the count of chunks that failed to read;
// unreadable chunks are always kept. It does no IO.
func PlanRegion(r Region, chunks []Chunk, unreadable int, pc PruneCriteria) RegionPlan {
	p := RegionPlan{Region: r, File: RegionFileName(r.X, r.Z), Unreadable: unreadable, KeepChunks: unreadable}
	for _, c := range chunks {
		switch {
		case !pc.Eligible(c):
			p.KeepChunks++
		case pc.Protect.Protects(c.X, c.Z):
			p.KeepChunks++
			p.Protected++
			p.ProtectedBytes += c.SizeBytes
		default:
			p.Prune = append(p.Prune, c)
			p.PruneChunks++
			p.PruneBytes += c.SizeBytes
		}
	}
	p.Delete = p.PruneChunks > 0 && p.KeepChunks == 0
	return p
}

// PruneIndexes returns the header slots of the chunks to prune.
func (p RegionPlan) PruneIndexes() map[int]bool {
	m := make(map[int]bool, len(p.Prune))
	for _, c := range p.Prune {
		m[c.Index] = true
	}
	return m
}

// DimensionPlan is the pruning plan for one dimension.
type DimensionPlan struct {
	Dimension string `json:"dimension"`
	// Dir is the dimension root (holding region/, entities/, poi/).
	Dir   string `json:"dir"`
	Found bool   `json:"found"`
	// Regions is the number of region files scanned.
	Regions int `json:"regions"`
	// Chunks is the number of readable chunks scanned.
	Chunks            int   `json:"chunks"`
	Unreadable        int   `json:"unreadable"`
	UnreadableRegions int   `json:"unreadable_regions"`
	Prune             int   `json:"prune"`
	PruneBytes        int64 `json:"prune_bytes"`
	Protected         int   `json:"protected"`
	ProtectedBytes    int64 `json:"protected_bytes"`
	// RegionsDelete and RegionsRewrite count region files that lose every
	// chunk (deleted) or only some (rewritten).
	RegionsDelete  int `json:"regions_delete"`
	RegionsRewrite int `json:"regions_rewrite"`
	// RegionPlans lists the region files with chunks to prune.
	RegionPlans []RegionPlan `json:"region_plans,omitempty"`
}

// Add folds a region plan into the dimension totals; plans with nothing to
// prune are counted but not kept in RegionPlans.
func (d *DimensionPlan) Add(p RegionPlan) {
	d.Chunks += p.KeepChunks + p.PruneChunks - p.Unreadable
	d.Unreadable += p.Unreadable
	d.Prune += p.PruneChunks
	d.PruneBytes += p.PruneBytes
	d.Protected += p.Protected
	d.ProtectedBytes += p.ProtectedBytes
	if p.PruneChunks == 0 {
		return
	}
	if p.Delete {
		d.RegionsDelete++
	} else {
		d.RegionsRewrite++
	}
	d.RegionPlans = append(d.RegionPlans, p)
}

// PlanDimension scans a dimension's region files and plans the prune. Region
// files that can't be read are counted in UnreadableRegions and left alone.
func PlanDimension(worldDir, dimension string, pc PruneCriteria) (*DimensionPlan, error) {
	dir, found := DimensionDir(worldDir, dimension)
	d := &DimensionPlan{Dimension: dimension, Dir: dir, Found: found}
	if !found {
		return d, nil
	}
	regions, err := ListRegions(filepath.Join(dir, "region"))
	if err != nil {
		return nil, err
	}
	d.Regions = len(regions)
	for _, r := range regions {
		var chunks []Chunk
		errs, err := ScanRegion(r, func(c Chunk) { chunks = append(chunks, c) })
		if err != nil {
			d.UnreadableRegions++
			continue
		}
		d.Add(PlanRegion(r, chunks, len(errs), pc))
	}
	return d, nil
}
