package maps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paul/minecraftctl/pkg/config"
)

// writeRegion writes a fake file in dir with the given mtime (Unix seconds)
func writeRegion(t *testing.T, dir, name string, mtime int64) {
	t.Helper()
	p := filepath.Join(dir, name)
	writeFile(t, p, 1)
	tm := time.Unix(mtime, 0)
	if err := os.Chtimes(p, tm, tm); err != nil {
		t.Fatal(err)
	}
}

func TestRegionChanges(t *testing.T) {
	dir := t.TempDir()
	// Base at -7510, 670 is in region r.-15.1
	writeRegion(t, dir, "r.-15.1.mca", 5000)
	writeRegion(t, dir, "r.-16.0.mca", 3000)
	writeRegion(t, dir, "r.0.0.mca", 9000)
	writeRegion(t, dir, "r.-12.1.mca", 8000) // just past the crop's x2 edge
	// Not region files: ignored however new they are
	writeRegion(t, dir, "r.-15.1.mcc", 99999)
	writeRegion(t, dir, "r.-15.1.mca.tmp", 99999)
	writeRegion(t, dir, "r.a.b.mca", 99999)
	writeRegion(t, dir, "notes.txt", 99999)
	if err := os.Mkdir(filepath.Join(dir, "r.-15.0.mca"), 0755); err != nil {
		t.Fatal(err)
	}

	// The mushroom crop: b((-8192,0),(-6656,1024)), regions x -16..-14, z 0..1
	mushroom := config.MapDefinition{Crop: &config.MapCrop{Center: [2]int{-7424, 576}, Radius: 384}}
	bounds, err := mapRegionBounds(mushroom)
	if err != nil {
		t.Fatal(err)
	}
	if *bounds != (regionBounds{-8192, 0, -6656, 1024}) {
		t.Fatalf("bounds = %+v", *bounds)
	}

	tests := []struct {
		name        string
		bounds      *regionBounds
		since       int64
		wantNewest  int64
		wantChanged int
	}{
		{"crop", bounds, 4000, 5000, 1},
		{"crop, nothing newer", bounds, 5001, 5000, 0},
		// the render time is whole seconds: a save in the same second counts
		{"crop, saved in the render's second", bounds, 5000, 5000, 1},
		{"no crop: every region file", nil, 4000, 9000, 3},
		{"x edge is exclusive", &regionBounds{-7680, 512, -7168, 1024}, 0, 5000, 1},
		// r.-12.1 starts at x=-6144: a bound ending there excludes it, one
		// block further includes it
		{"ends on a region edge", &regionBounds{-6656, 512, -6144, 1024}, 0, 0, 0},
		{"one block over the edge", &regionBounds{-6656, 512, -6143, 1024}, 0, 8000, 1},
		{"z edge is exclusive", &regionBounds{-8192, 1024, -7680, 2048}, 0, 0, 0},
		{"one block inside a region's far corner", &regionBounds{-7169, 1023, -7168, 1024}, 0, 5000, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newest, changed, err := regionChanges(dir, tt.bounds, tt.since)
			if err != nil {
				t.Fatal(err)
			}
			if newest != tt.wantNewest || changed != tt.wantChanged {
				t.Errorf("regionChanges = %d, %d; want %d, %d", newest, changed, tt.wantNewest, tt.wantChanged)
			}
		})
	}
}

func TestRegionChangesMissingDir(t *testing.T) {
	newest, changed, err := regionChanges(filepath.Join(t.TempDir(), "region"), nil, 0)
	if err != nil || newest != 0 || changed != 0 {
		t.Errorf("regionChanges = %d, %d, %v; want 0, 0, nil", newest, changed, err)
	}
}

func TestMapRegionBoundsNoCrop(t *testing.T) {
	b, err := mapRegionBounds(config.MapDefinition{Name: "overworld"})
	if b != nil || err != nil {
		t.Errorf("mapRegionBounds = %v, %v; want nil, nil", b, err)
	}
}

// planMap only looks at region files the map draws, in its own dimension, and
// ignores level.dat
func TestPlanMapUsesRegionMtimes(t *testing.T) {
	worldDir := filepath.Join(t.TempDir(), "world")
	worldMaps := t.TempDir()
	regionDir := filepath.Join(worldDir, "dimensions", "minecraft", "overworld", "region")
	netherDir := filepath.Join(worldDir, "dimensions", "minecraft", "the_nether", "region")
	for _, d := range []string{regionDir, netherDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	defaults := config.MapDefaults{Zoomout: 6, Zoomin: 1, ImageFormat: "webp"}
	mapDef := config.MapDefinition{Name: "mushroom", Dimension: "overworld",
		Crop: &config.MapCrop{Center: [2]int{-7424, 576}, Radius: 384}}
	crop, _ := cropArea(mapDef)
	out := filepath.Join(worldMaps, "mushroom")
	writeProperties(t, out, "webp")
	data, _ := json.Marshal(Manifest{LastRenderedEpoch: 5000, Crop: crop})
	if err := os.WriteFile(filepath.Join(out, "manifest.json"), data, 0644); err != nil {
		t.Fatal(err)
	}

	// level.dat, regions outside the crop and other dimensions are all newer
	writeRegion(t, worldDir, "level.dat", 99999)
	writeRegion(t, regionDir, "r.-15.1.mca", 4000)
	writeRegion(t, regionDir, "r.0.0.mca", 99999)
	writeRegion(t, netherDir, "r.-15.1.mca", 99999)

	p, err := planMap(mapDef, defaults, worldDir, worldMaps, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Action != ActionSkip {
		t.Fatalf("action = %s (%s), want skip", p.Action, p.Reason)
	}

	// The base region is saved after the render started
	writeRegion(t, regionDir, "r.-15.1.mca", 5001)
	writeRegion(t, regionDir, "r.-14.0.mca", 6000)
	p, err = planMap(mapDef, defaults, worldDir, worldMaps, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Action != ActionFull || p.Reason != "2 region file(s) changed since last render" {
		t.Errorf("plan = %s (%s), want full because 2 regions changed", p.Action, p.Reason)
	}
}

// The manifest records when the render started, so a region saved while it
// ran is newer than the manifest
func TestBuildMapRecordsRenderStart(t *testing.T) {
	worldDir := filepath.Join(t.TempDir(), "world")
	regionDir := filepath.Join(worldDir, "region")
	if err := os.MkdirAll(regionDir, 0755); err != nil {
		t.Fatal(err)
	}
	worldMaps := t.TempDir()
	var firstCall int64
	orig := runUnmined
	t.Cleanup(func() { runUnmined = orig })
	runUnmined = func(_ string, args []string) error {
		if firstCall == 0 {
			firstCall = time.Now().Unix()
		}
		time.Sleep(1100 * time.Millisecond)
		writeProperties(t, argValue(args, "--output"), argValue(args, "--imageformat"))
		return nil
	}
	defaults := config.MapDefaults{Zoomout: 6, Zoomin: 1, ImageFormat: "webp", ChunkProcessors: 1}
	mapDef := config.MapDefinition{Name: "overworld", Dimension: "overworld"}
	b := &Builder{unminedPath: "unmined-cli"}
	if err := b.buildMap(mapDef, defaults, worldDir, worldMaps, BuildOptions{WorldName: "w"}); err != nil {
		t.Fatal(err)
	}
	m := readTestManifest(t, filepath.Join(worldMaps, "overworld"))
	if m.LastRenderedEpoch > firstCall {
		t.Errorf("last_rendered_epoch = %d, after the render started at %d", m.LastRenderedEpoch, firstCall)
	}
	if want := time.Unix(m.LastRenderedEpoch, 0).Format(time.RFC3339); m.LastRendered != want {
		t.Errorf("last_rendered = %q, want %q", m.LastRendered, want)
	}
}
