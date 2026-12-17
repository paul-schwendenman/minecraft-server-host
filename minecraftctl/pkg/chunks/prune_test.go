package chunks_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/chunks/chunkstest"
)

func TestParseBlockBox(t *testing.T) {
	b, err := chunks.ParseBlockBox("100, -20,-50,30")
	if err != nil {
		t.Fatal(err)
	}
	want := chunks.BlockBox{MinX: -50, MinZ: -20, MaxX: 100, MaxZ: 30}
	if b != want {
		t.Errorf("got %+v, want %+v", b, want)
	}
	for _, bad := range []string{"", "1,2,3", "1,2,3,x", "1,2,3,4,5"} {
		if _, err := chunks.ParseBlockBox(bad); err == nil {
			t.Errorf("ParseBlockBox(%q) should fail", bad)
		}
	}
}

func TestBlockBoxOverlapsChunk(t *testing.T) {
	b := chunks.BlockBox{MinX: 0, MinZ: 0, MaxX: 16, MaxZ: 0}
	tests := []struct {
		cx, cz int32
		want   bool
	}{
		{0, 0, true},
		{1, 0, true}, // block 16 is in chunk 1
		{2, 0, false},
		{-1, 0, false},
		{0, -1, false},
	}
	for _, tt := range tests {
		if got := b.OverlapsChunk(tt.cx, tt.cz); got != tt.want {
			t.Errorf("OverlapsChunk(%d,%d) = %v, want %v", tt.cx, tt.cz, got, tt.want)
		}
	}
}

func TestKeepRadiusOverlapsChunk(t *testing.T) {
	k := chunks.KeepRadius{X: 8, Z: 8, Radius: 32}
	tests := []struct {
		cx, cz int32
		want   bool
	}{
		{0, 0, true},   // contains spawn
		{2, 0, true},   // x 32..47: nearest 32, 24 blocks away
		{3, 0, false},  // x 48..63: 40 away
		{-2, 0, true},  // x -32..-17: nearest -17, 25 away
		{2, 2, false},  // corner 32,32: sqrt(24²+24²) ≈ 34
		{-1, -1, true}, // corner -1,-1: ~12.7 away
	}
	for _, tt := range tests {
		if got := k.OverlapsChunk(tt.cx, tt.cz); got != tt.want {
			t.Errorf("OverlapsChunk(%d,%d) = %v, want %v", tt.cx, tt.cz, got, tt.want)
		}
	}
	if (chunks.KeepRadius{Radius: 0}).OverlapsChunk(0, 0) {
		t.Error("radius 0 should protect nothing")
	}
}

func TestPlanRegion(t *testing.T) {
	r := chunks.Region{Path: "r.0.0.mca"}
	c := func(x, z int32, ticks int64) chunks.Chunk {
		return chunks.Chunk{X: x, Z: z, Index: int(x + z*32), InhabitedTicks: ticks, SizeBytes: 4096}
	}
	pc := chunks.PruneCriteria{MaxInhabitedTicks: 100}

	t.Run("threshold", func(t *testing.T) {
		p := chunks.PlanRegion(r, []chunks.Chunk{c(0, 0, 0), c(1, 0, 99), c(2, 0, 100), c(3, 0, 5000)}, 0, pc)
		if p.PruneChunks != 2 || p.KeepChunks != 2 || p.PruneBytes != 8192 || p.Delete {
			t.Errorf("got %+v", p)
		}
		idx := p.PruneIndexes()
		if !idx[0] || !idx[1] || idx[2] || idx[3] {
			t.Errorf("PruneIndexes = %v", idx)
		}
	})

	t.Run("all pruned deletes", func(t *testing.T) {
		p := chunks.PlanRegion(r, []chunks.Chunk{c(0, 0, 0), c(1, 0, 0)}, 0, pc)
		if !p.Delete || p.PruneChunks != 2 {
			t.Errorf("got %+v", p)
		}
	})

	t.Run("unreadable chunks are kept", func(t *testing.T) {
		p := chunks.PlanRegion(r, []chunks.Chunk{c(0, 0, 0)}, 1, pc)
		if p.Delete || p.PruneChunks != 1 || p.KeepChunks != 1 || p.Unreadable != 1 {
			t.Errorf("got %+v", p)
		}
	})

	t.Run("nothing to prune", func(t *testing.T) {
		p := chunks.PlanRegion(r, nil, 0, pc)
		if p.Delete || p.PruneChunks != 0 {
			t.Errorf("empty region should not be deleted: %+v", p)
		}
	})

	t.Run("protection", func(t *testing.T) {
		pc := pc
		pc.Protect = chunks.Protection{
			Spawn: &chunks.KeepRadius{X: 8, Z: 8, Radius: 1},
			Boxes: []chunks.BlockBox{{MinX: 32, MinZ: 0, MaxX: 32, MaxZ: 0}},
		}
		p := chunks.PlanRegion(r, []chunks.Chunk{c(0, 0, 0), c(1, 0, 0), c(2, 0, 0), c(3, 0, 1000)}, 0, pc)
		if p.PruneChunks != 1 || p.Prune[0].X != 1 || p.Protected != 2 || p.ProtectedBytes != 8192 || p.KeepChunks != 3 {
			t.Errorf("got %+v", p)
		}
	})
}

func TestPlanDimension(t *testing.T) {
	world := t.TempDir()
	dir := filepath.Join(world, "dimensions/minecraft/overworld/region")
	chunkstest.WriteRegion(t, dir, 0, 0,
		chunkstest.Chunk{X: 0, Z: 0},
		chunkstest.Chunk{X: 1, Z: 0, InhabitedTicks: 10_000},
		chunkstest.Chunk{X: 2, Z: 0, Payload: []byte("corrupt")},
	)
	chunkstest.WriteRegion(t, dir, 1, 0, chunkstest.Chunk{X: 32, Z: 0}, chunkstest.Chunk{X: 33, Z: 1})
	chunkstest.WriteRegion(t, dir, 2, 0, chunkstest.Chunk{X: 64, Z: 0, InhabitedTicks: 10_000})
	if err := os.WriteFile(filepath.Join(dir, "r.3.0.mca"), []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := chunks.PlanDimension(world, "overworld", chunks.PruneCriteria{MaxInhabitedTicks: 6000})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Found || d.Regions != 4 || d.Chunks != 5 || d.Unreadable != 1 || d.UnreadableRegions != 1 {
		t.Errorf("scan totals: %+v", d)
	}
	if d.Prune != 3 || d.RegionsDelete != 1 || d.RegionsRewrite != 1 || len(d.RegionPlans) != 2 {
		t.Errorf("plan totals: %+v", d)
	}

	missing, err := chunks.PlanDimension(world, "nether", chunks.PruneCriteria{MaxInhabitedTicks: 1})
	if err != nil || missing.Found {
		t.Errorf("nether: %+v, %v", missing, err)
	}
}

// rawSlot returns the raw sector bytes of a slot in a region file.
func rawSlot(t *testing.T, path string, idx int) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	loc := binary.BigEndian.Uint32(data[idx*4:])
	if loc == 0 {
		return nil
	}
	off, n := int(loc>>8)*chunks.SectorSize, int(loc&0xff)*chunks.SectorSize
	return data[off : off+n]
}

func rawTimestamp(t *testing.T, path string, idx int) uint32 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return binary.BigEndian.Uint32(data[chunks.SectorSize+idx*4:])
}

func TestPruneRegionFile(t *testing.T) {
	dir := t.TempDir()
	path := chunkstest.WriteRegion(t, dir, 0, 0,
		chunkstest.Chunk{X: 0, Z: 0, Padding: 9000, Timestamp: 111}, // removed, multi-sector
		chunkstest.Chunk{X: 1, Z: 0, InhabitedTicks: 50, Timestamp: 222, Padding: 6000},
		chunkstest.Chunk{X: 2, Z: 0, External: true, Timestamp: 333}, // removed .mcc
		chunkstest.Chunk{X: 3, Z: 0, External: true, InhabitedTicks: 7, Timestamp: 444},
		chunkstest.Chunk{X: 4, Z: 0, Payload: []byte("corrupt"), Timestamp: 555},
	)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	before := map[int][]byte{}
	for _, i := range []int{1, 3, 4} {
		before[i] = bytes.Clone(rawSlot(t, path, i))
	}
	origInfo, _ := os.Stat(path)

	res, err := chunks.PruneRegionFile(path, map[int]bool{0: true, 2: true, 900: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 2 || res.Kept != 3 || !res.Rewritten || res.Deleted || res.ExternalRemoved != 1 {
		t.Errorf("result %+v", res)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", info.Mode().Perm())
	}
	if info.Size() >= origInfo.Size() {
		t.Errorf("file not compacted: %d >= %d", info.Size(), origInfo.Size())
	}
	for i, want := range before {
		if got := rawSlot(t, path, i); !bytes.Equal(got, want) {
			t.Errorf("slot %d bytes changed", i)
		}
	}
	for i, want := range map[int]uint32{0: 0, 1: 222, 2: 0, 3: 444, 4: 555} {
		if got := rawTimestamp(t, path, i); got != want {
			t.Errorf("slot %d timestamp = %d, want %d", i, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "c.2.0.mcc")); !os.IsNotExist(err) {
		t.Error("removed chunk's .mcc should be deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "c.3.0.mcc")); err != nil {
		t.Error("kept chunk's .mcc should stay")
	}

	got, errs := scan(t, path)
	if len(got) != 2 || len(errs) != 1 || errs[0].X != 4 {
		t.Fatalf("after prune: chunks %v, errors %v", got, errs)
	}
	if got[[2]int32{1, 0}].InhabitedTicks != 50 || !got[[2]int32{3, 0}].External {
		t.Errorf("kept chunks wrong: %v", got)
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "r.0.0.mca" && e.Name() != "c.3.0.mcc" {
			t.Errorf("leftover file %s", e.Name())
		}
	}
}

func TestPruneRegionFileDeletesEmpty(t *testing.T) {
	dir := t.TempDir()
	path := chunkstest.WriteRegion(t, dir, -1, -1,
		chunkstest.Chunk{X: -1, Z: -1},
		chunkstest.Chunk{X: -2, Z: -1, External: true},
	)
	res, err := chunks.PruneRegionFile(path, map[int]bool{1023: true, 1022: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Deleted || res.ExternalRemoved != 1 {
		t.Errorf("result %+v", res)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("dir should be empty, has %v", entries)
	}
}

func TestPruneRegionFileNoop(t *testing.T) {
	dir := t.TempDir()
	path := chunkstest.WriteRegion(t, dir, 0, 0, chunkstest.Chunk{X: 0, Z: 0})
	before, _ := os.ReadFile(path)
	res, err := chunks.PruneRegionFile(path, map[int]bool{5: true})
	if err != nil || res.Rewritten || res.Deleted || res.Kept != 1 {
		t.Fatalf("res %+v, err %v", res, err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("file changed with nothing to remove")
	}
}

func TestApplyPlanEntitiesAndPoi(t *testing.T) {
	world := t.TempDir()
	dim := filepath.Join(world, "dimensions/minecraft/overworld")
	chunkstest.WriteRegion(t, filepath.Join(dim, "region"), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0},
		chunkstest.Chunk{X: 1, Z: 0, InhabitedTicks: 10_000},
	)
	chunkstest.WriteRegion(t, filepath.Join(dim, "region"), 1, 0, chunkstest.Chunk{X: 32, Z: 0})
	// entities: chunk 0,0 (pruned), 1,0 (kept), 5,5 (not in region/: left alone)
	ent := chunkstest.WriteRegion(t, filepath.Join(dim, "entities"), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0}, chunkstest.Chunk{X: 1, Z: 0}, chunkstest.Chunk{X: 5, Z: 5},
	)
	entOnly := chunkstest.WriteRegion(t, filepath.Join(dim, "entities"), 1, 0, chunkstest.Chunk{X: 32, Z: 0})
	poi := chunkstest.WriteRegion(t, filepath.Join(dim, "poi"), 0, 0, chunkstest.Chunk{X: 0, Z: 0})
	// poi has no r.1.0.mca: skipped

	d, err := chunks.PlanDimension(world, "overworld", chunks.PruneCriteria{MaxInhabitedTicks: 100})
	if err != nil {
		t.Fatal(err)
	}
	res, err := chunks.ApplyPlan(d)
	if err != nil {
		t.Fatal(err)
	}
	if res.ChunksRemoved != 2 || res.FilesRewritten != 2 || res.FilesDeleted != 3 {
		t.Errorf("result %+v", res)
	}

	got, _ := scan(t, filepath.Join(dim, "region", "r.0.0.mca"))
	if len(got) != 1 {
		t.Errorf("region: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dim, "region", "r.1.0.mca")); !os.IsNotExist(err) {
		t.Error("empty region should be deleted")
	}
	got, _ = scan(t, ent)
	if _, ok := got[[2]int32{0, 0}]; ok || len(got) != 2 {
		t.Errorf("entities: %v", got)
	}
	for _, p := range []string{entOnly, poi} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s should be deleted", p)
		}
	}
}
