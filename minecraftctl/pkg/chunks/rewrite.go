package chunks

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// RegionSubdirs are the per-dimension folders holding region-format files
// keyed by the same r.<x>.<z>.mca names; pruning keeps them consistent.
var RegionSubdirs = []string{"region", "entities", "poi"}

// RewriteResult is what PruneRegionFile did to one file.
type RewriteResult struct {
	Path    string
	Removed int
	Kept    int
	// Deleted is set when no chunk remained and the file was removed.
	Deleted bool
	// Rewritten is set when the file was replaced with a compacted copy.
	Rewritten bool
	// ExternalRemoved counts .mcc files deleted for removed chunks.
	ExternalRemoved int
}

// PruneRegionFile removes the chunks in the given header slots from a region
// file. Kept chunks are copied byte-for-byte (their raw sectors) into a
// compacted file with their header timestamps preserved; the new file replaces
// the old one atomically and keeps its mode and owner. When no chunk remains
// the file is deleted. .mcc files of removed chunks are deleted afterwards.
// Slots in remove that are empty in this file are ignored, so the same set can
// be applied to the region, entities and poi files of a region.
func PruneRegionFile(path string, remove map[int]bool) (RewriteResult, error) {
	res := RewriteResult{Path: path}
	rx, rz, ok := ParseRegionName(filepath.Base(path))
	if !ok {
		return res, fmt.Errorf("%s: not a region file name", path)
	}
	region := Region{Path: path, X: rx, Z: rz}

	f, err := os.Open(path)
	if err != nil {
		return res, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return res, err
	}

	header := make([]byte, HeaderSize)
	n, err := f.ReadAt(header, 0)
	if n == 0 && (err == nil || errors.Is(err, io.EOF)) {
		return res, nil // empty file: no chunks
	}
	if n < HeaderSize {
		return res, fmt.Errorf("%s: read region header: %w", path, io.ErrUnexpectedEOF)
	}

	var keep, drop []int
	for i := 0; i < ChunksPerRegion; i++ {
		loc := binary.BigEndian.Uint32(header[i*4:])
		if loc == 0 {
			continue
		}
		if remove[i] {
			drop = append(drop, i)
			continue
		}
		if loc>>8 < 2 {
			return res, fmt.Errorf("%s: slot %d points into the header; leaving file unchanged", path, i)
		}
		keep = append(keep, i)
	}
	res.Removed, res.Kept = len(drop), len(keep)
	if len(drop) == 0 {
		return res, nil
	}

	if len(keep) == 0 {
		f.Close()
		if err := os.Remove(path); err != nil {
			return res, err
		}
		res.Deleted = true
	} else {
		if err := writeCompacted(f, st, header, keep); err != nil {
			return res, fmt.Errorf("%s: %w", path, err)
		}
		res.Rewritten = true
	}

	for _, i := range drop {
		x, z := region.ChunkCoords(i)
		err := os.Remove(region.ExternalChunkPath(x, z))
		switch {
		case err == nil:
			res.ExternalRemoved++
		case !errors.Is(err, os.ErrNotExist):
			return res, err
		}
	}
	return res, nil
}

// writeCompacted writes the kept slots of src into a temp file next to it and
// renames it over src.
func writeCompacted(src *os.File, st os.FileInfo, header []byte, keep []int) (err error) {
	path := src.Name()
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".prune-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()

	out := make([]byte, HeaderSize)
	next := uint32(2)
	for _, i := range keep {
		loc := binary.BigEndian.Uint32(header[i*4:])
		offset, sectors := loc>>8, loc&0xff
		buf := make([]byte, int(sectors)*SectorSize)
		// A short read at EOF (chunk truncated by the file's end) is copied
		// as-is: the missing tail stays zero, which reads the same.
		if _, err := src.ReadAt(buf, int64(offset)*SectorSize); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read slot %d: %w", i, err)
		}
		if _, err := tmp.WriteAt(buf, int64(next)*SectorSize); err != nil {
			return err
		}
		binary.BigEndian.PutUint32(out[i*4:], next<<8|sectors)
		copy(out[SectorSize+i*4:SectorSize+i*4+4], header[SectorSize+i*4:])
		next += sectors
	}
	if _, err := tmp.WriteAt(out, 0); err != nil {
		return err
	}

	if err := tmp.Chmod(st.Mode().Perm()); err != nil {
		return err
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		if err := tmp.Chown(int(sys.Uid), int(sys.Gid)); err != nil {
			// Only root can give a file away; a non-root user rewriting a
			// file it can write but doesn't own ends up owning the copy.
			if !(errors.Is(err, syscall.EPERM) && os.Geteuid() != 0) {
				return err
			}
		}
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir fsyncs a directory so a rename in it is durable (best effort).
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// ApplyResult summarises ApplyPlan.
type ApplyResult struct {
	// ChunksRemoved counts chunks removed from region/ files.
	ChunksRemoved  int `json:"chunks_removed"`
	FilesRewritten int `json:"files_rewritten"`
	FilesDeleted   int `json:"files_deleted"`
	// ExternalRemoved counts .mcc files deleted.
	ExternalRemoved int `json:"external_removed"`
}

func (a *ApplyResult) add(r RewriteResult, subdir string) {
	if subdir == "region" {
		a.ChunksRemoved += r.Removed
	}
	if r.Rewritten {
		a.FilesRewritten++
	}
	if r.Deleted {
		a.FilesDeleted++
	}
	a.ExternalRemoved += r.ExternalRemoved
}

// ApplyPlan prunes every region file in the plan, applying the same chunk
// slots to the same-named files in entities/ and poi/ when they exist. It
// stops at the first error; files already processed stay pruned.
func ApplyPlan(d *DimensionPlan) (ApplyResult, error) {
	var res ApplyResult
	for _, p := range d.RegionPlans {
		remove := p.PruneIndexes()
		for _, sub := range RegionSubdirs {
			path := filepath.Join(d.Dir, sub, p.File)
			if sub == "region" && p.Region.Path != "" {
				path = p.Region.Path
			} else if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				continue
			}
			r, err := PruneRegionFile(path, remove)
			res.add(r, sub)
			if err != nil {
				return res, err
			}
		}
	}
	return res, nil
}
