package maps

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// PublishPlan describes one complete output directory. Persist the inventory
// only after publishing succeeds. Missing paths never authorize deletion.
type PublishPlan struct {
	SHA256      map[string]string `json:"sha256"`
	Upload      []string          `json:"upload"`
	UploadBytes int64             `json:"upload_bytes"`
}

func PlanPublication(root string, previous map[string]string) (PublishPlan, error) {
	plan := PublishPlan{SHA256: make(map[string]string), Upload: []string{}}
	err := filepath.WalkDir(filepath.Clean(root), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("refusing non-regular file %s", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if key == "." || !utf8.ValidString(key) {
			return fmt.Errorf("invalid output path %q", path)
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		hash := sha256.New()
		n, err := io.Copy(hash, file)
		if err != nil {
			return fmt.Errorf("hash %s: %w", key, err)
		}
		digest := hex.EncodeToString(hash.Sum(nil))
		plan.SHA256[key] = digest
		if previous[key] != digest {
			plan.Upload = append(plan.Upload, key)
			plan.UploadBytes += n
		}
		return nil
	})
	if err != nil {
		return PublishPlan{}, err
	}
	if len(plan.SHA256) == 0 {
		return PublishPlan{}, fmt.Errorf("no output files in %s", root)
	}
	return plan, nil
}
