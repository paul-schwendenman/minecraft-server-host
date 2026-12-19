package chunks

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Dimensions lists the vanilla dimensions in display order, by the names the
// CLI accepts.
var Dimensions = []string{"overworld", "nether", "end"}

// dimensionNames maps a dimension name (or its legacy numeric id) to its folder
// name in the namespaced world layout (world/dimensions/minecraft/<name>).
var dimensionNames = map[string]string{
	"overworld": "overworld",
	"0":         "overworld",
	"nether":    "the_nether",
	"-1":        "the_nether",
	"end":       "the_end",
	"1":         "the_end",
}

// KnownDimension reports whether dimension is a recognised dimension name or id.
func KnownDimension(dimension string) bool {
	_, ok := dimensionNames[dimension]
	return ok
}

// legacyDimensionDir returns the pre-migration dimension folder inside a world.
func legacyDimensionDir(worldDir, dimension string) string {
	switch dimension {
	case "nether", "-1":
		return filepath.Join(worldDir, "DIM-1")
	case "end", "1":
		return filepath.Join(worldDir, "DIM1")
	}
	return worldDir
}

// DimensionDir returns the root directory of a dimension: the directory that
// holds its region/, entities/ and poi/ folders. Newer Minecraft versions store
// dimensions under world/dimensions/minecraft/<name>/ and older ones use the
// world dir itself, world/DIM-1 and world/DIM1; the namespaced layout wins when
// both have a region directory. ok is false when neither has a region
// directory, in which case the returned path is the legacy location.
func DimensionDir(worldDir, dimension string) (path string, ok bool) {
	if name, known := dimensionNames[dimension]; known {
		p := filepath.Join(worldDir, "dimensions", "minecraft", name)
		if isDir(filepath.Join(p, "region")) {
			return p, true
		}
	}

	p := legacyDimensionDir(worldDir, dimension)
	return p, isDir(filepath.Join(p, "region"))
}

// RegionDir returns the region directory for a dimension; see DimensionDir.
func RegionDir(worldDir, dimension string) (path string, ok bool) {
	root, ok := DimensionDir(worldDir, dimension)
	return filepath.Join(root, "region"), ok
}

// CheckRegionDir returns nil if the dimension has a region directory, an error
// matching fs.ErrNotExist if it has none, and any other error if that couldn't
// be determined (permissions, I/O), which RegionDir reports as not found.
func CheckRegionDir(worldDir, dimension string) error {
	var paths []string
	if name, known := dimensionNames[dimension]; known {
		paths = append(paths, filepath.Join(worldDir, "dimensions", "minecraft", name, "region"))
	}
	paths = append(paths, filepath.Join(legacyDimensionDir(worldDir, dimension), "region"))
	for _, p := range paths {
		info, err := os.Stat(p)
		switch {
		case err == nil && info.IsDir():
			return nil
		case err == nil:
			return fmt.Errorf("%s is not a directory", p)
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("can't read dimension %s: %w", dimension, err)
		}
	}
	return fmt.Errorf("dimension %s has no region data: %w", dimension, fs.ErrNotExist)
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
