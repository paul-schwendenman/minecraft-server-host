package maps

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"

	"github.com/paul/minecraftctl/pkg/config"
)

// regionFileRe matches region file names, r.X.Z.mca, where X and Z are region
// coordinates
var regionFileRe = regexp.MustCompile(`^r\.(-?\d+)\.(-?\d+)\.mca$`)

// regionBounds is a block area [x1, x2) × [z1, z2), as areaBounds returns it
type regionBounds struct {
	x1, z1, x2, z2 int
}

// overlaps reports whether region (rx, rz), which covers 512×512 blocks,
// shares any block with the area
func (b regionBounds) overlaps(rx, rz int) bool {
	bx, bz := rx*regionSize, rz*regionSize
	return bx < b.x2 && bx+regionSize > b.x1 && bz < b.z2 && bz+regionSize > b.z1
}

// mapRegionBounds returns the block area a map draws, from its crop, or nil
// when the map isn't cropped and draws the whole dimension. Ranges always lie
// inside that area, so they need no check of their own.
func mapRegionBounds(mapDef config.MapDefinition) (*regionBounds, error) {
	if mapDef.Crop == nil {
		return nil, nil
	}
	x1, z1, x2, z2, err := areaBounds(mapDef.Crop.Center, mapDef.Crop.Radius)
	if err != nil {
		return nil, err
	}
	return &regionBounds{x1, z1, x2, z2}, nil
}

// regionChanges looks at the region files in regionDir that overlap bounds
// (every region file when bounds is nil). It returns the newest one's mtime in
// Unix seconds and how many were modified at or after since (the
// stored render time is whole seconds, so a same-second save counts as changed). Other files, such as
// .mcc chunk files, are ignored. A missing directory has no region files.
func regionChanges(regionDir string, bounds *regionBounds, since int64) (newest int64, changed int, err error) {
	entries, err := os.ReadDir(regionDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("failed to read region directory: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := regionFileRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		rx, errX := strconv.Atoi(m[1])
		rz, errZ := strconv.Atoi(m[2])
		if errX != nil || errZ != nil {
			continue
		}
		if bounds != nil && !bounds.overlaps(rx, rz) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			// Removed since the directory was read
			continue
		}
		mtime := info.ModTime().Unix()
		if mtime > newest {
			newest = mtime
		}
		if mtime >= since {
			changed++
		}
	}
	return newest, changed, nil
}
