// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type poolDiskEntry struct {
	Builder   string `json:"builder,omitempty"`
	CacheKey  string `json:"cache_key,omitempty"`
	BuildID   string `json:"build_id,omitempty"`
	DiskName  string `json:"disk_name,omitempty"`
	Status    string `json:"status,omitempty"`
	Timestamp int64  `json:"timestamp"`
	MountedAt int64  `json:"mounted_at"`
}

func discoverAttachedCacheDisks(byIDDir string) ([]string, error) {
	files, err := os.ReadDir(byIDDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read by-id dir: %w", err)
	}
	var res []string
	for _, f := range files {
		name := f.Name()
		if strings.HasPrefix(name, "google-cache-disk-") && !strings.Contains(name, "-part") {
			res = append(res, strings.TrimPrefix(name, "google-"))
		}
	}
	return res, nil
}

func loadPoolRegistry(path string) (map[string]poolDiskEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make(map[string]poolDiskEntry), nil
		}
		return nil, fmt.Errorf("read pool registry: %w", err)
	}
	var registry map[string]poolDiskEntry
	if err := json.Unmarshal(data, &registry); err != nil {
		return nil, fmt.Errorf("parse pool registry %s: %w", path, err)
	}
	if registry == nil {
		registry = make(map[string]poolDiskEntry)
	}
	return registry, nil
}

func savePoolRegistry(path string, registry map[string]poolDiskEntry) error {
	data, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal pool registry: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create registry dir: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, filepath.Base(path)+".tmp.*")
	if err != nil {
		return fmt.Errorf("create temp registry file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp registry file: %w", err)
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp registry file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp registry file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("atomic rename registry file: %w", err)
	}
	return nil
}
