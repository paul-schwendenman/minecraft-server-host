package maps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInputHash(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/default")); err != nil {
		t.Fatal(err)
	}
	put := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	digest := func() string {
		t.Helper()
		s, err := InputHash(root)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if _, err := InputHash(root); err == nil {
		t.Fatal("accepted missing config")
	}
	put("map-config.yml", "maps: []")
	initial := digest()
	put("world/session.lock", "activity")
	if digest() != initial {
		t.Fatal("irrelevant state changed hash")
	}
	put("world/r.0.0.mca", "abc")
	first := digest()
	put("world/r.0.0.mca", "xyz")
	if first == initial || digest() == first {
		t.Fatal("missed region change")
	}
	if err := os.Remove(filepath.Join(root, "world/r.0.0.mca")); err != nil {
		t.Fatal(err)
	}
	if digest() != initial {
		t.Fatal("deletion failed to restore original hash")
	}
	put("map-config.yml", "maps: [{}]")
	if digest() == initial {
		t.Fatal("missed config change")
	}
}
