package maps

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paul/minecraftctl/pkg/config"
	"github.com/paul/minecraftctl/pkg/nbt"
	"github.com/rs/zerolog/log"
)

// ManifestBuilder builds manifests for maps and worlds
type ManifestBuilder struct {
	worldsDir        string
	mapsDir          string
	generatePreviews bool
	builder          *Builder // For preview generation
}

// ManifestOptions control manifest building behavior
type ManifestOptions struct {
	WorldName        string
	GeneratePreviews bool   // Generate previews during manifest creation
	PreviewOnly      bool   // Only generate previews, skip manifest
	LogLevel         string // unmined log level (verbose, debug, information, warning, error, fatal)
}

// NewManifestBuilder creates a new manifest builder
func NewManifestBuilder() *ManifestBuilder {
	cfg := config.Get()
	return &ManifestBuilder{
		worldsDir:        cfg.WorldsDir,
		mapsDir:          cfg.MapsDir,
		generatePreviews: true, // Default to generating previews
		builder:          NewBuilder(),
	}
}

// WorldManifest represents a world-level manifest
type WorldManifest struct {
	World          string              `json:"world"`
	Version        string              `json:"version"`
	Difficulty     int32               `json:"difficulty"`
	DifficultyName string              `json:"difficulty_name"`
	LastPlayed     string              `json:"last_played"`
	Maps           []map[string]string `json:"maps"`
	Preview        string              `json:"preview"`
	LastRendered   string              `json:"last_rendered"`
}

// BuildManifests builds manifests for all maps in a world
func (mb *ManifestBuilder) BuildManifests(worldName string, opts ManifestOptions) error {
	if opts.WorldName != "" {
		worldName = opts.WorldName
	}

	worldPath := filepath.Join(mb.worldsDir, worldName)
	mapConfig, err := config.LoadMapConfig(worldPath)
	if err != nil {
		return fmt.Errorf("failed to load map config: %w", err)
	}

	worldDir := filepath.Join(worldPath, "world")
	worldMapsDir := filepath.Join(mb.mapsDir, worldName)
	mapList := []map[string]string{}

	// Track the first overworld map's preview path for world-level preview
	var overworldPreviewPath string

	// Default log level to warning if not specified
	logLevel := opts.LogLevel
	if logLevel == "" {
		logLevel = "warning"
	}

	// Build manifest for each map
	for _, mapDef := range mapConfig.Maps {
		// A dimension with no region data (e.g. an End nobody has visited) was
		// never rendered, so it gets no preview, map manifest or world listing.
		if !mapHasData(worldDir, mapDef) {
			log.Warn().Str("map", mapDef.Name).Str("dimension", mapDef.Dimension).
				Msg("dimension has no region data, skipping")
			continue
		}

		outputSubdir := mapDef.OutputSubdir
		if outputSubdir == "" {
			outputSubdir = mapDef.Name
		}
		mapOutput := filepath.Join(worldMapsDir, outputSubdir)

		// A preview or a previous manifest pass can create a directory even
		// though a manual map has never been rendered.
		if mapDef.Schedule == config.ScheduleManual && !opts.PreviewOnly && !hasRenderedMap(mapOutput) {
			log.Info().Str("map", mapDef.Name).Msg("skipping unrendered manual map")
			continue
		}

		// Generate preview if requested
		if (opts.GeneratePreviews || opts.PreviewOnly) && !opts.PreviewOnly {
			log.Info().Str("map", mapDef.Name).Msg("generating preview")
			if err := mb.builder.GeneratePreview(worldName, mapDef.Name, logLevel); err != nil {
				log.Warn().Err(err).Str("map", mapDef.Name).Msg("failed to generate preview, continuing")
				// Don't fail entire operation on preview error
			}
		} else if opts.PreviewOnly {
			// Preview-only mode: generate preview without manifest
			log.Info().Str("map", mapDef.Name).Msg("generating preview only")
			if err := mb.builder.GeneratePreview(worldName, mapDef.Name, logLevel); err != nil {
				log.Warn().Err(err).Str("map", mapDef.Name).Msg("failed to generate preview")
				// Continue with other maps
			}
			continue
		}

		// Skip manifest generation if preview-only
		if opts.PreviewOnly {
			continue
		}

		// Capture the first overworld map's preview path for world-level preview
		if mapDef.Dimension == "overworld" && overworldPreviewPath == "" {
			overworldPreviewPath = filepath.Join(mapOutput, "preview.png")
		}

		manifest := Manifest{
			World:        worldName,
			Map:          mapDef.Name,
			Dimension:    mapDef.Dimension,
			Path:         fmt.Sprintf("%s/%s", worldName, outputSubdir),
			LastRendered: time.Now().Format(time.RFC3339),
		}

		manifestPath := filepath.Join(mapOutput, "manifest.json")
		// Keep the build's state (render time, crop, range hashes): the next
		// build reads it to decide what to render
		if prev, err := readManifest(manifestPath); err == nil {
			manifest.LastRenderedEpoch = prev.LastRenderedEpoch
			manifest.SnapshotEpoch = prev.SnapshotEpoch
			manifest.Crop = prev.Crop
			manifest.RangeHashes = prev.RangeHashes
		}
		if err := mb.writeManifest(manifestPath, manifest); err != nil {
			return fmt.Errorf("write manifest for %s: %w", mapDef.Name, err)
		}

		mapList = append(mapList, map[string]string{
			"name":      mapDef.Name,
			"dimension": mapDef.Dimension,
		})
	}

	// Skip world manifest if preview-only
	if opts.PreviewOnly {
		return nil
	}

	// Copy overworld preview to world-level preview
	worldPreviewPath := filepath.Join(worldMapsDir, "preview.png")
	if overworldPreviewPath != "" {
		if err := copyFile(overworldPreviewPath, worldPreviewPath); err != nil {
			log.Warn().Err(err).Msg("failed to copy overworld preview to world level")
		} else {
			log.Info().Str("src", overworldPreviewPath).Str("dst", worldPreviewPath).Msg("world preview created")
		}
	}

	// Build world-level manifest
	levelDatPath := filepath.Join(worldDir, "level.dat")
	levelInfo, err := nbt.ReadLevelDat(levelDatPath)
	if err != nil {
		return fmt.Errorf("failed to read level.dat: %w", err)
	}

	difficulty := levelInfo.Difficulty
	difficultyName := difficultyName(difficulty)

	var lastPlayed string
	if levelInfo.LastPlayed > 0 {
		lastPlayed = time.Unix(levelInfo.LastPlayed/1000, 0).UTC().Format(time.RFC3339)
	}

	worldManifest := WorldManifest{
		World:          worldName,
		Version:        levelInfo.GetVersionName(),
		Difficulty:     difficulty,
		DifficultyName: difficultyName,
		LastPlayed:     lastPlayed,
		Maps:           mapList,
		Preview:        fmt.Sprintf("%s/preview.png", worldName),
		LastRendered:   time.Now().Format(time.RFC3339),
	}

	worldManifestPath := filepath.Join(worldMapsDir, "manifest.json")
	if err := mb.writeManifest(worldManifestPath, worldManifest); err != nil {
		return fmt.Errorf("failed to write world manifest: %w", err)
	}

	log.Info().Str("world", worldName).Str("path", worldManifestPath).Msg("world manifest created")
	return nil
}

// hasRenderedMap requires a viewer and at least one tile. Manifest timestamps
// alone cannot distinguish an old listing from a successful render.
func hasRenderedMap(dir string) bool {
	viewer, err := os.Stat(filepath.Join(dir, "index.html"))
	if err != nil || !viewer.Mode().IsRegular() || viewer.Size() == 0 {
		return false
	}
	found := false
	err = filepath.WalkDir(filepath.Join(dir, "tiles"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() && normalizeFormat(strings.TrimPrefix(filepath.Ext(path), ".")) != "" {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return err == nil && found
}

// mapHasData reports whether a map's dimension has region data to render.
func mapHasData(worldDir string, mapDef config.MapDefinition) bool {
	_, ok := findRegionDir(worldDir, mapDef.Dimension)
	return ok
}

func (mb *ManifestBuilder) writeManifest(path string, data interface{}) error {
	fileData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal manifest: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	if err := os.WriteFile(path, fileData, 0644); err != nil {
		return fmt.Errorf("failed to write manifest: %w", err)
	}

	return nil
}

func difficultyName(diff int32) string {
	switch diff {
	case 0:
		return "Peaceful"
	case 1:
		return "Easy"
	case 2:
		return "Normal"
	case 3:
		return "Hard"
	default:
		return "Unknown"
	}
}

// BuildAggregateIndex generates the aggregate world manifest and HTML index page
func (mb *ManifestBuilder) BuildAggregateIndex() error {
	// Collect all world manifest.json files
	var worldManifests []WorldManifest

	entries, err := os.ReadDir(mb.mapsDir)
	if err != nil {
		return fmt.Errorf("failed to read maps directory: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		worldName := entry.Name()
		worldManifestPath := filepath.Join(mb.mapsDir, worldName, "manifest.json")

		data, err := os.ReadFile(worldManifestPath)
		if err != nil {
			// Skip worlds without manifests
			continue
		}

		var worldManifest WorldManifest
		if err := json.Unmarshal(data, &worldManifest); err != nil {
			log.Warn().Err(err).Str("world", worldName).Msg("failed to parse world manifest, skipping")
			continue
		}

		worldManifests = append(worldManifests, worldManifest)
	}

	// Generate world_manifest.json (JSON array of all world manifests)
	aggPath := filepath.Join(mb.mapsDir, "world_manifest.json")
	aggData, err := json.MarshalIndent(worldManifests, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal aggregate manifest: %w", err)
	}

	if err := os.WriteFile(aggPath, aggData, 0644); err != nil {
		return fmt.Errorf("failed to write aggregate manifest: %w", err)
	}

	log.Info().Str("path", aggPath).Int("worlds", len(worldManifests)).Msg("aggregate manifest created")

	// Generate index.html
	indexPath := filepath.Join(mb.mapsDir, "index.html")
	if err := mb.writeHTMLIndex(indexPath, worldManifests); err != nil {
		return fmt.Errorf("failed to write HTML index: %w", err)
	}

	log.Info().Str("path", indexPath).Msg("HTML index created")
	return nil
}

// writeHTMLIndex generates the HTML index page
func (mb *ManifestBuilder) writeHTMLIndex(path string, manifests []WorldManifest) error {
	// Older listings omit maps. Keep directory discovery for those worlds,
	// but never reintroduce an excluded map from a stale directory.
	listed := make(map[string]map[string]bool)
	for _, world := range manifests {
		if world.Maps != nil {
			listed[world.World] = make(map[string]bool)
			for _, m := range world.Maps {
				listed[world.World][m["name"]] = true
			}
		}
	}
	var html strings.Builder

	html.WriteString("<!DOCTYPE html><html><head><title>Minecraft Maps</title>\n")
	html.WriteString("<style>body{font-family:sans-serif;margin:2rem;}h2{margin-top:1rem}</style>\n")
	html.WriteString("</head><body><h1>Minecraft Worlds</h1>\n")

	entries, err := os.ReadDir(mb.mapsDir)
	if err != nil {
		return fmt.Errorf("failed to read maps directory: %w", err)
	}

	// Sort entries for consistent output
	worldDirs := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() {
			worldDirs = append(worldDirs, entry.Name())
		}
	}

	sort.Strings(worldDirs)

	for _, worldName := range worldDirs {
		worldDir := filepath.Join(mb.mapsDir, worldName)

		html.WriteString(fmt.Sprintf("<h2>%s</h2><ul>\n", worldName))

		mapEntries, err := os.ReadDir(worldDir)
		if err != nil {
			log.Warn().Err(err).Str("world", worldName).Msg("failed to read world directory")
			continue
		}

		// Sort map directories
		mapDirs := make([]string, 0)
		for _, mapEntry := range mapEntries {
			if !mapEntry.IsDir() {
				continue
			}
			if allowed := listed[worldName]; allowed != nil && !allowed[mapEntry.Name()] {
				// A configured output_subdir can differ from the map name.
				m, err := readManifest(filepath.Join(worldDir, mapEntry.Name(), "manifest.json"))
				if err != nil || !allowed[m.Map] {
					continue
				}
			}
			mapDirs = append(mapDirs, mapEntry.Name())
		}

		sort.Strings(mapDirs)

		for _, mapName := range mapDirs {
			html.WriteString(fmt.Sprintf("<li><a href='./%s/%s/'>%s</a></li>\n", worldName, mapName, mapName))
		}

		html.WriteString("</ul>\n")
	}

	html.WriteString("</body></html>\n")

	if err := os.WriteFile(path, []byte(html.String()), 0644); err != nil {
		return fmt.Errorf("failed to write HTML index: %w", err)
	}

	return nil
}

// copyFile copies a file from src to dst
func copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("failed to open source file: %w", err)
	}
	defer srcFile.Close()

	// Create parent directory if needed
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return fmt.Errorf("failed to create destination directory: %w", err)
	}

	dstFile, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("failed to create destination file: %w", err)
	}
	defer dstFile.Close()

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return fmt.Errorf("failed to copy file: %w", err)
	}

	return nil
}
