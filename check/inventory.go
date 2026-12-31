package check

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aetaric/checkrr/hidden"
	"github.com/aetaric/checkrr/progress"
	log "github.com/sirupsen/logrus"
)

type InventoryItem struct {
	Path       string
	Root       string
	Size       int64
	Known      bool
	StoredHash string
}

type InventoryResult struct {
	Items      []InventoryItem
	TotalFiles int64
	TotalBytes int64
	KnownFiles int64
	NewFiles   int64
	NewBytes   int64
	RootStats  []progress.RootProgress
	WalkErrors map[string]error
}

func (c *Checkrr) inventoryRoots(ctx context.Context, runID string, roots []string) (InventoryResult, error) {
	res := InventoryResult{
		Items:      make([]InventoryItem, 0, 256),
		RootStats:  make([]progress.RootProgress, 0, len(roots)),
		WalkErrors: make(map[string]error),
	}
	rootIdx := make(map[string]int, len(roots))
	for i, r := range roots {
		res.RootStats = append(res.RootStats, progress.RootProgress{Path: r})
		rootIdx[r] = i
	}

	var dirsWalked int64
	lastUpdate := time.Now()
	const updateEveryFiles = 250
	const updateInterval = 100 * time.Millisecond

	for _, root := range roots {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if c.Logger != nil {
			c.Logger.WithFields(log.Fields{"startup": true}).Debugf("Inventory path: %v", root)
		}

		walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if errors.Is(err, fs.ErrPermission) && d != nil {
					c.reportPermissionProblem(runID, path, root, err, 0, true)
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if c.Logger != nil {
					c.Logger.Warn(c.localize("CheckWalkDirError", map[string]any{"Path": path}, "Error walking "+path))
				}
				return err
			}

			if d.IsDir() {
				dirsWalked++
				if time.Since(lastUpdate) >= updateInterval {
					c.emitInventoryProgress(res.TotalFiles, res.TotalBytes, dirsWalked, root, path)
					lastUpdate = time.Now()
				}
				return nil
			}

			if c.shouldIgnorePath(path) {
				if c.Logger != nil {
					c.Logger.WithFields(log.Fields{"Ignored": true}).Debugf("\"%s\"", path)
				}
				return nil
			}

			var size int64
			if info, err := d.Info(); err == nil {
				size = info.Size()
			}

			res.Items = append(res.Items, InventoryItem{
				Path: path,
				Root: root,
				Size: size,
			})
			res.TotalFiles++
			res.TotalBytes += size
			if idx, ok := rootIdx[root]; ok {
				res.RootStats[idx].Total++
				res.RootStats[idx].Bytes += size
			}

			if res.TotalFiles%updateEveryFiles == 0 || time.Since(lastUpdate) >= updateInterval {
				c.emitInventoryProgress(res.TotalFiles, res.TotalBytes, dirsWalked, root, filepath.Dir(path))
				lastUpdate = time.Now()
			}
			return nil
		})
		if walkErr != nil {
			if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
				return res, walkErr
			}
			res.WalkErrors[root] = walkErr
			if c.Logger != nil {
				c.Logger.WithFields(log.Fields{"path": root}).Error(
					c.localize("CheckGenericError", map[string]any{"Error": walkErr.Error()}, walkErr.Error()),
				)
			}
		}
	}

	c.emitInventoryProgress(res.TotalFiles, res.TotalBytes, dirsWalked, "", "")

	// Batch lookup known hashes in SQLite (500 paths per query).
	if c.Store != nil && len(res.Items) > 0 {
		paths := make([]string, len(res.Items))
		for i, item := range res.Items {
			paths[i] = item.Path
		}
		knownHashes, err := c.Store.KnownHashesBatch(paths)
		if err != nil {
			return res, err
		}
		for i := range res.Items {
			if h, ok := knownHashes[res.Items[i].Path]; ok {
				res.Items[i].Known = true
				res.Items[i].StoredHash = h
				res.KnownFiles++
			} else {
				res.NewFiles++
				res.NewBytes += res.Items[i].Size
			}
		}
	} else {
		res.NewFiles = res.TotalFiles
		res.NewBytes = res.TotalBytes
	}

	return res, nil
}

func (c *Checkrr) emitInventoryProgress(files, bytes, dirs int64, root, dir string) {
	if c.Progress != nil {
		c.Progress.UpdateInventory(files, bytes, dirs, root, dir)
	}
	if c.Bus != nil {
		c.Bus.Publish("inventory.progress", 0, map[string]any{
			"filesFound":  files,
			"bytesFound":  bytes,
			"dirsWalked":  dirs,
			"currentRoot": root,
			"currentDir":  dir,
		})
	}
}

func (c *Checkrr) shouldIgnorePath(path string) bool {
	ext := filepath.Ext(path)
	for _, v := range c.ignoreExts {
		if strings.EqualFold(v, ext) {
			return true
		}
	}
	if c.ignoreHidden {
		if isHidden, _ := hidden.IsHidden(path); isHidden {
			return true
		}
	}
	for _, v := range c.ignorePaths {
		if v != "" && strings.Contains(path, v) {
			return true
		}
	}
	return false
}
