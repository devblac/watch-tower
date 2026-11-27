package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/devblac/watch-tower/internal/config"
	"github.com/devblac/watch-tower/internal/storage"
)

// defaultDBPath matches the documented default for global.db_path.
const defaultDBPath = "./watch_tower.db"

// resolveDBPath picks the database for read-only commands: an explicit --db
// wins; otherwise the config's global.db_path (or the default) is used.
// The config is returned when it was loaded, nil otherwise.
func resolveDBPath(dbFlag string) (string, *config.Config, error) {
	if dbFlag != "" {
		return dbFlag, nil, nil
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return "", nil, fmt.Errorf("load config (or pass --db): %w", err)
	}
	path := cfg.Global.DBPath
	if path == "" {
		path = defaultDBPath
	}
	return path, cfg, nil
}

// openExistingStore opens the ledger without creating it, so a typo in the
// path reports an error instead of showing an empty fresh database.
func openExistingStore(path string) (*storage.Store, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no database at %s (has `watch-tower run` been started?)", path)
		}
		return nil, fmt.Errorf("stat database: %w", err)
	}
	return storage.Open(path)
}
