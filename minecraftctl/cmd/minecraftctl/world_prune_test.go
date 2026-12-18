package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nbtlib "github.com/Tnze/go-mc/nbt"
	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/chunks/chunkstest"
	"github.com/paul/minecraftctl/pkg/nbt"
	"github.com/paul/minecraftctl/pkg/worlds"
)

type pruneFlags struct {
	maxInhabited time.Duration
	dimension    string
	keepRadius   int
	keep         []string
	apply        bool
	skipBackup   bool
	json         bool
}

func defaultPruneFlags() pruneFlags {
	return pruneFlags{maxInhabited: 5 * time.Minute, dimension: "overworld", keepRadius: 256}
}

func runPruneCmd(t *testing.T, world string, f pruneFlags) (string, error) {
	t.Helper()
	return runPruneCmdStderr(t, world, f, &bytes.Buffer{})
}

func runPruneCmdStderr(t *testing.T, world string, f pruneFlags, stderr *bytes.Buffer) (string, error) {
	t.Helper()
	var out bytes.Buffer
	worldPruneCmd.SetOut(&out)
	worldPruneCmd.SetErr(stderr)
	pruneMaxInhabited, pruneDimension, pruneKeepRadius, pruneKeep = f.maxInhabited, f.dimension, f.keepRadius, f.keep
	pruneApply, pruneSkipBackup, pruneJSON = f.apply, f.skipBackup, f.json
	t.Cleanup(func() {
		worldPruneCmd.SetOut(nil)
		worldPruneCmd.SetErr(nil)
		d := defaultPruneFlags()
		pruneMaxInhabited, pruneDimension, pruneKeepRadius, pruneKeep = d.maxInhabited, d.dimension, d.keepRadius, d.keep
		pruneApply, pruneSkipBackup, pruneJSON = false, false, false
	})
	err := worldPruneCmd.RunE(worldPruneCmd, []string{world})
	return out.String(), err
}

// stubSystemctl puts a fake systemctl first on PATH that runs the shell
// script body, e.g. "echo inactive".
func stubSystemctl(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

const sessionLockHelperEnv = "PRUNE_SESSION_LOCK_HELPER_DIR"

// TestSessionLockHelperProcess is not a real test: holdSessionLockInChild runs
// the test binary with this test selected so session.lock is held by another
// process (fcntl locks never conflict within one process). It prints "locked"
// or "error: ..." and holds the lock until stdin closes.
func TestSessionLockHelperProcess(t *testing.T) {
	dir := os.Getenv(sessionLockHelperEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	release, err := worlds.AcquireSessionLock(dir)
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(0)
	}
	fmt.Println("locked")
	io.Copy(io.Discard, os.Stdin)
	release()
	os.Exit(0)
}

// holdSessionLockInChild starts a child process that tries to lock dir's
// session.lock and returns its status line; the child releases and exits at
// test cleanup.
func holdSessionLockInChild(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionLockHelperProcess$")
	cmd.Env = append(os.Environ(), sessionLockHelperEnv+"="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	return strings.TrimSpace(line)
}

// stubPruneBackup replaces the backup step and records calls.
func stubPruneBackup(t *testing.T, err error) *[]string {
	t.Helper()
	var calls []string
	orig := pruneBackup
	pruneBackup = func(world string) error {
		calls = append(calls, world)
		return err
	}
	t.Cleanup(func() { pruneBackup = orig })
	return &calls
}

func writeLevelDat(t *testing.T, saveDir string, x, z int32) {
	t.Helper()
	data, err := nbtlib.Marshal(nbt.LevelData{Data: nbt.LevelInfo{
		LevelName: "world",
		Spawn:     nbt.SpawnInfo{Pos: []int32{x, 70, z}, Dimension: "minecraft:overworld"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(data)
	zw.Close()
	if err := os.WriteFile(filepath.Join(saveDir, "level.dat"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setupPruneWorld creates world "alpha" with spawn at 8,8 and an overworld
// region holding: 0,0 (near spawn, unvisited), 20,20 (unvisited, far),
// 21,20 (visited 1h), 22,20 (corrupt). Entities hold 20,20 too.
func setupPruneWorld(t *testing.T) (save string) {
	t.Helper()
	worldsDir := t.TempDir()
	setupWorldTestConfig(t, worldsDir)
	save = filepath.Join(worldsDir, "alpha", "world")
	dim := filepath.Join(save, "dimensions/minecraft/overworld")
	chunkstest.WriteRegion(t, filepath.Join(dim, "region"), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0},
		chunkstest.Chunk{X: 20, Z: 20},
		chunkstest.Chunk{X: 21, Z: 20, InhabitedTicks: 20 * 3600},
		chunkstest.Chunk{X: 22, Z: 20, Payload: []byte("junk")},
	)
	chunkstest.WriteRegion(t, filepath.Join(dim, "entities"), 0, 0, chunkstest.Chunk{X: 20, Z: 20})
	writeLevelDat(t, save, 8, 8)
	// Real saves have one; --apply would otherwise create it
	if err := os.WriteFile(filepath.Join(save, "session.lock"), []byte("\u2603"), 0o644); err != nil {
		t.Fatal(err)
	}
	return save
}

// snapshotFiles returns every file's contents under dir.
func snapshotFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		m[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func assertUnchanged(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	after := snapshotFiles(t, dir)
	if len(after) != len(before) {
		t.Errorf("file count changed: %d -> %d", len(before), len(after))
	}
	for p, b := range before {
		if after[p] != b {
			t.Errorf("%s changed", p)
		}
	}
}

func TestWorldPruneDryRun(t *testing.T) {
	save := setupPruneWorld(t)
	calls := stubPruneBackup(t, nil)
	before := snapshotFiles(t, save)

	out, err := runPruneCmd(t, "alpha", defaultPruneFlags())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Dry run", "under 5m0s", "within 256 blocks of spawn (8, 8)",
		"Scanned:     1 regions, 3 chunks", "Unreadable:  1 chunks", "Would prune: 1 chunks",
		"Protected:   1 chunks", "Region files: 0 deleted, 1 rewritten",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "map build") {
		t.Error("dry run should not suggest a map build")
	}
	assertUnchanged(t, save, before)
	if len(*calls) != 0 {
		t.Error("dry run should not back up")
	}
}

func TestWorldPruneJSON(t *testing.T) {
	setupPruneWorld(t)
	f := defaultPruneFlags()
	f.json, f.keepRadius, f.dimension = true, 0, "all"
	f.keep = []string{"320,320,320,320"} // protects chunk 20,20
	out, err := runPruneCmd(t, "alpha", f)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Apply             bool               `json:"apply"`
		MaxInhabitedTicks int64              `json:"max_inhabited_ticks"`
		Spawn             *chunks.KeepRadius `json:"spawn_keep"`
		Keep              []chunks.BlockBox  `json:"keep"`
		Dimensions        []struct {
			Dimension   string `json:"dimension"`
			Found       bool   `json:"found"`
			Prune       int    `json:"prune"`
			Protected   int    `json:"protected"`
			RegionPlans []struct {
				File        string `json:"file"`
				PruneChunks int    `json:"prune_chunks"`
			} `json:"region_plans"`
		} `json:"dimensions"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out)
	}
	if r.Apply || r.MaxInhabitedTicks != 6000 || r.Spawn != nil || len(r.Keep) != 1 || len(r.Dimensions) != 3 {
		t.Fatalf("unexpected report: %s", out)
	}
	ow := r.Dimensions[0]
	if ow.Dimension != "overworld" || ow.Prune != 1 || ow.Protected != 1 || len(ow.RegionPlans) != 1 || ow.RegionPlans[0].File != "r.0.0.mca" {
		t.Errorf("overworld: %+v", ow)
	}
	if r.Dimensions[1].Found {
		t.Errorf("nether should not be found: %+v", r.Dimensions[1])
	}
}

func TestWorldPruneApply(t *testing.T) {
	save := setupPruneWorld(t)
	stubSystemctl(t, "echo inactive")
	calls := stubPruneBackup(t, nil)
	f := defaultPruneFlags()
	f.apply = true

	out, err := runPruneCmd(t, "alpha", f)
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0] != "alpha" {
		t.Errorf("backup calls = %v", *calls)
	}
	for _, want := range []string{"Prune: 1 chunks", "Done: removed 1 chunks; 1 files rewritten, 1 deleted", "map build now alpha --force"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	dim := filepath.Join(save, "dimensions/minecraft/overworld")
	region := chunks.Region{Path: filepath.Join(dim, "region", "r.0.0.mca")}
	var got []int32
	errs, err := chunks.ScanRegion(region, func(c chunks.Chunk) { got = append(got, c.X) })
	if err != nil || len(errs) != 1 || len(got) != 2 {
		t.Errorf("after apply: chunks %v errs %v err %v", got, errs, err)
	}
	if _, err := os.Stat(filepath.Join(dim, "entities", "r.0.0.mca")); !os.IsNotExist(err) {
		t.Error("entities file should be deleted (its only chunk was pruned)")
	}
}

func TestWorldPruneApplyRefusals(t *testing.T) {
	tests := []struct {
		name       string
		systemctl  string // fake systemctl script body
		lockHeld   bool   // another process holds session.lock
		backupErr  error
		skipBackup bool
		wantErr    string
		wantBackup int
	}{
		{name: "service active", systemctl: "echo active", wantErr: "is running; stop it first"},
		{name: "service activating", systemctl: "echo activating", wantErr: "minecraft@alpha.service is activating, not stopped"},
		{name: "service deactivating", systemctl: "echo deactivating", wantErr: "minecraft@alpha.service is deactivating, not stopped"},
		{name: "service reloading", systemctl: "echo reloading", wantErr: "is reloading, not stopped"},
		{name: "systemctl fails", systemctl: "echo 'Failed to connect to bus' >&2; exit 1", wantErr: "can't tell whether minecraft@alpha.service is stopped"},
		{name: "systemctl no output", systemctl: "exit 0", wantErr: "can't tell whether minecraft@alpha.service is stopped"},
		{name: "session.lock held", systemctl: "echo inactive", lockHeld: true, wantErr: "session.lock is locked"},
		{name: "backup fails", systemctl: "echo inactive", backupErr: errors.New("boom"), wantErr: "backup failed, nothing pruned", wantBackup: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			save := setupPruneWorld(t)
			stubSystemctl(t, tt.systemctl)
			if tt.lockHeld {
				if status := holdSessionLockInChild(t, save); status != "locked" {
					t.Fatalf("helper: %s", status)
				}
			}
			calls := stubPruneBackup(t, tt.backupErr)
			before := snapshotFiles(t, save)
			f := defaultPruneFlags()
			f.apply = true
			_, err := runPruneCmd(t, "alpha", f)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if len(*calls) != tt.wantBackup {
				t.Errorf("backup calls = %d, want %d", len(*calls), tt.wantBackup)
			}
			assertUnchanged(t, save, before)
		})
	}
}

func TestWorldPruneApplyWithoutSystemctl(t *testing.T) {
	setupPruneWorld(t)
	t.Setenv("PATH", t.TempDir()) // no systemctl at all
	stubPruneBackup(t, nil)
	var stderr bytes.Buffer
	f := defaultPruneFlags()
	f.apply = true
	out, err := runPruneCmdStderr(t, "alpha", f, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Done: removed 1 chunks") {
		t.Errorf("should prune on session.lock alone:\n%s", out)
	}
	if !strings.Contains(stderr.String(), "systemctl not found") {
		t.Errorf("stderr missing note: %q", stderr.String())
	}
}

func TestWorldPruneReleasesSessionLock(t *testing.T) {
	save := setupPruneWorld(t)
	stubSystemctl(t, "echo inactive")
	stubPruneBackup(t, nil)
	f := defaultPruneFlags()
	f.apply = true
	if _, err := runPruneCmd(t, "alpha", f); err != nil {
		t.Fatal(err)
	}
	if status := holdSessionLockInChild(t, save); status != "locked" {
		t.Errorf("session.lock still held after prune: %s", status)
	}
}

func TestWorldPruneNumericDimensionKeepsSpawn(t *testing.T) {
	setupPruneWorld(t)
	f := defaultPruneFlags()
	f.dimension = "0"
	out, err := runPruneCmd(t, "alpha", f)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"within 256 blocks of spawn", "overworld (", "Would prune: 1 chunks", "Protected:   1 chunks"} {
		if !strings.Contains(out, want) {
			t.Errorf("--dimension 0 output missing %q:\n%s", want, out)
		}
	}
}

func TestWorldPruneSkipBackup(t *testing.T) {
	setupPruneWorld(t)
	stubSystemctl(t, "echo inactive")
	calls := stubPruneBackup(t, errors.New("should not run"))
	f := defaultPruneFlags()
	f.apply, f.skipBackup = true, true
	if _, err := runPruneCmd(t, "alpha", f); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Error("--skip-backup should not back up")
	}
}

func TestWorldPruneErrors(t *testing.T) {
	save := setupPruneWorld(t)
	tests := []struct {
		name string
		mod  func(*pruneFlags)
		want string
	}{
		{"zero max", func(f *pruneFlags) { f.maxInhabited = 0 }, "must be positive"},
		{"sub-tick max", func(f *pruneFlags) { f.maxInhabited = time.Millisecond }, "under one tick"},
		{"bad dimension", func(f *pruneFlags) { f.dimension = "moon" }, "unknown dimension"},
		{"bad keep", func(f *pruneFlags) { f.keep = []string{"1,2,3"} }, "--keep"},
		{"negative radius", func(f *pruneFlags) { f.keepRadius = -1 }, "must not be negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := defaultPruneFlags()
			tt.mod(&f)
			if _, err := runPruneCmd(t, "alpha", f); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}

	t.Run("no level.dat", func(t *testing.T) {
		if err := os.Remove(filepath.Join(save, "level.dat")); err != nil {
			t.Fatal(err)
		}
		_, err := runPruneCmd(t, "alpha", defaultPruneFlags())
		if err == nil || !strings.Contains(err.Error(), "--keep-radius 0") {
			t.Errorf("err = %v", err)
		}
		f := defaultPruneFlags()
		f.keepRadius = 0
		if _, err := runPruneCmd(t, "alpha", f); err != nil {
			t.Errorf("--keep-radius 0 should not need level.dat: %v", err)
		}
		f = defaultPruneFlags()
		f.dimension = "nether"
		if _, err := runPruneCmd(t, "alpha", f); err != nil {
			t.Errorf("nether should not need level.dat: %v", err)
		}
	})
}
