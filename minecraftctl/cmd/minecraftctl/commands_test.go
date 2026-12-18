package main

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/paul/minecraftctl/cmd/minecraftctl/root"
)

func TestWorldCmdExists(t *testing.T) {
	if WorldCmd == nil {
		t.Fatal("WorldCmd is nil")
	}
	if WorldCmd.Use != "world" {
		t.Errorf("WorldCmd.Use = %q, want world", WorldCmd.Use)
	}
	if WorldCmd.Short == "" {
		t.Error("WorldCmd should have Short description")
	}
}

func TestMapCmdExists(t *testing.T) {
	if MapCmd == nil {
		t.Fatal("MapCmd is nil")
	}
	if MapCmd.Use != "map" {
		t.Errorf("MapCmd.Use = %q, want map", MapCmd.Use)
	}
	if MapCmd.Short == "" {
		t.Error("MapCmd should have Short description")
	}
}

func TestRconCmdExists(t *testing.T) {
	if RconCmd == nil {
		t.Fatal("RconCmd is nil")
	}
	if RconCmd.Use != "rcon" {
		t.Errorf("RconCmd.Use = %q, want rcon", RconCmd.Use)
	}
	if RconCmd.Short == "" {
		t.Error("RconCmd should have Short description")
	}
}

func TestWorldSubcommands(t *testing.T) {
	subcommands := []string{
		"list", "info", "create", "register", "upgrade",
		"status", "start", "stop", "restart", "enable", "disable", "logs", "chunks", "prune",
		"backup",
	}

	for _, name := range subcommands {
		found := false
		for _, cmd := range WorldCmd.Commands() {
			if cmd.Use == name || cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("WorldCmd missing subcommand %q", name)
		}
	}
}

func TestWorldBackupSubcommands(t *testing.T) {
	// Find backup command first
	var backupCmd = worldBackupCmd
	if backupCmd == nil {
		t.Fatal("worldBackupCmd is nil")
	}

	subcommands := []string{"status", "start", "stop", "enable", "disable", "logs"}
	for _, name := range subcommands {
		found := false
		for _, cmd := range backupCmd.Commands() {
			if cmd.Use == name || cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("world backup missing subcommand %q", name)
		}
	}
}

func TestMapSubcommands(t *testing.T) {
	subcommands := []string{
		"build", "preview", "manifest", "index", "config",
		"backup",
	}

	for _, name := range subcommands {
		found := false
		for _, cmd := range MapCmd.Commands() {
			if cmd.Use == name || cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("MapCmd missing subcommand %q", name)
		}
	}
}

func TestMapBackupSubcommands(t *testing.T) {
	if mapBackupCmd == nil {
		t.Fatal("mapBackupCmd is nil")
	}

	subcommands := []string{"status", "start", "stop", "enable", "disable", "logs"}
	for _, name := range subcommands {
		found := false
		for _, cmd := range mapBackupCmd.Commands() {
			if cmd.Use == name || cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("map backup missing subcommand %q", name)
		}
	}
}

func TestMapBuildSubcommands(t *testing.T) {
	if mapBuildCmd == nil {
		t.Fatal("mapBuildCmd is nil")
	}

	subcommands := []string{"now", "status", "start", "stop", "enable", "disable", "logs"}
	for _, name := range subcommands {
		found := false
		for _, cmd := range mapBuildCmd.Commands() {
			if cmd.Use == name || cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("map build missing subcommand %q", name)
		}
	}
}

func TestRconSubcommands(t *testing.T) {
	subcommands := []string{"status", "send"}

	for _, name := range subcommands {
		found := false
		for _, cmd := range RconCmd.Commands() {
			if cmd.Use == name || cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("RconCmd missing subcommand %q", name)
		}
	}
}

func TestCommandsRegisteredWithRoot(t *testing.T) {
	rootCmd := root.GetRootCmd()

	// Check that main commands are registered
	expectedCommands := []string{"world", "map", "rcon", "jar", "status"}

	for _, name := range expectedCommands {
		found := false
		for _, cmd := range rootCmd.Commands() {
			if cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Root command missing subcommand %q", name)
		}
	}
}

func TestWorldCmdHasSubcommands(t *testing.T) {
	if len(WorldCmd.Commands()) == 0 {
		t.Error("WorldCmd should have subcommands")
	}
}

func TestMapCmdHasSubcommands(t *testing.T) {
	if len(MapCmd.Commands()) == 0 {
		t.Error("MapCmd should have subcommands")
	}
}

func TestRconCmdHasSubcommands(t *testing.T) {
	if len(RconCmd.Commands()) == 0 {
		t.Error("RconCmd should have subcommands")
	}
}

func TestStatusCmdServerNotRunning(t *testing.T) {
	// Grab a free port, then close it so nothing is listening there.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	var buf bytes.Buffer
	StatusCmd.SetOut(&buf)
	defer StatusCmd.SetOut(nil)

	statusHost, statusPort, statusTimeout = "127.0.0.1", port, time.Second
	statusJSON = false
	if err := StatusCmd.RunE(StatusCmd, nil); err != nil {
		t.Fatalf("StatusCmd returned error: %v", err)
	}

	if !strings.HasPrefix(buf.String(), "Server is not running.") {
		t.Errorf("unexpected output: %q", buf.String())
	}
}

func TestStatusCmdJSONServerNotRunning(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	var buf bytes.Buffer
	StatusCmd.SetOut(&buf)
	defer StatusCmd.SetOut(nil)

	statusHost, statusPort, statusTimeout, statusJSON = "127.0.0.1", port, time.Second, true
	defer func() { statusJSON = false }()
	if err := StatusCmd.RunE(StatusCmd, nil); err != nil {
		t.Fatalf("StatusCmd returned error: %v", err)
	}

	var got struct {
		Instance struct {
			State string `json:"state"`
		} `json:"instance"`
		Details json.RawMessage `json:"details"`
		Error   string          `json:"error"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	if got.Instance.State != "stopped" || string(got.Details) != "null" || got.Error == "" {
		t.Errorf("unexpected report: %s", buf.String())
	}
}
