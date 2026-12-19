package maps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/config"
)

// BuildAction is what a build does with one map
type BuildAction string

const (
	// ActionSkip leaves the map alone
	ActionSkip BuildAction = "skip"
	// ActionFull renders every range, then the base map
	ActionFull BuildAction = "full"
	// ActionRanges renders some ranges and skips the base map
	ActionRanges BuildAction = "ranges"
)

// MapPlan is what a build will do with one map, and why
type MapPlan struct {
	Map    string
	Action BuildAction
	Reason string
	// Ranges lists the ranges that will render (all of them for a full build)
	Ranges []string
	// PrevFormat is the format the map was last rendered in ("" if unknown)
	PrevFormat string
	// FormatChanged is set when the map is re-rendered in a new image format,
	// so old-format tiles are removed after a successful full render
	FormatChanged bool
	// Force passes --force to uNmINeD for the base map and ranges
	Force bool
	// ForceRanges names the ranges a non-forced full build still renders with
	// --force, because their settings are new or changed since the last render
	ForceRanges []string

	mapDef    config.MapDefinition
	defaults  config.MapDefaults
	worldDir  string
	mapOutput string
	rangeIdx  []int  // indexes into mapDef.Ranges, in render order
	forced    []bool // per mapDef.Ranges index: render this range with --force
	hashes    []string
	keys      []string
	manifest  *Manifest
}

// planInput is everything decideMap looks at, gathered from disk by planMap
type planInput struct {
	mapDef         config.MapDefinition
	defaults       config.MapDefaults
	renderedFormat string // from unmined.map.properties.js, "" if unknown
	// interruptedFrom is the old format of a format change that was killed
	// before it finished, "" if there isn't one
	interruptedFrom string
	manifest        *Manifest // nil if missing or unreadable
	// regionMtime is the newest mtime (Unix seconds) of the region files the
	// map draws: those overlapping its crop, or every one in its dimension
	regionMtime int64
	// changedRegions counts those region files newer than the manifest's
	// last render
	changedRegions int
	// regionErr is set when the region files couldn't be read
	regionErr  error
	force      bool
	rangesOnly bool
}

// decideMap picks full/ranges/skip for one map. It does no IO.
//
// The image format is checked first: a format change also changes every range
// hash, and the viewer reads all tiles in one format, so it always needs a
// full render, never a ranges-only one.
func decideMap(in planInput) (MapPlan, error) {
	p := MapPlan{
		Map:        in.mapDef.Name,
		PrevFormat: in.renderedFormat,
		mapDef:     in.mapDef,
		manifest:   in.manifest,
	}
	p.keys = rangeKeys(in.mapDef.Ranges)
	p.hashes = make([]string, len(in.mapDef.Ranges))
	for i, r := range in.mapDef.Ranges {
		p.hashes[i] = rangeHash(r, in.mapDef, in.defaults)
	}
	all := func() {
		p.rangeIdx = nil
		p.Ranges = nil
		for i, r := range in.mapDef.Ranges {
			p.rangeIdx = append(p.rangeIdx, i)
			p.Ranges = append(p.Ranges, r.Name)
		}
	}

	formatChanged := in.renderedFormat != "" && !strings.EqualFold(in.renderedFormat, in.defaults.ImageFormat)
	if in.interruptedFrom != "" {
		p.PrevFormat = in.interruptedFrom
	}
	crop, err := cropArea(in.mapDef)
	if err != nil {
		return p, err
	}

	if in.rangesOnly {
		if in.interruptedFrom != "" {
			return p, fmt.Errorf("an imageformat change from %s was interrupted: a full rebuild is needed; run without --ranges-only",
				in.interruptedFrom)
		}
		if formatChanged {
			return p, fmt.Errorf("imageformat changed (%s→%s): a full rebuild is needed; run without --ranges-only",
				in.renderedFormat, in.defaults.ImageFormat)
		}
		if in.renderedFormat == "" {
			return p, fmt.Errorf("map has not been rendered yet (no imageFormat in unmined.map.properties.js): a full rebuild is needed; run without --ranges-only")
		}
		if len(in.mapDef.Ranges) == 0 {
			p.Action = ActionSkip
			p.Reason = "--ranges-only: no ranges configured"
			return p, nil
		}
		all()
		p.Action = ActionRanges
		p.Reason = "--ranges-only"
		p.Force = true
		return p, nil
	}

	switch {
	case in.interruptedFrom != "":
		// The tiles are a mix of formats, whatever the properties file says
		p.Action = ActionFull
		p.Reason = fmt.Sprintf("imageformat change from %s was interrupted", in.interruptedFrom)
		p.FormatChanged = true
		p.Force = true
	case formatChanged:
		p.Action = ActionFull
		p.Reason = fmt.Sprintf("imageformat changed (%s→%s)", in.renderedFormat, in.defaults.ImageFormat)
		p.FormatChanged = true
		p.Force = true
	case in.renderedFormat == "":
		p.Action = ActionFull
		p.Reason = "no rendered imageformat found (not rendered yet)"
		p.Force = in.force
	case in.force:
		p.Action = ActionFull
		p.Reason = "--force"
		p.Force = true
	case in.manifest == nil:
		p.Action = ActionFull
		p.Reason = "no manifest"
	case in.manifest.Crop != crop:
		// uNmINeD's incremental check only looks at the world, so a moved or
		// resized crop needs --force to render the newly included regions
		p.Action = ActionFull
		p.Reason = fmt.Sprintf("crop changed (%s→%s)", cropLabel(in.manifest.Crop), cropLabel(crop))
		p.Force = true
	case in.regionErr != nil:
		p.Action = ActionFull
		p.Reason = fmt.Sprintf("can't check region files (%v)", in.regionErr)
	case in.manifest.LastRenderedEpoch <= in.regionMtime:
		// The render start time is stored, so a region saved during the
		// last render counts as changed
		p.Action = ActionFull
		p.Reason = fmt.Sprintf("%d region file(s) changed since last render", in.changedRegions)
	}
	if p.Action == ActionFull {
		all()
		if !p.Force {
			p.forceChangedRanges(in.manifest)
		}
		return p, nil
	}

	// World unchanged: render only new or changed ranges
	var changed, added int
	for i, r := range in.mapDef.Ranges {
		old, ok := in.manifest.RangeHashes[p.keys[i]]
		if ok && old == p.hashes[i] {
			continue
		}
		if ok {
			changed++
		} else {
			added++
		}
		p.rangeIdx = append(p.rangeIdx, i)
		p.Ranges = append(p.Ranges, r.Name)
	}
	if len(p.rangeIdx) == 0 {
		p.Action = ActionSkip
		p.Reason = "up to date"
		return p, nil
	}
	p.Action = ActionRanges
	p.Reason = fmt.Sprintf("world unchanged; %d new, %d changed range(s)", added, changed)
	// A changed range may only differ in options or zoom, which uNmINeD's
	// incremental check doesn't notice, so ranges always render with --force
	p.Force = true
	return p, nil
}

// cropLabel names a crop area for plan reasons
func cropLabel(area string) string {
	if area == "" {
		return "none"
	}
	return area
}

// forceChangedRanges marks the ranges whose stored hash is missing or
// different for --force. Without it a full build renders them incrementally,
// and uNmINeD's incremental check doesn't notice an option or zoom change, but
// the new hash is still recorded, so the range would keep stale tiles.
func (p *MapPlan) forceChangedRanges(manifest *Manifest) {
	p.forced = make([]bool, len(p.keys))
	for i, k := range p.keys {
		if manifest != nil {
			if old, ok := manifest.RangeHashes[k]; ok && old == p.hashes[i] {
				continue
			}
		}
		p.forced[i] = true
		p.ForceRanges = append(p.ForceRanges, p.mapDef.Ranges[i].Name)
	}
	if len(p.ForceRanges) > 0 {
		p.Reason += fmt.Sprintf("; %d new or changed range(s) render with --force", len(p.ForceRanges))
	}
}

// rangeForced reports whether range i renders with --force
func (p MapPlan) rangeForced(i int) bool {
	return p.Force || (i < len(p.forced) && p.forced[i])
}

// ValidateScheduleTrigger checks a build's --schedule value: periodic, daily,
// or "" for a build run by hand
func ValidateScheduleTrigger(trigger string) error {
	switch trigger {
	case "", config.SchedulePeriodic, config.ScheduleDaily:
		return nil
	}
	return fmt.Errorf("invalid schedule %q: must be periodic or daily", trigger)
}

// scheduleSkip reports whether a build started by trigger ("periodic",
// "daily", or "" for a build run by hand) leaves a map with the given
// schedule alone, and the plan reason if so. Selecting the map by name or
// --force overrides the schedule. It does no IO.
func scheduleSkip(schedule, trigger string, selected, force bool) (string, bool, error) {
	if !config.ValidSchedule(schedule) {
		return "", false, fmt.Errorf("unknown schedule %q: must be periodic, daily or manual", schedule)
	}
	if selected || force {
		return "", false, nil
	}
	switch schedule {
	case config.ScheduleManual:
		return "schedule: manual", true, nil
	case config.ScheduleDaily:
		if trigger == config.SchedulePeriodic {
			return "schedule: daily", true, nil
		}
	}
	return "", false, nil
}

// planMap reads a map's rendered format and manifest and decides what to do
func planMap(mapDef config.MapDefinition, defaults config.MapDefaults, worldDir, worldMapsDir string, opts BuildOptions) (MapPlan, error) {
	outputSubdir := mapDef.OutputSubdir
	if outputSubdir == "" {
		outputSubdir = mapDef.Name
	}
	mapOutput := filepath.Join(worldMapsDir, outputSubdir)

	// A map this trigger doesn't build is skipped before anything is read,
	// and its manifest is left alone
	reason, skip, err := scheduleSkip(mapDef.Schedule, opts.Schedule, opts.MapName != "", opts.Force)
	if err != nil {
		return MapPlan{Map: mapDef.Name}, err
	}
	if skip {
		return MapPlan{
			Map:       mapDef.Name,
			Action:    ActionSkip,
			Reason:    reason,
			mapDef:    mapDef,
			defaults:  defaults,
			worldDir:  worldDir,
			mapOutput: mapOutput,
		}, nil
	}

	// New worlds list a nether and end map before anyone has been there, so a
	// dimension without data isn't a failure, unless the map was asked for by
	// name or the dimension is the overworld (always there) or an unknown one
	overworld := mapDef.Dimension == "overworld" || mapDef.Dimension == "0"
	dirErr := chunks.CheckRegionDir(worldDir, mapDef.Dimension)
	if errors.Is(dirErr, fs.ErrNotExist) && opts.MapName == "" &&
		!overworld && chunks.KnownDimension(mapDef.Dimension) {
		return MapPlan{
			Map:       mapDef.Name,
			Action:    ActionSkip,
			Reason:    fmt.Sprintf("dimension %s has no region data yet", mapDef.Dimension),
			mapDef:    mapDef,
			defaults:  defaults,
			worldDir:  worldDir,
			mapOutput: mapOutput,
		}, nil
	}

	var manifest *Manifest
	if m, err := readManifest(filepath.Join(mapOutput, "manifest.json")); err == nil {
		manifest = m
	}

	// level.dat changes on every save, so whether the map needs rendering
	// goes by the region files it draws instead
	var since int64
	if manifest != nil {
		since = manifest.LastRenderedEpoch
	}
	var regionMtime int64
	var changedRegions int
	bounds, regionErr := mapRegionBounds(mapDef)
	if regionErr == nil {
		// Planned as a render, so the build reports this map as failed
		// instead of finding no changed regions and calling it up to date
		regionErr = dirErr
	}
	if regionErr == nil {
		regionDir, _ := findRegionDir(worldDir, mapDef.Dimension)
		regionMtime, changedRegions, regionErr = regionChanges(regionDir, bounds, since)
	}

	p, err := decideMap(planInput{
		mapDef:          mapDef,
		defaults:        defaults,
		renderedFormat:  renderedImageFormat(mapOutput),
		interruptedFrom: interruptedFormatChange(mapOutput),
		manifest:        manifest,
		regionMtime:     regionMtime,
		changedRegions:  changedRegions,
		regionErr:       regionErr,
		force:           opts.Force,
		rangesOnly:      opts.RangesOnly,
	})
	p.defaults = defaults
	p.worldDir = worldDir
	p.mapOutput = mapOutput
	return p, err
}

// Plan works out what a build of opts.WorldName would do with each map,
// without rendering anything or taking the build lock. If any map can't be
// planned (--ranges-only on a format change), it returns an error naming
// each one.
func (b *Builder) Plan(opts BuildOptions) ([]MapPlan, error) {
	if err := ValidateScheduleTrigger(opts.Schedule); err != nil {
		return nil, err
	}
	worldPath := filepath.Join(b.worldsDir, opts.WorldName)
	mapConfig, err := config.LoadMapConfig(worldPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load map config: %w", err)
	}
	worldDir := filepath.Join(worldPath, "world")
	if _, err := os.Stat(filepath.Join(worldDir, "level.dat")); err != nil {
		return nil, fmt.Errorf("failed to stat level.dat: %w", err)
	}
	worldMapsDir := filepath.Join(b.mapsDir, opts.WorldName)

	var plans []MapPlan
	var errs []string
	for _, mapDef := range mapConfig.Maps {
		if opts.MapName != "" && mapDef.Name != opts.MapName {
			continue
		}
		p, err := planMap(mapDef, mapConfig.Defaults, worldDir, worldMapsDir, opts)
		if err != nil {
			errs = append(errs, fmt.Sprintf("map %s: %v", mapDef.Name, err))
			continue
		}
		plans = append(plans, p)
	}
	if len(errs) > 0 {
		return plans, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return plans, nil
}

// rangeHashInput is every setting that changes how a range renders. Field
// names are part of the hash, so renaming one re-renders every range once.
type rangeHashInput struct {
	V           int    `json:"v"`
	Dimension   string `json:"dimension"`
	Center      [2]int `json:"center"`
	Radius      int    `json:"radius"`
	Zoomout     int    `json:"zoomout"`
	Zoomin      int    `json:"zoomin"`
	ImageFormat string `json:"imageformat"`
	TopY        *int   `json:"topY"`
	BottomY     *int   `json:"bottomY"`
	GndXray     bool   `json:"gndxray"`
	Night       bool   `json:"night"`
	Shadows     string `json:"shadows"`
}

// rangeHash hashes the settings a range renders with: its own center, radius
// and zoom (falling back to the map's, then the defaults), the map's
// dimension and options, and the image format.
func rangeHash(r config.MapRange, mapDef config.MapDefinition, defaults config.MapDefaults) string {
	zoomout := defaults.Zoomout
	if mapDef.Zoomout != nil {
		zoomout = *mapDef.Zoomout
	}
	if r.Zoomout != nil {
		zoomout = *r.Zoomout
	}
	zoomin := defaults.Zoomin
	if mapDef.Zoomin != nil {
		zoomin = *mapDef.Zoomin
	}
	if r.Zoomin != nil {
		zoomin = *r.Zoomin
	}
	o := mapDef.Options
	in := rangeHashInput{
		V:           1,
		Dimension:   mapDef.Dimension,
		Center:      r.Center,
		Radius:      r.Radius,
		Zoomout:     zoomout,
		Zoomin:      zoomin,
		ImageFormat: strings.ToLower(defaults.ImageFormat),
		TopY:        o.TopY,
		BottomY:     o.BottomY,
		GndXray:     o.GndXray != nil && *o.GndXray,
		Night:       o.Night != nil && *o.Night,
		Shadows:     config.ShadowsToString(o.Shadows),
	}
	data, _ := json.Marshal(in) // a struct of plain fields can't fail
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

// rangeKeys names each range in the manifest's range_hashes. Names are
// required but not unique: the first range with a name keys by the name, so
// reordering ranges doesn't re-render them, and each later duplicate gets the
// smallest "name#k" (k >= 2) that is neither another range's literal name nor
// an earlier key. Every key is distinct, and the same ranges in the same order
// always get the same keys.
func rangeKeys(ranges []config.MapRange) []string {
	literal := make(map[string]bool, len(ranges))
	for _, r := range ranges {
		literal[r.Name] = true
	}
	keys := make([]string, len(ranges))
	used := make(map[string]bool, len(ranges))
	for i, r := range ranges {
		key := r.Name
		if used[key] {
			for k := 2; ; k++ {
				key = fmt.Sprintf("%s#%d", r.Name, k)
				if !literal[key] && !used[key] {
					break
				}
			}
		}
		used[key] = true
		keys[i] = key
	}
	return keys
}
