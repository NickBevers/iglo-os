package api

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type artworkEntry struct {
	size   int64
	access time.Time
}

type artworkCache struct {
	dir   string
	limit int64

	mu      sync.Mutex
	entries map[string]artworkEntry
	total   int64
}

func (c *artworkCache) init() bool {
	if c.entries != nil {
		return true
	}
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return false
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return false
	}
	c.entries = make(map[string]artworkEntry)
	for _, file := range files {
		name := file.Name()
		if strings.HasPrefix(name, ".pending-") {
			_ = os.Remove(filepath.Join(c.dir, name))
			continue
		}
		key, ok := strings.CutSuffix(name, ".jpg")
		if !ok || !strings.HasPrefix(key, "jpeg_") || !validID(key) {
			continue
		}
		if info, err := file.Info(); err == nil && info.Mode().IsRegular() {
			c.entries[key] = artworkEntry{size: info.Size(), access: info.ModTime()}
			c.total += info.Size()
		}
	}
	c.makeRoom(0)
	return true
}

func (c *artworkCache) path(key string) string { return filepath.Join(c.dir, key+".jpg") }

func (c *artworkCache) open(key string) (*os.File, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.init() {
		return nil, 0
	}
	entry, ok := c.entries[key]
	if !ok {
		return nil, 0
	}
	path := c.path(key)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.total -= entry.size
			delete(c.entries, key)
		}
		return nil, 0
	}
	entry.access = time.Now()
	c.entries[key] = entry
	_ = os.Chtimes(path, entry.access, entry.access)
	return file, entry.size
}

func (c *artworkCache) put(key string, data []byte) {
	c.write(key, data, true)
}

func (c *artworkCache) has(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.init() {
		return false
	}
	_, exists := c.entries[key]
	return exists
}

func (c *artworkCache) hasRoom() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.init() && c.total < c.limit
}

func (c *artworkCache) write(key string, data []byte, evict bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	size := int64(len(data))
	if size > c.limit || !c.init() {
		return false
	}
	if _, exists := c.entries[key]; exists {
		return true
	}
	if c.total+size > c.limit && (!evict || !c.makeRoom(size)) {
		return false
	}
	file, err := os.CreateTemp(c.dir, ".pending-")
	if err != nil {
		return false
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if errors.Join(writeErr, file.Close()) != nil || os.Rename(file.Name(), c.path(key)) != nil {
		return false
	}
	c.entries[key] = artworkEntry{size: size, access: time.Now()}
	c.total += size
	return true
}

func (c *artworkCache) makeRoom(size int64) bool {
	if c.total+size <= c.limit {
		return true
	}
	keys := make([]string, 0, len(c.entries))
	for key := range c.entries {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return c.entries[keys[i]].access.Before(c.entries[keys[j]].access)
	})
	for _, key := range keys {
		if err := os.Remove(c.path(key)); err == nil || errors.Is(err, os.ErrNotExist) {
			c.total -= c.entries[key].size
			delete(c.entries, key)
		}
		if c.total+size <= c.limit {
			return true
		}
	}
	return false
}
