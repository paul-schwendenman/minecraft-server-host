package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paul/minecraftctl/pkg/chunks/chunkstest"
)

func runWorldChunks(t *testing.T, args []string, dimension string, asJSON bool) (string, error) {
	t.Helper()
	var out bytes.Buffer
	worldChunksCmd.SetOut(&out)
	chunksDimension, chunksJSON = dimension, asJSON
	t.Cleanup(func() {
		worldChunksCmd.SetOut(nil)
		chunksDimension, chunksJSON = "", false
	})
	err := worldChunksCmd.RunE(worldChunksCmd, args)
	return out.String(), err
}

func TestWorldChunks(t *testing.T) {
	worldsDir := t.TempDir()
	setupWorldTestConfig(t, worldsDir)
	save := filepath.Join(worldsDir, "alpha", "world")
	chunkstest.WriteRegion(t, filepath.Join(save, "dimensions/minecraft/overworld/region"), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0},
		chunkstest.Chunk{X: 1, Z: 0, InhabitedTicks: 20 * 60 * 60 * 3},
	)
	chunkstest.WriteRegion(t, filepath.Join(save, "DIM-1/region"), 0, 0,
		chunkstest.Chunk{X: 0, Z: 0, Payload: []byte("junk")},
	)

	t.Run("table", func(t *testing.T) {
		out, err := runWorldChunks(t, []string{"alpha"}, "", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"overworld", "Chunks: 2", "2h-10h", "50.0%", "Unreadable: 1 chunks", "end", "no region data"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("json one dimension", func(t *testing.T) {
		out, err := runWorldChunks(t, []string{"alpha"}, "overworld", true)
		if err != nil {
			t.Fatal(err)
		}
		var r chunksReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("bad json: %v\n%s", err, out)
		}
		if len(r.Dimensions) != 1 || r.Dimensions[0].Chunks != 2 || len(r.Dimensions[0].Buckets) != 7 {
			t.Errorf("unexpected report: %+v", r.Dimensions[0])
		}
	})

	t.Run("errors", func(t *testing.T) {
		if _, err := runWorldChunks(t, []string{"alpha"}, "moon", false); err == nil {
			t.Error("unknown dimension should error")
		}
		if _, err := runWorldChunks(t, []string{"missing"}, "", false); err == nil {
			t.Error("missing world should error")
		}
	})
}
