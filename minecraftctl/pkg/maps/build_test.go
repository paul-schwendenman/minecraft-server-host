package maps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paul/minecraftctl/pkg/config"
)

// buildFixture is a world "w" with overworld region data only
func buildFixture(t *testing.T, mapConfig string) (b *Builder, worldMaps string) {
	t.Helper()
	b = &Builder{unminedPath: "unmined", worldsDir: t.TempDir(), mapsDir: t.TempDir()}
	world := filepath.Join(b.worldsDir, "w")
	if err := os.MkdirAll(filepath.Join(world, "world", "region"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(world, "world", "level.dat"), 1)
	if err := os.WriteFile(filepath.Join(world, "map-config.yml"), []byte(mapConfig), 0644); err != nil {
		t.Fatal(err)
	}
	return b, filepath.Join(b.mapsDir, "w")
}

func TestBuildReportsFailedMapsAfterBuildingTheRest(t *testing.T) {
	b, worldMaps := buildFixture(t, "maps:\n  - name: bad\n    dimension: overworld\n  - name: good\n    dimension: overworld\n")
	orig := runUnmined
	t.Cleanup(func() { runUnmined = orig })
	runUnmined = func(_ string, args []string) error {
		output := argValue(args, "--output")
		if filepath.Base(output) == "bad" {
			return errors.New("boom")
		}
		writeProperties(t, output, "webp")
		return nil
	}

	err := b.Build(BuildOptions{WorldName: "w", NoLock: true})
	if err == nil || !strings.Contains(err.Error(), "map bad") || strings.Contains(err.Error(), "map good") {
		t.Errorf("Build() = %v, want an error naming only bad", err)
	}
	if !exists(filepath.Join(worldMaps, "good", "manifest.json")) {
		t.Error("good wasn't built after bad failed")
	}
}

// A new world's config lists the nether before it exists, which mustn't fail
// every build of that world
func TestBuildSkipsDimensionWithoutData(t *testing.T) {
	const overworld = "maps:\n  - name: overworld\n    dimension: overworld\n"
	fakeUnmined(t, false)

	b, _ := buildFixture(t, overworld+"  - name: nether\n    dimension: nether\n")
	if err := b.Build(BuildOptions{WorldName: "w", NoLock: true}); err != nil {
		t.Errorf("Build() = %v, want nil", err)
	}
	if err := b.Build(BuildOptions{WorldName: "w", MapName: "nether", NoLock: true}); err == nil {
		t.Error("Build(--map nether) = nil, want an error")
	}

	// Every world has an overworld, so a missing one is still a failure
	b, _ = buildFixture(t, overworld)
	if err := os.Remove(filepath.Join(b.worldsDir, "w", "world", "region")); err != nil {
		t.Fatal(err)
	}
	if err := b.Build(BuildOptions{WorldName: "w", NoLock: true}); err == nil {
		t.Error("Build() without overworld data = nil, want an error")
	}
}

// A build killed mid-conversion leaves the new format in the properties file.
// The next build still has to re-render everything and drop the old tiles.
func TestInterruptedFormatChangeIsFinishedByNextBuild(t *testing.T) {
	b, worldDir, worldMaps, oldTile := formatChangeFixture(t)
	ow := filepath.Join(worldMaps, "overworld")
	mapDef := config.MapDefinition{Name: "overworld", Dimension: "overworld"}
	defaults := config.MapDefaults{ImageFormat: "webp", ChunkProcessors: 1}
	opts := BuildOptions{WorldName: "w"}

	orig := runUnmined
	t.Cleanup(func() { runUnmined = orig })
	runUnmined = func(_ string, args []string) error {
		writeProperties(t, ow, "webp")
		panic("killed")
	}
	func() {
		defer func() { _ = recover() }()
		_ = b.buildMap(mapDef, defaults, worldDir, worldMaps, opts)
	}()
	if got := renderedImageFormat(ow); got != "webp" {
		t.Fatalf("properties format = %q, want webp as after a kill", got)
	}

	if _, err := planMap(mapDef, defaults, worldDir, worldMaps, BuildOptions{WorldName: "w", RangesOnly: true}); err == nil {
		t.Error("--ranges-only after an interrupted format change = nil, want an error")
	}
	p, err := planMap(mapDef, defaults, worldDir, worldMaps, opts)
	if err != nil {
		t.Fatal(err)
	}
	if p.Action != ActionFull || !p.Force || !p.FormatChanged || p.PrevFormat != "jpeg" {
		t.Errorf("plan = %+v, want a forced full build from jpeg", p)
	}

	fakeUnmined(t, false)
	if err := b.buildMap(mapDef, defaults, worldDir, worldMaps, opts); err != nil {
		t.Fatalf("buildMap: %v", err)
	}
	if exists(oldTile) {
		t.Error("old jpeg tile still exists after the retry")
	}
	if exists(filepath.Join(ow, formatChangeMarker)) {
		t.Error("format change marker still exists after the retry")
	}
}

// Only an absent dimension is skipped: one that can't be read fails, even
// with a manifest that would otherwise make the map look up to date
func TestBuildFailsOnUnreadableDimension(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	fakeUnmined(t, false)
	for _, dir := range []string{"DIM-1", filepath.Join("dimensions", "minecraft", "the_nether")} {
		b, worldMaps := buildFixture(t, "maps:\n  - name: nether\n    dimension: nether\n  - name: overworld\n    dimension: overworld\n")
		nether := filepath.Join(b.worldsDir, "w", "world", dir)
		if err := os.MkdirAll(filepath.Join(nether, "region"), 0755); err != nil {
			t.Fatal(err)
		}
		opts := BuildOptions{WorldName: "w", NoLock: true}
		if err := b.Build(opts); err != nil {
			t.Fatalf("%s: first Build() = %v", dir, err)
		}
		if err := os.RemoveAll(filepath.Join(worldMaps, "overworld")); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(nether, 0); err != nil {
			t.Fatal(err)
		}
		err := b.Build(opts)
		_ = os.Chmod(nether, 0755) // so TempDir can be removed
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s: Build() = %v, want a permission error", dir, err)
		}
		if !exists(filepath.Join(worldMaps, "overworld", "manifest.json")) {
			t.Errorf("%s: overworld wasn't built after the nether failed", dir)
		}
	}
}

// A marker that exists but can't be read still forces the full rebuild. If it
// can't be rewritten either, the build fails before rendering anything.
func TestUnreadableFormatChangeMarkerForcesRebuild(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	mapDef := config.MapDefinition{Name: "overworld", Dimension: "overworld", Ranges: []config.MapRange{{Name: "spawn", Radius: 100}}}
	defaults := config.MapDefaults{Zoomout: 6, Zoomin: 1, ImageFormat: "webp", ChunkProcessors: 1}
	b, worldDir, worldMaps := rangesFixture(t, mapDef, defaults)
	opts := BuildOptions{WorldName: "w"}

	p, err := planMap(mapDef, defaults, worldDir, worldMaps, opts)
	if err != nil || p.Action != ActionSkip {
		t.Fatalf("plan without a marker = %+v, %v, want a skip", p, err)
	}

	marker := filepath.Join(worldMaps, "overworld", formatChangeMarker)
	if err := os.WriteFile(marker, []byte("jpeg\n"), 0); err != nil {
		t.Fatal(err)
	}
	p, err = planMap(mapDef, defaults, worldDir, worldMaps, opts)
	if err != nil {
		t.Fatal(err)
	}
	if p.Action != ActionFull || !p.Force || !p.FormatChanged {
		t.Errorf("plan = %+v, want a forced full build", p)
	}

	f := &recordingUnmined{}
	f.install(t)
	if err := b.runPlan(p, opts); err == nil {
		t.Error("build with an unwritable marker = nil, want an error")
	}
	if len(f.calls) != 0 {
		t.Errorf("rendered %v before failing on the marker", f.calls)
	}
}
