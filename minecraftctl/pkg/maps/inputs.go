package maps

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/paul/minecraftctl/pkg/nbt"
)

// InputHash fingerprints a restored world, including region names so deletions
// and moves invalidate the build. LastPlayed advances even on an idle boot.
func InputHash(root string) (string, error) {
	world := filepath.Join(root, "world")
	level, err := nbt.ReadLevelDat(filepath.Join(world, "level.dat"))
	if err != nil {
		return "", err
	}
	level.LastPlayed = 0
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(level); err != nil {
		return "", err
	}
	add := func(path string) error {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		content := sha256.New()
		if _, err = io.Copy(content, f); err != nil {
			return err
		}
		fmt.Fprintf(hash, "%q:%x\n", filepath.ToSlash(relative), content.Sum(nil))
		return nil
	}
	if err := add(filepath.Join(root, "map-config.yml")); err != nil {
		return "", err
	}
	err = filepath.WalkDir(world, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("unexpected symlink in restored world: %s", path)
		}
		if entry.IsDir() {
			return nil
		}
		switch filepath.Ext(path) {
		case ".mca", ".mcr", ".mcc":
			if !entry.Type().IsRegular() {
				return fmt.Errorf("invalid region file: %s", path)
			}
			return add(path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
