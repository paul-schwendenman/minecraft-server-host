package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/paul/minecraftctl/pkg/backup"
	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/config"
	"github.com/paul/minecraftctl/pkg/nbt"
	"github.com/paul/minecraftctl/pkg/systemd"
	"github.com/paul/minecraftctl/pkg/worlds"
	"github.com/spf13/cobra"
)

var (
	pruneMaxInhabited time.Duration
	pruneDimension    string
	pruneKeepRadius   int
	pruneKeep         []string
	pruneApply        bool
	pruneSkipBackup   bool
	pruneJSON         bool
)

// pruneBackup backs up one world before pruning. A var so tests can stub it.
var pruneBackup = func(world string) error {
	if !backup.IsResticInstalled() {
		return fmt.Errorf("restic is not installed")
	}
	cfg, err := backup.LoadConfig()
	if err != nil {
		return err
	}
	// Back up the save dir this command prunes, wherever worlds_dir points
	cfg.WorldsDir = config.Get().WorldsDir
	return cfg.Create(world)
}

// pruneReport is the --json output of `world prune`.
type pruneReport struct {
	World             string             `json:"world"`
	SaveDir           string             `json:"save_dir"`
	Apply             bool               `json:"apply"`
	MaxInhabited      string             `json:"max_inhabited"`
	MaxInhabitedTicks int64              `json:"max_inhabited_ticks"`
	Spawn             *chunks.KeepRadius `json:"spawn_keep,omitempty"`
	Keep              []chunks.BlockBox  `json:"keep,omitempty"`
	Dimensions        []*pruneDimReport  `json:"dimensions"`
}

type pruneDimReport struct {
	*chunks.DimensionPlan
	Applied *chunks.ApplyResult `json:"applied,omitempty"`
}

func (r *pruneReport) totalPrune() int {
	n := 0
	for _, d := range r.Dimensions {
		n += d.Prune
	}
	return n
}

var worldPruneCmd = &cobra.Command{
	Use:   "prune <world>",
	Short: "Delete rarely visited chunks so they regenerate (dry run by default)",
	Long: `Delete chunks players have spent little time in (InhabitedTime below
--max-inhabited), so Minecraft regenerates them fresh the next time someone goes
there. Useful to shrink a world, or to get new-version terrain in areas nobody
built in.

By default this is a dry run: it prints what would be pruned and changes
nothing. --apply prunes: it refuses unless minecraft@<world>.service is
inactive or failed (any other state, or a systemctl error, is a refusal; with
no systemctl installed it relies on session.lock alone), holds the world's
session.lock for the whole run so no server can open it, takes a restic backup of the world first (unless --skip-backup), then rewrites
each affected region file with only the kept chunks (copied byte-for-byte) and
deletes region files left empty. The same chunks are removed from the matching
entities/ and poi/ files. Unreadable chunks are never pruned.

Chunks overlapping --keep-radius blocks around world spawn (overworld only) or
any --keep box (x1,z1,x2,z2 in block coordinates) are never pruned.`,
	Example: `  minecraftctl world prune default
  minecraftctl world prune default --max-inhabited 2m --keep -8000,0,-7000,1500
  minecraftctl world prune default --dimension all --apply`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE:              runWorldPrune,
}

func runWorldPrune(cmd *cobra.Command, args []string) error {
	world := args[0]
	if pruneMaxInhabited <= 0 {
		return fmt.Errorf("--max-inhabited must be positive")
	}
	if pruneKeepRadius < 0 {
		return fmt.Errorf("--keep-radius must not be negative")
	}
	var dims []string
	switch {
	case pruneDimension == "all":
		dims = chunks.Dimensions
	default:
		// Canonical name, so "0" gets the overworld's spawn protection
		name, ok := chunks.CanonicalDimension(pruneDimension)
		if !ok {
			return fmt.Errorf("unknown dimension %q (want overworld, nether, end or all)", pruneDimension)
		}
		dims = []string{name}
	}
	var boxes []chunks.BlockBox
	for _, s := range pruneKeep {
		b, err := chunks.ParseBlockBox(s)
		if err != nil {
			return fmt.Errorf("--keep: %w", err)
		}
		boxes = append(boxes, b)
	}

	saveDir, err := worlds.SaveDir(world)
	if err != nil {
		return err
	}

	if pruneApply {
		if err := checkWorldStopped(cmd.ErrOrStderr(), world); err != nil {
			return err
		}
		// Hold Minecraft's own session.lock through planning, backup and
		// rewrite, so a server can't open the world part way through.
		release, err := worlds.AcquireSessionLock(saveDir)
		if errors.Is(err, worlds.ErrWorldInUse) {
			return fmt.Errorf("%w; stop it first (minecraftctl world stop %s)", err, world)
		}
		if err != nil {
			return err
		}
		defer release()
	}

	report := &pruneReport{
		World:             world,
		SaveDir:           saveDir,
		Apply:             pruneApply,
		MaxInhabited:      pruneMaxInhabited.String(),
		MaxInhabitedTicks: int64(pruneMaxInhabited) * chunks.TicksPerSecond / int64(time.Second),
		Keep:              boxes,
	}
	if report.MaxInhabitedTicks <= 0 {
		return fmt.Errorf("--max-inhabited %s is under one tick", pruneMaxInhabited)
	}

	if pruneKeepRadius > 0 && containsDim(dims, "overworld") {
		info, err := nbt.ReadLevelDat(filepath.Join(saveDir, "level.dat"))
		if err != nil {
			return fmt.Errorf("read spawn for --keep-radius: %w (pass --keep-radius 0 to prune without spawn protection)", err)
		}
		report.Spawn = &chunks.KeepRadius{X: info.GetSpawnX(), Z: info.GetSpawnZ(), Radius: int32(pruneKeepRadius)}
	}

	for _, dim := range dims {
		pc := chunks.PruneCriteria{
			MaxInhabitedTicks: report.MaxInhabitedTicks,
			Protect:           chunks.Protection{Boxes: boxes},
		}
		if dim == "overworld" {
			pc.Protect.Spawn = report.Spawn
		}
		plan, err := chunks.PlanDimension(saveDir, dim, pc)
		if err != nil {
			return err
		}
		report.Dimensions = append(report.Dimensions, &pruneDimReport{DimensionPlan: plan})
	}

	out := cmd.OutOrStdout()
	if pruneApply && report.totalPrune() > 0 {
		if pruneSkipBackup {
			fmt.Fprintln(cmd.ErrOrStderr(), "Skipping backup (--skip-backup)")
		} else if err := backupToStderr(world); err != nil {
			return fmt.Errorf("backup failed, nothing pruned: %w", err)
		}
		for _, d := range report.Dimensions {
			if d.Prune == 0 {
				continue
			}
			res, err := chunks.ApplyPlan(d.DimensionPlan)
			d.Applied = &res
			if err != nil {
				if !pruneJSON {
					printPruneReport(out, report)
				}
				return fmt.Errorf("prune %s stopped part way (restore from the backup if needed): %w", d.Dimension, err)
			}
		}
	}

	if pruneJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	printPruneReport(out, report)
	return nil
}

// checkWorldStopped returns nil only when minecraft@<world> is positively
// stopped (ActiveState inactive or failed). Any other state, including
// activating/deactivating, or a systemctl failure, is a refusal. A machine
// with no systemctl at all (e.g. a local copy on macOS) is allowed, relying
// on session.lock alone, with a note on stderr.
func checkWorldStopped(stderr io.Writer, world string) error {
	unit := systemd.FormatUnitName("minecraft", world, systemd.UnitService)
	state, err := systemd.ActiveState(unit)
	if errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintf(stderr, "systemctl not found; not checking %s (relying on session.lock)\n", unit)
		return nil
	}
	if err != nil {
		return fmt.Errorf("can't tell whether %s is stopped (%v); refusing to prune", unit, err)
	}
	switch state {
	case "inactive", "failed":
		return nil
	case "active":
		return fmt.Errorf("%s is running; stop it first (minecraftctl world stop %s)", unit, world)
	}
	return fmt.Errorf("%s is %s, not stopped; wait for it to stop (minecraftctl world stop %s)", unit, state, world)
}

// backupToStderr runs pruneBackup with stdout pointed at stderr, so restic's
// output doesn't mix with the report (or break --json).
func backupToStderr(world string) error {
	stdout := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = stdout }()
	return pruneBackup(world)
}

func containsDim(dims []string, dim string) bool {
	for _, d := range dims {
		if d == dim {
			return true
		}
	}
	return false
}

func printPruneReport(out io.Writer, r *pruneReport) {
	if !r.Apply {
		fmt.Fprintln(out, "Dry run: nothing changed (pass --apply to prune)")
	}
	fmt.Fprintf(out, "Pruning chunks with InhabitedTime under %s\n", r.MaxInhabited)
	if r.Spawn != nil {
		fmt.Fprintf(out, "Keeping chunks within %d blocks of spawn (%d, %d)\n", r.Spawn.Radius, r.Spawn.X, r.Spawn.Z)
	}
	if len(r.Keep) > 0 {
		var s []string
		for _, b := range r.Keep {
			s = append(s, b.String())
		}
		fmt.Fprintf(out, "Keeping chunks in boxes: %s\n", strings.Join(s, "  "))
	}

	verb := "Would prune"
	if r.Apply {
		verb = "Prune"
	}
	for _, d := range r.Dimensions {
		fmt.Fprintf(out, "\n%s (%s)\n", d.Dimension, d.Dir)
		if !d.Found {
			fmt.Fprintln(out, "  no region data")
			continue
		}
		fmt.Fprintf(out, "  Scanned:     %d regions, %d chunks\n", d.Regions, d.Chunks)
		if d.Unreadable > 0 || d.UnreadableRegions > 0 {
			fmt.Fprintf(out, "  Unreadable:  %d chunks, %d region files (kept)\n", d.Unreadable, d.UnreadableRegions)
		}
		fmt.Fprintf(out, "  %s: %d chunks (%s)\n", verb, d.Prune, formatSize(d.PruneBytes))
		if d.Protected > 0 {
			fmt.Fprintf(out, "  Protected:   %d chunks (%s) under the threshold but in a keep area\n", d.Protected, formatSize(d.ProtectedBytes))
		}
		if d.Prune > 0 {
			fmt.Fprintf(out, "  Region files: %d deleted, %d rewritten\n", d.RegionsDelete, d.RegionsRewrite)
		}
		if a := d.Applied; a != nil {
			fmt.Fprintf(out, "  Done: removed %d chunks; %d files rewritten, %d deleted (region/entities/poi), %d .mcc removed\n",
				a.ChunksRemoved, a.FilesRewritten, a.FilesDeleted, a.ExternalRemoved)
		}
	}

	if r.Apply && r.totalPrune() > 0 {
		fmt.Fprintf(out, "\nMap tiles for pruned areas are now stale. Re-render with:\n  minecraftctl map build now %s --force\n", r.World)
	}
}

func init() {
	WorldCmd.AddCommand(worldPruneCmd)
	f := worldPruneCmd.Flags()
	f.DurationVar(&pruneMaxInhabited, "max-inhabited", 5*time.Minute, "Prune chunks with less InhabitedTime than this")
	f.StringVar(&pruneDimension, "dimension", "overworld", "Dimension to prune (overworld, nether, end, all)")
	f.IntVar(&pruneKeepRadius, "keep-radius", 256, "Never prune chunks within this many blocks of world spawn (overworld; 0 disables)")
	f.StringArrayVar(&pruneKeep, "keep", nil, "Never prune chunks in this block box x1,z1,x2,z2 (repeatable)")
	f.BoolVar(&pruneApply, "apply", false, "Prune (default is a dry run)")
	f.BoolVar(&pruneSkipBackup, "skip-backup", false, "With --apply, don't take a restic backup first")
	f.BoolVar(&pruneJSON, "json", false, "Output JSON")
	worldPruneCmd.RegisterFlagCompletionFunc("dimension", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return append(append([]string{}, chunks.Dimensions...), "all"), cobra.ShellCompDirectiveNoFileComp
	})
}
