package repository

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LocalCatalog snapshots a local index for explicit offline queries. Local
// repositories are unsigned; callers must enforce the local repository policy.
func (c Client) LocalCatalog(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := c.initCache(); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(path))
	cached := filepath.Join(c.CacheDir, fmt.Sprintf("local-%x.json", key))
	source := path
	if c.Offline {
		source = cached
	} else if info, err := os.Stat(source); err == nil && info.IsDir() {
		source = filepath.Join(source, "index.json")
	}
	data, err := readLimited(source, MaxCatalog)
	if err != nil {
		return nil, fmt.Errorf("local catalog (run adpm repo refresh to populate cache): %w", err)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("invalid catalog JSON")
	}
	if !c.Offline {
		if err := atomicWrite(cached, data); err != nil {
			return nil, err
		}
	}
	return data, nil
}
