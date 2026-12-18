package maps

import "github.com/paul/minecraftctl/pkg/chunks"

// findRegionDir returns the region directory for a dimension. The layout
// rules (namespaced dimensions/minecraft/<name> vs legacy region, DIM-1, DIM1)
// live in pkg/chunks; see chunks.DimensionDir.
func findRegionDir(worldDir, dimension string) (path string, ok bool) {
	return chunks.RegionDir(worldDir, dimension)
}
