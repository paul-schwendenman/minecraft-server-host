package maps

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestPlanPublication(t *testing.T) {
	root := t.TempDir()
	if _, err := PlanPublication(root, nil); err == nil {
		t.Fatal("accepted empty output")
	}
	if err := os.Mkdir(filepath.Join(root, "tiles"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("tiles/a", "abc")
	write("tiles/b", "123")
	initial, err := PlanPublication(root, nil)
	if err != nil || initial.UploadBytes != 6 || len(initial.Upload) != 2 {
		t.Fatalf("first plan %+v: %v", initial, err)
	}
	old := time.Unix(1234, 0)
	if err := os.Chtimes(filepath.Join(root, "tiles/a"), old, old); err != nil {
		t.Fatal(err)
	}
	write("tiles/b", "124")
	write("manifest.json", "{}")
	initial.SHA256["gone"] = "unused"
	next, err := PlanPublication(root, initial.SHA256)
	if err != nil || !slices.Equal(next.Upload, []string{"manifest.json", "tiles/b"}) || next.UploadBytes != 5 {
		t.Fatalf("delta %+v: %v", next, err)
	}
	same, err := PlanPublication(root, next.SHA256)
	if err != nil || len(same.Upload) != 0 || same.UploadBytes != 0 {
		t.Fatalf("unchanged %+v: %v", same, err)
	}
	if err := os.Symlink("tiles/a", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanPublication(root, nil); err == nil {
		t.Fatal("accepted symlink")
	}
}
