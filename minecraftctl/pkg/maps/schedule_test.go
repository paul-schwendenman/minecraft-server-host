package maps

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paul/minecraftctl/pkg/config"
)

func TestScheduleSkip(t *testing.T) {
	tests := []struct {
		schedule, trigger string
		selected, force   bool
		wantSkip          bool
		wantReason        string
	}{
		// periodic maps build on every trigger
		{schedule: "", trigger: "periodic"},
		{schedule: "periodic", trigger: "periodic"},
		{schedule: "periodic", trigger: "daily"},
		{schedule: "periodic", trigger: ""},
		// daily maps build on the daily timer and by hand
		{schedule: "daily", trigger: "periodic", wantSkip: true, wantReason: "schedule: daily"},
		{schedule: "daily", trigger: "daily"},
		{schedule: "daily", trigger: ""},
		// manual maps never build on their own
		{schedule: "manual", trigger: "periodic", wantSkip: true, wantReason: "schedule: manual"},
		{schedule: "manual", trigger: "daily", wantSkip: true, wantReason: "schedule: manual"},
		{schedule: "manual", trigger: "", wantSkip: true, wantReason: "schedule: manual"},
		// --map and --force override the schedule
		{schedule: "manual", trigger: "", selected: true},
		{schedule: "manual", trigger: "periodic", force: true},
		{schedule: "daily", trigger: "periodic", selected: true},
		{schedule: "daily", trigger: "periodic", force: true},
	}
	for _, tt := range tests {
		reason, skip, err := scheduleSkip(tt.schedule, tt.trigger, tt.selected, tt.force)
		if err != nil {
			t.Errorf("scheduleSkip(%q, %q, %v, %v): %v", tt.schedule, tt.trigger, tt.selected, tt.force, err)
			continue
		}
		if skip != tt.wantSkip || reason != tt.wantReason {
			t.Errorf("scheduleSkip(%q, %q, %v, %v) = %q, %v; want %q, %v",
				tt.schedule, tt.trigger, tt.selected, tt.force, reason, skip, tt.wantReason, tt.wantSkip)
		}
	}

	if _, _, err := scheduleSkip("hourly", "", false, false); err == nil {
		t.Error("unknown map schedule: want an error")
	}
}

func TestValidateScheduleTrigger(t *testing.T) {
	for _, ok := range []string{"", "periodic", "daily"} {
		if err := ValidateScheduleTrigger(ok); err != nil {
			t.Errorf("ValidateScheduleTrigger(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"manual", "hourly", "Daily"} {
		if err := ValidateScheduleTrigger(bad); err == nil {
			t.Errorf("ValidateScheduleTrigger(%q): want an error", bad)
		}
	}
}

// A periodic build skips a daily map without rendering it or touching its
// manifest; --map brings it back.
func TestPlanScheduleSkipsDailyMap(t *testing.T) {
	defaults := config.MapDefaults{Zoomout: 6, Zoomin: 1, ImageFormat: "webp", ChunkProcessors: 1}
	mapDef := config.MapDefinition{Name: "overworld", Dimension: "overworld", Schedule: "daily", Ranges: []config.MapRange{
		{Name: "spawn", Center: [2]int{0, 0}, Radius: 100},
	}}
	b, worldDir, worldMaps := rangesFixture(t, mapDef, defaults)
	cfg := "defaults:\n  imageformat: webp\n  zoomout: 6\n  zoomin: 1\nmaps:\n  - name: overworld\n    dimension: overworld\n    schedule: daily\n    ranges:\n      - name: spawn\n        center: [0, 0]\n        radius: 100\n"
	if err := os.WriteFile(filepath.Join(b.worldsDir, "w", "map-config.yml"), []byte(cfg), 0644); err != nil {
		t.Fatal(err)
	}
	// The world changed, so the map would otherwise render
	region := filepath.Join(worldDir, "region", "r.0.0.mca")
	writeFile(t, region, 1)
	newer := time.Now().Add(time.Hour)
	if err := os.Chtimes(region, newer, newer); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(worldMaps, "overworld", "manifest.json")
	before, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}

	plans, err := b.Plan(BuildOptions{WorldName: "w", Schedule: "periodic"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || plans[0].Action != ActionSkip || plans[0].Reason != "schedule: daily" {
		t.Fatalf("plans = %+v, want overworld skipped with schedule: daily", plans)
	}

	orig := runUnmined
	t.Cleanup(func() { runUnmined = orig })
	runUnmined = func(_ string, _ []string) error {
		t.Error("uNmINeD ran for a schedule-skipped map")
		return nil
	}
	if err := b.Build(BuildOptions{WorldName: "w", Schedule: "periodic", NoLock: true}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("manifest changed for a schedule-skipped map")
	}

	for _, opts := range []BuildOptions{
		{WorldName: "w", Schedule: "daily"},
		{WorldName: "w"},
		{WorldName: "w", Schedule: "periodic", MapName: "overworld"},
	} {
		plans, err := b.Plan(opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(plans) != 1 || plans[0].Action != ActionFull {
			t.Errorf("Plan(%+v) = %+v, want a full build", opts, plans)
		}
	}

	if _, err := b.Plan(BuildOptions{WorldName: "w", Schedule: "manual"}); err == nil {
		t.Error("Plan with --schedule manual: want an error")
	}
}
