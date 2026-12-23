package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AlecAivazis/survey/v2"
	"github.com/paul/minecraftctl/internal/commands"
	"github.com/paul/minecraftctl/pkg/config"
	"github.com/paul/minecraftctl/pkg/maps"
	"github.com/paul/minecraftctl/pkg/systemd"
	"github.com/paul/minecraftctl/pkg/worlds"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// Logs command flags for map services
var (
	mapLogsFollow  bool
	mapLogsLines   int
	mapLogsSince   string
	mapLogsOutput  string
	mapLogsNoPager bool
)

// mapWorldCompletionFunc provides tab completion for commands that take one
// or more worlds (or glob patterns), offering worlds not already given
func mapWorldCompletionFunc(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	names, err := worlds.GetWorldNames()
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	given := make(map[string]bool, len(args))
	for _, a := range args {
		given[a] = true
	}
	remaining := make([]string, 0, len(names))
	for _, n := range names {
		if !given[n] {
			remaining = append(remaining, n)
		}
	}
	return remaining, cobra.ShellCompDirectiveNoFileComp
}

// MapCmd is an alias for the command defined in internal/commands
var MapCmd = commands.MapCmd

// mapBuildCmd is the parent command for map build operations
var mapBuildCmd = &cobra.Command{
	Use:   "build",
	Short: "Map build commands and service management",
}

var mapBuildNowCmd = &cobra.Command{
	Use:   "now <world> [worlds...]",
	Short: "Build maps for one or more worlds immediately",
	Long: `Build maps for one or more worlds immediately.

For each map:
  - imageformat changed (or never rendered): render the whole map
  - world changed since the last render, or --force: render the whole map
  - otherwise: render only ranges that are new or changed in map-config.yml
    (hashes kept in the map's manifest.json), skipping the base map

--ranges-only re-renders every range and skips the base map. It fails before
rendering anything if a map's imageformat changed.

--schedule names the trigger that started the build. Each map's schedule in
map-config.yml (periodic, the default; daily; manual) decides whether it builds:
  - --schedule periodic: only periodic maps
  - --schedule daily: periodic and daily maps
  - no --schedule (a build by hand): periodic and daily maps
Manual maps build only with --map <name> or --force, which also override the
schedule for every other map.

--dry-run prints what each map would do and why, without rendering anything
or taking the build lock.`,
	Args:              cobra.MinimumNArgs(1),
	ValidArgsFunction: mapWorldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		mapName, _ := cmd.Flags().GetString("map")
		force, _ := cmd.Flags().GetBool("force")
		rangesOnly, _ := cmd.Flags().GetBool("ranges-only")
		lockFile, _ := cmd.Flags().GetString("lock-file")
		lockTimeout, _ := cmd.Flags().GetDuration("lock-timeout")
		noLock, _ := cmd.Flags().GetBool("no-lock")
		nonBlocking, _ := cmd.Flags().GetBool("non-blocking")
		parallel, _ := cmd.Flags().GetBool("parallel")
		maxWorkers, _ := cmd.Flags().GetInt("max-workers")
		logLevel, _ := cmd.Flags().GetString("log-level")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		schedule, _ := cmd.Flags().GetString("schedule")
		if err := maps.ValidateScheduleTrigger(schedule); err != nil {
			return err
		}

		// Expand all patterns to world names
		worldNames := make([]string, 0)
		for _, pattern := range args {
			expanded, err := worlds.ExpandWorldPattern(pattern)
			if err != nil {
				return fmt.Errorf("failed to expand pattern %s: %w", pattern, err)
			}
			worldNames = append(worldNames, expanded...)
		}

		if len(worldNames) == 0 {
			return fmt.Errorf("no worlds found matching patterns")
		}

		opts := maps.BuildOptions{
			MapName:     mapName,
			Force:       force,
			RangesOnly:  rangesOnly,
			LockFile:    lockFile,
			LockTimeout: lockTimeout,
			NoLock:      noLock,
			NonBlocking: nonBlocking,
			LogLevel:    logLevel,
			Schedule:    schedule,
		}
		if cmd.Flags().Changed("snapshot-time") {
			raw, _ := cmd.Flags().GetString("snapshot-time")
			start, err := time.Parse(time.RFC3339, raw)
			if err != nil || start.Unix() <= 0 || start.After(time.Now()) {
				return fmt.Errorf("expected a past RFC3339 snapshot time, got %q", raw)
			}
			if len(worldNames) != 1 || nonBlocking {
				return fmt.Errorf("--snapshot-time requires one world and cannot use --non-blocking")
			}
			opts.SnapshotEpoch = start.Unix()
		}
		if dryRun {
			return printBuildPlans(cmd.OutOrStdout(), worldNames, opts)
		}
		if len(worldNames) == 1 && !parallel {
			opts.WorldName = worldNames[0]
			return maps.NewBuilder().Build(opts)
		}
		return buildBatch(worldNames, opts, parallel, maxWorkers)
	},
}

var mapPreviewCmd = &cobra.Command{
	Use:               "preview <world> <map>",
	Short:             "Generate preview image for a map",
	Args:              cobra.ExactArgs(2),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldName := args[0]
		mapName := args[1]
		logLevel, _ := cmd.Flags().GetString("log-level")

		builder := maps.NewBuilder()
		return builder.GeneratePreview(worldName, mapName, logLevel)
	},
}

var mapManifestCmd = &cobra.Command{
	Use:               "manifest <world> [worlds...]",
	Short:             "Build manifests for all maps in one or more worlds",
	Args:              cobra.MinimumNArgs(1),
	ValidArgsFunction: mapWorldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		noPreview, _ := cmd.Flags().GetBool("no-preview")
		previewOnly, _ := cmd.Flags().GetBool("preview-only")
		parallel, _ := cmd.Flags().GetBool("parallel")
		maxWorkers, _ := cmd.Flags().GetInt("max-workers")
		logLevel, _ := cmd.Flags().GetString("log-level")

		// Expand all patterns to world names
		worldNames := make([]string, 0)
		for _, pattern := range args {
			expanded, err := worlds.ExpandWorldPattern(pattern)
			if err != nil {
				return fmt.Errorf("failed to expand pattern %s: %w", pattern, err)
			}
			worldNames = append(worldNames, expanded...)
		}

		if len(worldNames) == 0 {
			return fmt.Errorf("no worlds found matching patterns")
		}

		updateIndex, _ := cmd.Flags().GetBool("update-index")
		builder := maps.NewManifestBuilder()

		var err error
		if len(worldNames) == 1 && !parallel {
			// Single world, process directly
			opts := maps.ManifestOptions{
				WorldName:        worldNames[0],
				GeneratePreviews: !noPreview,
				PreviewOnly:      previewOnly,
				LogLevel:         logLevel,
			}
			err = builder.BuildManifests(worldNames[0], opts)
		} else {
			// Multiple worlds - batch processing
			err = manifestBatch(worldNames, maps.ManifestOptions{
				GeneratePreviews: !noPreview,
				PreviewOnly:      previewOnly,
				LogLevel:         logLevel,
			}, parallel, maxWorkers)
		}

		if err != nil {
			return err
		}

		// Update aggregate index if requested
		if updateIndex {
			return builder.BuildAggregateIndex()
		}

		return nil
	},
}

// worldThenMapCompletionFunc completes a world, then a map from that world's
// map-config.yml
func worldThenMapCompletionFunc(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	switch len(args) {
	case 0:
		return worldCompletionFunc(cmd, args, toComplete)
	case 1:
		mapConfig, err := config.LoadMapConfig(filepath.Join(config.Get().WorldsDir, args[0]))
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		names := make([]string, 0, len(mapConfig.Maps))
		for _, m := range mapConfig.Maps {
			names = append(names, m.Name)
		}
		return names, cobra.ShellCompDirectiveNoFileComp
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

var mapCleanCmd = &cobra.Command{
	Use:   "clean <world> [map]",
	Short: "Remove stale map tiles and map directories",
	Long: `Removes tiles in an image format a map no longer uses (it keeps the format
named in the map's unmined.map.properties.js; maps whose format is unknown are
skipped). Without a map argument, also removes directories under the world's
maps dir that no map in map-config.yml renders to (skipped, with a note, when
a map's output_subdir is the maps dir itself or outside it).

Takes the map build lock, so it fails while a map build is running.

The next map backup (aws s3 sync --delete) removes them from S3 too.`,
	Args:              cobra.RangeArgs(1, 2),
	ValidArgsFunction: worldThenMapCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		opts := maps.CleanOptions{WorldName: args[0], DryRun: dryRun}
		if len(args) > 1 {
			opts.MapName = args[1]
		}
		result, err := maps.NewBuilder().Clean(opts)
		if result != nil {
			printCleanResult(cmd, result, dryRun)
		}
		return err
	},
}

func printCleanResult(cmd *cobra.Command, r *maps.CleanResult, dryRun bool) {
	out := cmd.OutOrStdout()
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	for _, m := range r.Maps {
		if m.Skipped != "" {
			fmt.Fprintf(out, "%s: skipped, %s\n", m.Map, m.Skipped)
			continue
		}
		fmt.Fprintf(out, "%s (%s): %s %d stale tiles, %s\n", m.Map, m.Format, verb, m.Files, formatSize(m.Bytes))
	}
	for _, o := range r.Orphans {
		fmt.Fprintf(out, "%s/: not in map-config.yml, %s (%d files, %s)\n", filepath.Base(o.Dir), verb, o.Files, formatSize(o.Bytes))
	}
	if r.OrphansSkipped != "" {
		fmt.Fprintf(out, "Not checking for map directories missing from map-config.yml: %s\n", r.OrphansSkipped)
	}
	fmt.Fprintf(out, "Total: %s %d files, %s\n", verb, r.TotalFiles(), formatSize(r.TotalBytes()))
}

var mapIndexCmd = &cobra.Command{
	Use:               "index",
	Short:             "Generate aggregate manifest and HTML index page",
	Long:              "Generates world_manifest.json and index.html in the maps directory",
	Args:              cobra.NoArgs,
	ValidArgsFunction: cobra.NoFileCompletions,
	RunE: func(cmd *cobra.Command, args []string) error {
		builder := maps.NewManifestBuilder()
		return builder.BuildAggregateIndex()
	},
}

var mapConfigCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage map configuration files",
	Long:  "Commands for managing map-config.yml files for worlds",
}

var mapConfigGenerateCmd = &cobra.Command{
	Use:               "generate <world>",
	Short:             "Generate a basic map-config.yml file for a world",
	Long:              "Creates a map-config.yml file with default settings and a spawn area zoom region based on NBT spawn coordinates",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldName := args[0]
		force, _ := cmd.Flags().GetBool("force")
		radius, _ := cmd.Flags().GetInt("radius")
		output, _ := cmd.Flags().GetString("output")

		// Get world info to retrieve spawn coordinates
		worldInfo, err := worlds.GetWorldInfo(worldName)
		if err != nil {
			return fmt.Errorf("failed to get world info: %w", err)
		}

		// Determine output path
		worldPath := worldInfo.Path
		configPath := filepath.Join(worldPath, "map-config.yml")
		if output != "" {
			configPath = output
		}

		// Check if config already exists
		if _, err := os.Stat(configPath); err == nil && !force {
			return fmt.Errorf("map-config.yml already exists at %s (use --force to overwrite)", configPath)
		}

		// Create map config with defaults
		zoomoutDefault := 6
		zoominDefault := 0
		zoominSpawn := 2
		zoomoutSpawn := 0
		topYNether := 68
		shadows3d := "3d"
		shadows2d := "2d"
		nightFalse := false

		mapConfig := &config.MapConfig{
			Defaults: config.MapDefaults{
				Zoomout:         zoomoutDefault,
				Zoomin:          zoominDefault,
				ImageFormat:     "webp",
				ChunkProcessors: 4,
			},
			Maps: []config.MapDefinition{
				{
					Name:         "overworld",
					Dimension:    "overworld",
					OutputSubdir: "overworld",
					Options: config.MapOptions{
						Shadows: shadows3d,
					},
					Ranges: []config.MapRange{
						{
							Name:    "spawn_area",
							Center:  [2]int{int(worldInfo.SpawnX), int(worldInfo.SpawnZ)},
							Radius:  radius,
							Zoomout: &zoomoutSpawn,
							Zoomin:  &zoominSpawn,
						},
					},
				},
				{
					Name:         "nether",
					Dimension:    "nether",
					OutputSubdir: "nether",
					Options: config.MapOptions{
						TopY:    &topYNether,
						Shadows: shadows2d,
						Night:   &nightFalse,
					},
				},
				{
					Name:         "end",
					Dimension:    "end",
					OutputSubdir: "end",
					Options: config.MapOptions{
						Shadows: shadows2d,
						Night:   &nightFalse,
					},
				},
			},
		}

		// Save the config
		// SaveMapConfig can accept either a directory path or full file path
		if err := config.SaveMapConfig(configPath, mapConfig); err != nil {
			return fmt.Errorf("failed to save map-config.yml: %w", err)
		}

		log.Info().
			Str("world", worldName).
			Str("path", configPath).
			Int32("spawnX", worldInfo.SpawnX).
			Int32("spawnZ", worldInfo.SpawnZ).
			Int("radius", radius).
			Msg("map-config.yml created")

		return nil
	},
}

var mapConfigGetCmd = &cobra.Command{
	Use:               "get <world> [path]",
	Short:             "Get config value(s) from map-config.yml",
	Long:              "Display config values. If path is specified, shows that field. Otherwise shows full config.",
	Args:              cobra.RangeArgs(1, 2),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldName := args[0]
		var path string
		if len(args) > 1 {
			path = args[1]
		}

		format, _ := cmd.Flags().GetString("format")

		// Get world info
		worldInfo, err := worlds.GetWorldInfo(worldName)
		if err != nil {
			return fmt.Errorf("failed to get world info: %w", err)
		}

		// Load config
		mapConfig, err := config.LoadMapConfig(worldInfo.Path)
		if err != nil {
			return fmt.Errorf("failed to load map-config.yml: %w", err)
		}

		// Get field value
		value, err := config.GetConfigField(path, mapConfig)
		if err != nil {
			return fmt.Errorf("failed to get field: %w", err)
		}

		data, err := marshalConfigValue(value, format)
		if err != nil {
			return err
		}
		fmt.Print(string(data))

		return nil
	},
}

// marshalConfigValue renders a map config value as YAML or JSON. The config
// structs only carry yaml tags, so JSON goes through a YAML round trip to keep
// the same key names and omitempty behaviour as the YAML output.
func marshalConfigValue(value interface{}, format string) ([]byte, error) {
	switch format {
	case "yaml", "":
		data, err := yaml.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal value: %w", err)
		}
		return data, nil
	case "json":
		data, err := yaml.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal value: %w", err)
		}
		var generic interface{}
		if err := yaml.Unmarshal(data, &generic); err != nil {
			return nil, fmt.Errorf("failed to convert value: %w", err)
		}
		out, err := json.MarshalIndent(generic, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("failed to marshal value: %w", err)
		}
		return append(out, '\n'), nil
	default:
		return nil, fmt.Errorf("unsupported format: %s (supported: yaml, json)", format)
	}
}

var mapConfigCatCmd = &cobra.Command{
	Use:               "cat <world>",
	Aliases:           []string{"show"},
	Short:             "Print the raw map-config.yml for a world",
	Long:              "Prints map-config.yml exactly as it exists on disk, including comments and formatting. Use 'get' to see the parsed config with defaults applied.",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldInfo, err := worlds.GetWorldInfo(args[0])
		if err != nil {
			return fmt.Errorf("failed to get world info: %w", err)
		}

		configPath := filepath.Join(worldInfo.Path, "map-config.yml")
		data, err := os.ReadFile(configPath)
		if err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("map-config.yml not found at %s", configPath)
			}
			return fmt.Errorf("failed to read map-config.yml: %w", err)
		}

		_, err = cmd.OutOrStdout().Write(data)
		return err
	},
}

var mapConfigSetCmd = &cobra.Command{
	Use:               "set <world> <path> <value>",
	Short:             "Set a config value in map-config.yml",
	Long:              "Set a specific field value using dot notation path (e.g., defaults.zoomout)",
	Args:              cobra.ExactArgs(3),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldName := args[0]
		path := args[1]
		valueStr := args[2]

		// Get world info
		worldInfo, err := worlds.GetWorldInfo(worldName)
		if err != nil {
			return fmt.Errorf("failed to get world info: %w", err)
		}

		// Load config
		mapConfig, err := config.LoadMapConfig(worldInfo.Path)
		if err != nil {
			return fmt.Errorf("failed to load map-config.yml: %w", err)
		}

		// Parse value (try int, bool, then string)
		var value interface{}
		if intVal, err := strconv.Atoi(valueStr); err == nil {
			value = intVal
		} else if boolVal, err := strconv.ParseBool(valueStr); err == nil {
			value = boolVal
		} else {
			value = valueStr
		}

		// Set value
		if err := config.SetConfigField(path, value, mapConfig); err != nil {
			return fmt.Errorf("failed to set field: %w", err)
		}

		// Save config
		if err := config.SaveMapConfig(worldInfo.Path, mapConfig); err != nil {
			return fmt.Errorf("failed to save map-config.yml: %w", err)
		}

		log.Info().Str("world", worldName).Str("path", path).Msg("config value updated")
		return nil
	},
}

var mapConfigValidateCmd = &cobra.Command{
	Use:               "validate <world>",
	Short:             "Validate map-config.yml structure and values",
	Long:              "Checks that the map-config.yml file is valid and all values are within acceptable ranges",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldName := args[0]

		// Get world info
		worldInfo, err := worlds.GetWorldInfo(worldName)
		if err != nil {
			return fmt.Errorf("failed to get world info: %w", err)
		}

		// Load config
		mapConfig, err := config.LoadMapConfig(worldInfo.Path)
		if err != nil {
			return fmt.Errorf("failed to load map-config.yml: %w", err)
		}

		// Validate config
		errs := config.ValidateMapConfig(mapConfig)
		if len(errs) > 0 {
			fmt.Fprintf(os.Stderr, "Validation failed with %d error(s):\n", len(errs))
			for _, e := range errs {
				fmt.Fprintf(os.Stderr, "  - %s\n", e)
			}
			return fmt.Errorf("validation failed")
		}

		fmt.Println("✓ map-config.yml is valid")
		return nil
	},
}

var mapConfigEditCmd = &cobra.Command{
	Use:               "edit <world>",
	Short:             "Interactively edit map-config.yml",
	Long:              "Opens an interactive menu-driven editor for map-config.yml",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		worldName := args[0]

		// Get world info
		worldInfo, err := worlds.GetWorldInfo(worldName)
		if err != nil {
			return fmt.Errorf("failed to get world info: %w", err)
		}

		// Load or create config
		var mapConfig *config.MapConfig
		mapConfig, err = config.LoadMapConfig(worldInfo.Path)
		if err != nil {
			// Config doesn't exist, create a basic one
			fmt.Printf("No map-config.yml found. Creating a basic configuration...\n")
			mapConfig = &config.MapConfig{
				Defaults: config.MapDefaults{
					Zoomout:         6,
					Zoomin:          0,
					ImageFormat:     "webp",
					ChunkProcessors: 4,
				},
				Maps: []config.MapDefinition{
					{
						Name:         "overworld",
						Dimension:    "overworld",
						OutputSubdir: "overworld",
					},
				},
			}
		}

		// Run interactive editor
		if err := runInteractiveEditor(worldInfo.Path, mapConfig); err != nil {
			return err
		}

		return nil
	},
}

// Map backup service commands
var mapBackupCmd = &cobra.Command{
	Use:   "backup",
	Short: "Manage map backup service",
}

var mapBackupStatusCmd = &cobra.Command{
	Use:               "status <world>",
	Short:             "Show status of the map backup service and timer",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		service := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitService)
		timer := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitTimer)
		fmt.Println("=== Service ===")
		_ = systemd.Status(service) // best-effort: still show timer status below even if this fails
		fmt.Println("\n=== Timer ===")
		return systemd.Status(timer)
	},
}

var mapBackupStartCmd = &cobra.Command{
	Use:               "start <world>",
	Short:             "Trigger a map backup now",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		unit := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitService)
		return systemd.Start(unit)
	},
}

var mapBackupStopCmd = &cobra.Command{
	Use:               "stop <world>",
	Short:             "Stop a running map backup",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		unit := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitService)
		return systemd.Stop(unit)
	},
}

var mapBackupEnableCmd = &cobra.Command{
	Use:               "enable <world>",
	Short:             "Enable the map backup timer",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		timer := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitTimer)
		return systemd.EnableNow(timer)
	},
}

var mapBackupDisableCmd = &cobra.Command{
	Use:               "disable <world>",
	Short:             "Disable the map backup timer",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		timer := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitTimer)
		return systemd.Disable(timer)
	},
}

var mapBackupLogsCmd = &cobra.Command{
	Use:               "logs <world>",
	Short:             "View logs for the map backup service",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		unit := systemd.FormatUnitName("minecraft-map-backup", args[0], systemd.UnitService)
		opts := systemd.LogOptions{
			Follow:  mapLogsFollow,
			Lines:   mapLogsLines,
			Since:   mapLogsSince,
			Output:  mapLogsOutput,
			NoPager: mapLogsNoPager,
		}
		return systemd.Logs(unit, opts)
	},
}

// Map build service subcommands (manages minecraft-map-build systemd service)
var mapBuildStatusCmd = &cobra.Command{
	Use:               "status <world>",
	Short:             "Show status of the map build service and timer",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		service := systemd.FormatUnitName("minecraft-map-build", args[0], systemd.UnitService)
		timer := systemd.FormatUnitName("minecraft-map-build", args[0], systemd.UnitTimer)
		dailyService := systemd.FormatUnitName("minecraft-map-build-daily", args[0], systemd.UnitService)
		dailyTimer := systemd.FormatUnitName("minecraft-map-build-daily", args[0], systemd.UnitTimer)
		// best-effort: show every unit even if one fails
		fmt.Println("=== Service ===")
		_ = systemd.Status(service)
		fmt.Println("\n=== Daily service ===")
		_ = systemd.Status(dailyService)
		fmt.Println("\n=== Daily timer ===")
		_ = systemd.Status(dailyTimer)
		fmt.Println("\n=== Timer ===")
		return systemd.Status(timer)
	},
}

var mapBuildStartCmd = &cobra.Command{
	Use:               "start <world>",
	Short:             "Trigger a map build via systemd (periodic maps only)",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		unit := systemd.FormatUnitName("minecraft-map-build", args[0], systemd.UnitService)
		return systemd.Start(unit)
	},
}

var mapBuildStopCmd = &cobra.Command{
	Use:               "stop <world>",
	Short:             "Stop a running map build (periodic or daily)",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		unit := systemd.FormatUnitName("minecraft-map-build", args[0], systemd.UnitService)
		daily := systemd.FormatUnitName("minecraft-map-build-daily", args[0], systemd.UnitService)
		return errors.Join(systemd.Stop(unit), systemd.Stop(daily))
	},
}

var mapBuildEnableCmd = &cobra.Command{
	Use:   "enable <world>",
	Short: "Enable the map build timers (periodic and daily)",
	Long: "Enable the map build timers. The daily timer is enabled and started. " +
		"The periodic timer runs while the world is running. " +
		"It requires the world's server, so it's only started now if that world is already running; " +
		"starting it for a stopped world would start a second world alongside the running one.",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		daily := systemd.FormatUnitName("minecraft-map-build-daily", args[0], systemd.UnitTimer)
		if err := systemd.EnableNow(daily); err != nil {
			return err
		}
		timer := systemd.FormatUnitName("minecraft-map-build", args[0], systemd.UnitTimer)
		if err := systemd.Enable(timer); err != nil {
			return err
		}

		service := systemd.FormatUnitName("minecraft", args[0], systemd.UnitService)
		if running, _ := systemd.IsActive(service); running {
			return systemd.Start(timer)
		}
		fmt.Printf("%s enabled; it starts with %s\n", timer, service)
		return nil
	},
}

var mapBuildDisableCmd = &cobra.Command{
	Use:               "disable <world>",
	Short:             "Disable the map build timers (periodic and daily)",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		timer := systemd.FormatUnitName("minecraft-map-build", args[0], systemd.UnitTimer)
		daily := systemd.FormatUnitName("minecraft-map-build-daily", args[0], systemd.UnitTimer)
		// The daily timer isn't tied to the world, so stop it too or it keeps
		// firing until the next boot
		return errors.Join(systemd.Disable(timer), systemd.Disable(daily), systemd.Stop(daily))
	},
}

var mapBuildLogsCmd = &cobra.Command{
	Use:               "logs <world>",
	Short:             "View logs for the map build services (periodic and daily)",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		// journalctl -u matches a glob against the journal: this covers
		// minecraft-map-build@ and minecraft-map-build-daily@
		unit := systemd.FormatUnitName("minecraft-map-build*", args[0], systemd.UnitService)
		opts := systemd.LogOptions{
			Follow:  mapLogsFollow,
			Lines:   mapLogsLines,
			Since:   mapLogsSince,
			Output:  mapLogsOutput,
			NoPager: mapLogsNoPager,
		}
		return systemd.Logs(unit, opts)
	},
}

func init() {
	// Flags for map build now command
	mapBuildNowCmd.Flags().String("map", "", "Build only a specific map (by name)")
	mapBuildNowCmd.Flags().Bool("force", false, "Force rebuild even if map is up to date")
	mapBuildNowCmd.Flags().Bool("ranges-only", false, "Re-render every range and skip the base map (fails if imageformat changed)")
	mapBuildNowCmd.Flags().String("lock-file", "", "Path to lock file (default: from config)")
	mapBuildNowCmd.Flags().Duration("lock-timeout", 0, "Maximum time to wait for lock (0 = block forever)")
	mapBuildNowCmd.Flags().Bool("no-lock", false, "Disable file locking")
	mapBuildNowCmd.Flags().Bool("non-blocking", false, "Exit immediately if lock is held")
	mapBuildNowCmd.Flags().Bool("parallel", false, "Process multiple worlds in parallel")
	mapBuildNowCmd.Flags().Int("max-workers", runtime.NumCPU(), "Maximum number of parallel workers")
	mapBuildNowCmd.Flags().Bool("dry-run", false, "Print what would render and why, without rendering")
	mapBuildNowCmd.Flags().String("snapshot-time", "", "Restic snapshot start (RFC3339) for one restored world")
	mapBuildNowCmd.Flags().String("schedule", "", "Trigger that started the build (periodic, daily); unset builds periodic and daily maps")
	mapBuildNowCmd.Flags().String("log-level", "warning", "uNmINeD log level (verbose, debug, information, warning, error, fatal)")

	mapPreviewCmd.Flags().String("log-level", "warning", "uNmINeD log level (verbose, debug, information, warning, error, fatal)")

	mapManifestCmd.Flags().Bool("no-preview", false, "Skip preview generation")
	mapManifestCmd.Flags().Bool("preview-only", false, "Only generate previews, skip manifest")
	mapManifestCmd.Flags().Bool("parallel", false, "Process multiple worlds in parallel")
	mapManifestCmd.Flags().Int("max-workers", runtime.NumCPU(), "Maximum number of parallel workers")
	mapManifestCmd.Flags().Bool("update-index", false, "Update aggregate manifest and HTML index after manifest generation")
	mapManifestCmd.Flags().String("log-level", "warning", "uNmINeD log level (verbose, debug, information, warning, error, fatal)")

	mapConfigGenerateCmd.Flags().Bool("force", false, "Overwrite existing config file")
	mapConfigGenerateCmd.Flags().Int("radius", 2048, "Radius of the spawn area zoom region")
	mapConfigGenerateCmd.Flags().String("output", "", "Output path for config file (default: <worldPath>/map-config.yml)")

	mapConfigGetCmd.Flags().String("format", "yaml", "Output format (yaml, json)")

	mapCleanCmd.Flags().Bool("dry-run", false, "List what would be removed without removing it")

	// Map build command with subcommands
	MapCmd.AddCommand(mapBuildCmd)
	mapBuildCmd.AddCommand(mapBuildNowCmd)
	mapBuildCmd.AddCommand(mapBuildStatusCmd)
	mapBuildCmd.AddCommand(mapBuildStartCmd)
	mapBuildCmd.AddCommand(mapBuildStopCmd)
	mapBuildCmd.AddCommand(mapBuildEnableCmd)
	mapBuildCmd.AddCommand(mapBuildDisableCmd)
	mapBuildCmd.AddCommand(mapBuildLogsCmd)

	MapCmd.AddCommand(mapPreviewCmd)
	MapCmd.AddCommand(mapManifestCmd)
	MapCmd.AddCommand(mapIndexCmd)
	MapCmd.AddCommand(mapCleanCmd)

	mapConfigCmd.AddCommand(mapConfigGenerateCmd)
	mapConfigCmd.AddCommand(mapConfigGetCmd)
	mapConfigCmd.AddCommand(mapConfigCatCmd)
	mapConfigCmd.AddCommand(mapConfigSetCmd)
	mapConfigCmd.AddCommand(mapConfigValidateCmd)
	mapConfigCmd.AddCommand(mapConfigEditCmd)
	MapCmd.AddCommand(mapConfigCmd)

	// Map backup service commands
	MapCmd.AddCommand(mapBackupCmd)
	mapBackupCmd.AddCommand(mapBackupStatusCmd)
	mapBackupCmd.AddCommand(mapBackupStartCmd)
	mapBackupCmd.AddCommand(mapBackupStopCmd)
	mapBackupCmd.AddCommand(mapBackupEnableCmd)
	mapBackupCmd.AddCommand(mapBackupDisableCmd)
	mapBackupCmd.AddCommand(mapBackupLogsCmd)

	// Logs flags for map backup
	mapBackupLogsCmd.Flags().BoolVarP(&mapLogsFollow, "follow", "f", false, "Follow log output")
	mapBackupLogsCmd.Flags().IntVarP(&mapLogsLines, "lines", "n", 100, "Number of lines to show")
	mapBackupLogsCmd.Flags().StringVar(&mapLogsSince, "since", "", "Show logs since timestamp (e.g., '1 hour ago')")
	mapBackupLogsCmd.Flags().StringVarP(&mapLogsOutput, "output", "o", "", "Output format (short, json, cat)")
	mapBackupLogsCmd.Flags().BoolVar(&mapLogsNoPager, "no-pager", false, "Disable paging")

	// Logs flags for map build
	mapBuildLogsCmd.Flags().BoolVarP(&mapLogsFollow, "follow", "f", false, "Follow log output")
	mapBuildLogsCmd.Flags().IntVarP(&mapLogsLines, "lines", "n", 100, "Number of lines to show")
	mapBuildLogsCmd.Flags().StringVar(&mapLogsSince, "since", "", "Show logs since timestamp (e.g., '1 hour ago')")
	mapBuildLogsCmd.Flags().StringVarP(&mapLogsOutput, "output", "o", "", "Output format (short, json, cat)")
	mapBuildLogsCmd.Flags().BoolVar(&mapLogsNoPager, "no-pager", false, "Disable paging")
}

// runInteractiveEditor runs the interactive configuration editor
func runInteractiveEditor(worldPath string, mapConfig *config.MapConfig) error {
	for {
		var choice string
		prompt := &survey.Select{
			Message: "What would you like to edit?",
			Options: []string{
				"Edit defaults",
				"Edit maps",
				"Add new map",
				"Delete map",
				"Validate config",
				"Save and exit",
				"Exit without saving",
			},
		}
		if err := survey.AskOne(prompt, &choice); err != nil {
			return err
		}

		switch choice {
		case "Edit defaults":
			if err := editDefaults(mapConfig); err != nil {
				fmt.Printf("Error: %v\n", err)
			}
		case "Edit maps":
			if err := editMaps(mapConfig); err != nil {
				fmt.Printf("Error: %v\n", err)
			}
		case "Add new map":
			if err := addMap(mapConfig); err != nil {
				fmt.Printf("Error: %v\n", err)
			}
		case "Delete map":
			if err := deleteMap(mapConfig); err != nil {
				fmt.Printf("Error: %v\n", err)
			}
		case "Validate config":
			errs := config.ValidateMapConfig(mapConfig)
			if len(errs) > 0 {
				fmt.Printf("Validation failed with %d error(s):\n", len(errs))
				for _, e := range errs {
					fmt.Printf("  - %s\n", e)
				}
			} else {
				fmt.Println("✓ Config is valid")
			}
		case "Save and exit":
			if err := config.SaveMapConfig(worldPath, mapConfig); err != nil {
				return fmt.Errorf("failed to save config: %w", err)
			}
			fmt.Println("✓ Config saved successfully")
			return nil
		case "Exit without saving":
			fmt.Println("Exiting without saving...")
			return nil
		}
	}
}

func editDefaults(mapConfig *config.MapConfig) error {
	var zoomoutStr string
	var zoominStr string
	var imageFormat string
	var chunkProcessorsStr string

	zoomoutPrompt := &survey.Input{
		Message: "Zoomout (default):",
		Default: fmt.Sprintf("%d", mapConfig.Defaults.Zoomout),
	}
	if err := survey.AskOne(zoomoutPrompt, &zoomoutStr); err != nil {
		return err
	}
	zoomout, err := strconv.Atoi(zoomoutStr)
	if err != nil {
		return fmt.Errorf("invalid zoomout value: %w", err)
	}

	zoominPrompt := &survey.Input{
		Message: "Zoomin (default):",
		Default: fmt.Sprintf("%d", mapConfig.Defaults.Zoomin),
	}
	if err := survey.AskOne(zoominPrompt, &zoominStr); err != nil {
		return err
	}
	zoomin, err := strconv.Atoi(zoominStr)
	if err != nil {
		return fmt.Errorf("invalid zoomin value: %w", err)
	}

	imageFormatPrompt := &survey.Select{
		Message: "Image format:",
		Options: []string{"jpeg", "png", "webp"},
		Default: mapConfig.Defaults.ImageFormat,
	}
	if err := survey.AskOne(imageFormatPrompt, &imageFormat); err != nil {
		return err
	}

	chunkProcessorsPrompt := &survey.Input{
		Message: "Chunk processors:",
		Default: fmt.Sprintf("%d", mapConfig.Defaults.ChunkProcessors),
	}
	if err := survey.AskOne(chunkProcessorsPrompt, &chunkProcessorsStr); err != nil {
		return err
	}
	chunkProcessors, err := strconv.Atoi(chunkProcessorsStr)
	if err != nil {
		return fmt.Errorf("invalid chunkProcessors value: %w", err)
	}

	mapConfig.Defaults.Zoomout = zoomout
	mapConfig.Defaults.Zoomin = zoomin
	mapConfig.Defaults.ImageFormat = imageFormat
	mapConfig.Defaults.ChunkProcessors = chunkProcessors

	fmt.Println("✓ Defaults updated")
	return nil
}

func editMaps(mapConfig *config.MapConfig) error {
	if len(mapConfig.Maps) == 0 {
		fmt.Println("No maps defined. Add a map first.")
		return nil
	}

	// Create map selection list
	mapNames := make([]string, len(mapConfig.Maps))
	for i, m := range mapConfig.Maps {
		mapNames[i] = fmt.Sprintf("%s (%s)", m.Name, m.Dimension)
	}

	var selected string
	prompt := &survey.Select{
		Message: "Select map to edit:",
		Options: mapNames,
	}
	if err := survey.AskOne(prompt, &selected); err != nil {
		return err
	}

	// Find selected map
	var mapIdx int
	for i, m := range mapConfig.Maps {
		if fmt.Sprintf("%s (%s)", m.Name, m.Dimension) == selected {
			mapIdx = i
			break
		}
	}

	// Edit the map
	return editMap(mapConfig, mapIdx)
}

func editMap(mapConfig *config.MapConfig, idx int) error {
	if idx < 0 || idx >= len(mapConfig.Maps) {
		return fmt.Errorf("invalid map index")
	}

	m := &mapConfig.Maps[idx]

	// Edit name
	var name string
	namePrompt := &survey.Input{
		Message: "Map name:",
		Default: m.Name,
	}
	if err := survey.AskOne(namePrompt, &name); err != nil {
		return err
	}
	m.Name = name

	// Edit dimension
	var dimension string
	dimPrompt := &survey.Select{
		Message: "Dimension:",
		Options: []string{"overworld", "nether", "end"},
		Default: m.Dimension,
	}
	if err := survey.AskOne(dimPrompt, &dimension); err != nil {
		return err
	}
	m.Dimension = dimension

	// Edit output subdir
	var outputSubdir string
	outputPrompt := &survey.Input{
		Message: "Output subdir:",
		Default: m.OutputSubdir,
	}
	if err := survey.AskOne(outputPrompt, &outputSubdir); err != nil {
		return err
	}
	m.OutputSubdir = outputSubdir

	fmt.Println("✓ Map updated")
	return nil
}

func addMap(mapConfig *config.MapConfig) error {
	var name string
	var dimension string
	var outputSubdir string

	namePrompt := &survey.Input{
		Message: "Map name:",
	}
	if err := survey.AskOne(namePrompt, &name); err != nil {
		return err
	}

	dimPrompt := &survey.Select{
		Message: "Dimension:",
		Options: []string{"overworld", "nether", "end"},
	}
	if err := survey.AskOne(dimPrompt, &dimension); err != nil {
		return err
	}

	outputPrompt := &survey.Input{
		Message: "Output subdir:",
		Default: name,
	}
	if err := survey.AskOne(outputPrompt, &outputSubdir); err != nil {
		return err
	}

	mapConfig.Maps = append(mapConfig.Maps, config.MapDefinition{
		Name:         name,
		Dimension:    dimension,
		OutputSubdir: outputSubdir,
	})

	fmt.Printf("✓ Map '%s' added\n", name)
	return nil
}

func deleteMap(mapConfig *config.MapConfig) error {
	if len(mapConfig.Maps) == 0 {
		fmt.Println("No maps to delete.")
		return nil
	}

	// Create map selection list
	mapNames := make([]string, len(mapConfig.Maps))
	for i, m := range mapConfig.Maps {
		mapNames[i] = fmt.Sprintf("%s (%s)", m.Name, m.Dimension)
	}

	var selected string
	prompt := &survey.Select{
		Message: "Select map to delete:",
		Options: mapNames,
	}
	if err := survey.AskOne(prompt, &selected); err != nil {
		return err
	}

	// Confirm deletion
	var confirm bool
	confirmPrompt := &survey.Confirm{
		Message: "Are you sure you want to delete this map?",
		Default: false,
	}
	if err := survey.AskOne(confirmPrompt, &confirm); err != nil {
		return err
	}

	if !confirm {
		return nil
	}

	// Find and delete
	for i, m := range mapConfig.Maps {
		if fmt.Sprintf("%s (%s)", m.Name, m.Dimension) == selected {
			mapConfig.Maps = append(mapConfig.Maps[:i], mapConfig.Maps[i+1:]...)
			fmt.Printf("✓ Map '%s' deleted\n", m.Name)
			return nil
		}
	}

	return nil
}

// runWorldBatch runs work for each world name, either sequentially or via a
// bounded worker pool, and returns the first error encountered. Sequential
// runs log each failure as they happen (so progress is visible); parallel
// runs collect results and only report the first error once all workers finish.
func runWorldBatch(worldNames []string, parallel bool, maxWorkers int, failureMsg string, work func(worldName string) error) error {
	if !parallel {
		var firstErr error
		for _, worldName := range worldNames {
			if err := work(worldName); err != nil {
				log.Error().Err(err).Str("world", worldName).Msg(failureMsg)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		return firstErr
	}

	// Parallel processing with worker pool
	if maxWorkers <= 0 {
		maxWorkers = runtime.NumCPU()
	}
	if maxWorkers > len(worldNames) {
		maxWorkers = len(worldNames)
	}

	var wg sync.WaitGroup
	semaphore := make(chan struct{}, maxWorkers)
	errors := make([]error, len(worldNames))

	for i, worldName := range worldNames {
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			semaphore <- struct{}{}        // Acquire
			defer func() { <-semaphore }() // Release

			errors[idx] = work(name)
		}(i, worldName)
	}

	wg.Wait()

	// Return first error if any
	for _, err := range errors {
		if err != nil {
			return err
		}
	}
	return nil
}

// printBuildPlans prints, for each world and map, what a build with opts
// would do and why. Worlds that can't be planned are reported and the rest
// still printed; the error names them.
func printBuildPlans(w io.Writer, worldNames []string, baseOpts maps.BuildOptions) error {
	var failed []string
	for _, worldName := range worldNames {
		opts := baseOpts
		opts.WorldName = worldName
		plans, err := maps.NewBuilder().Plan(opts)
		fmt.Fprintf(w, "%s:\n", worldName)
		if len(plans) == 0 && err == nil {
			fmt.Fprintln(w, "  no maps to build")
		}
		for _, p := range plans {
			line := fmt.Sprintf("  %s: %s (%s)", p.Map, p.Action, p.Reason)
			if p.Action != maps.ActionSkip && len(p.Ranges) > 0 {
				line += "; ranges: " + strings.Join(p.Ranges, ", ")
			}
			if p.Action == maps.ActionFull {
				line += "; then the base map"
			}
			fmt.Fprintln(w, line)
		}
		if err != nil {
			fmt.Fprintf(w, "  error: %v\n", err)
			failed = append(failed, worldName)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("can't plan a build for: %s", strings.Join(failed, ", "))
	}
	return nil
}

// buildBatch processes multiple worlds in batch
func buildBatch(worldNames []string, baseOpts maps.BuildOptions, parallel bool, maxWorkers int) error {
	return runWorldBatch(worldNames, parallel, maxWorkers, "failed to build maps", func(worldName string) error {
		builder := maps.NewBuilder()
		opts := baseOpts
		opts.WorldName = worldName
		return builder.Build(opts)
	})
}

// manifestBatch processes multiple worlds for manifest generation
func manifestBatch(worldNames []string, baseOpts maps.ManifestOptions, parallel bool, maxWorkers int) error {
	return runWorldBatch(worldNames, parallel, maxWorkers, "failed to build manifests", func(worldName string) error {
		builder := maps.NewManifestBuilder()
		opts := baseOpts
		opts.WorldName = worldName
		return builder.BuildManifests(worldName, opts)
	})
}
