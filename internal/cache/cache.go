package cache

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Entry represents a cached review result.
type Entry struct {
	Key       string    `json:"key"`
	Response  string    `json:"response"`
	CreatedAt time.Time `json:"createdAt"`
	TTL       int       `json:"ttl"`
}

// Cache provides file-based caching for LLM review responses.
type Cache struct {
	dir        string
	ttlSeconds int
	enabled    bool
	pruned     sync.Once
}

// New creates a new Cache. If dir is empty, uses the default cache directory.
func New(enabled bool, dir string, ttlSeconds int) (*Cache, error) {
	if !enabled {
		return &Cache{enabled: false}, nil
	}
	isDefaultDir := dir == ""
	if isDefaultDir {
		d, err := defaultCacheDir()
		if err != nil {
			return nil, err
		}
		dir = d
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating cache directory: %w", err)
	}
	if isDefaultDir {
		if err := hardenCacheDir(dir); err != nil {
			return nil, fmt.Errorf("securing cache directory: %w", err)
		}
	}
	return &Cache{
		dir:        dir,
		ttlSeconds: ttlSeconds,
		enabled:    true,
	}, nil
}

// hardenCacheDir ensures prism's default cache directory is a real directory
// (not a symlink) with owner-only permissions (0700). When migrating a
// previously permissive directory, it tightens existing regular .json cache
// entries to 0600 using descriptor-based operations that never follow symlinks.
func hardenCacheDir(dir string) error {
	linfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.IsDir() {
		return fmt.Errorf("cache path %q is not a regular directory", dir)
	}
	df, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = df.Close() }()
	finfo, err := df.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(linfo, finfo) || !finfo.IsDir() {
		return fmt.Errorf("cache path %q changed while opening", dir)
	}
	if finfo.Mode().Perm()&0o077 == 0 {
		// Directory is already owner-only; no migration scan needed.
		return nil
	}
	if err := df.Chmod(0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	rinfo, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(finfo, rinfo) {
		return fmt.Errorf("cache path %q changed while opening root", dir)
	}
	entries, err := df.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" || !e.Type().IsRegular() {
			continue
		}
		ef, err := root.Open(e.Name())
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		einfo, statErr := ef.Stat()
		if statErr != nil {
			_ = ef.Close()
			return statErr
		}
		if einfo.Mode().IsRegular() && einfo.Mode().Perm()&0o077 != 0 {
			if chmodErr := ef.Chmod(0o600); chmodErr != nil {
				_ = ef.Close()
				return chmodErr
			}
		}
		_ = ef.Close()
	}
	return nil
}

// Get retrieves a cached entry by key. Returns ("", false) on miss.
func (c *Cache) Get(key string) (string, bool) {
	if !c.enabled {
		return "", false
	}
	path := c.entryPath(key)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var entry Entry
	if err := json.Unmarshal(data, &entry); err != nil {
		return "", false
	}
	// Check TTL
	if c.ttlSeconds > 0 && time.Since(entry.CreatedAt) > time.Duration(c.ttlSeconds)*time.Second {
		_ = os.Remove(path)
		return "", false
	}
	return entry.Response, true
}

// Put stores a response in the cache atomically with owner-only permissions.
func (c *Cache) Put(key, response string) error {
	if !c.enabled {
		return nil
	}
	c.pruned.Do(func() { c.prune(time.Now()) })
	hashed := HashKey(key)
	entry := Entry{
		Key:       hashed,
		Response:  response,
		CreatedAt: time.Now(),
		TTL:       c.ttlSeconds,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshaling cache entry: %w", err)
	}
	dst := filepath.Join(c.dir, hashed+".json")
	tmp, err := os.CreateTemp(c.dir, tempPrefix+"*"+tempSuffix)
	if err != nil {
		return fmt.Errorf("creating temp cache file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod cache entry: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing cache entry: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing cache entry: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("committing cache entry: %w", err)
	}
	cleanup = false
	return nil
}

const (
	tempPrefix, tempSuffix = ".prism-cache-", ".tmp"
	// pruneStamp's modification time is when the cache was last pruned.
	pruneStamp    = ".pruned"
	pruneInterval = 24 * time.Hour
	// A temporary file this old was left by a run that was killed.
	staleTemp = time.Hour
)

// prune removes the expired entries, which are otherwise only removed when
// they are asked for again: the cache of code that has since changed never
// is. It looks at most once per pruneInterval, and goes by the files' times,
// an entry being written once and never changed. Failures are ignored, as
// the cache works as well without.
func (c *Cache) prune(now time.Time) {
	if c.ttlSeconds <= 0 {
		return
	}
	stamp := filepath.Join(c.dir, pruneStamp)
	if info, err := os.Stat(stamp); err == nil && now.Sub(info.ModTime()) < pruneInterval {
		return
	}
	if err := os.WriteFile(stamp, nil, 0o600); err != nil {
		return
	}
	_ = os.Chtimes(stamp, now, now)
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	ttl := time.Duration(c.ttlSeconds) * time.Second
	for _, e := range entries {
		maxAge := ttl
		switch {
		case isTemp(e.Name()):
			maxAge = staleTemp
		case !isEntry(e.Name()):
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > maxAge {
			_ = os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
}

// isEntry reports whether name is an entry's file: a key's hash and ".json".
func isEntry(name string) bool {
	hash, ok := strings.CutSuffix(name, ".json")
	if !ok || len(hash) != sha256.Size*2 {
		return false
	}
	return strings.Trim(hash, "0123456789abcdef") == ""
}

func isTemp(name string) bool {
	return strings.HasPrefix(name, tempPrefix) && strings.HasSuffix(name, tempSuffix)
}

// Clear removes all cache entries, and any temporary files left behind.
func (c *Cache) Clear() error {
	if !c.enabled || c.dir == "" {
		return nil
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading cache directory: %w", err)
	}
	var firstErr error
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" || isTemp(e.Name()) {
			if err := os.Remove(filepath.Join(c.dir, e.Name())); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// Stats returns cache statistics.
type Stats struct {
	Dir        string `json:"dir"`
	Entries    int    `json:"entries"`
	TotalBytes int64  `json:"totalBytes"`
	Expired    int    `json:"expired"`
}

// GetStats returns information about the cache.
func (c *Cache) GetStats() (Stats, error) {
	stats := Stats{Dir: c.dir}
	if !c.enabled || c.dir == "" {
		return stats, nil
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return stats, nil
		}
		return stats, fmt.Errorf("reading cache directory: %w", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		stats.Entries++
		stats.TotalBytes += info.Size()

		if c.ttlSeconds <= 0 {
			continue
		}
		// Check if expired
		path := filepath.Join(c.dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var entry Entry
		if err := json.Unmarshal(data, &entry); err != nil {
			continue
		}
		if time.Since(entry.CreatedAt) > time.Duration(c.ttlSeconds)*time.Second {
			stats.Expired++
		}
	}
	return stats, nil
}

// Dir returns the cache directory path.
func (c *Cache) Dir() string {
	return c.dir
}

// Enabled returns whether caching is enabled.
func (c *Cache) Enabled() bool {
	return c.enabled
}

// HashKey creates a SHA-256 hash of the given key material.
func HashKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%x", h)
}

// BuildCacheKey creates a cache key from the review inputs.
func BuildCacheKey(provider, model, diff string) string {
	return HashKey(fmt.Sprintf("%s:%s:%s", provider, model, diff))
}

func (c *Cache) entryPath(key string) string {
	return filepath.Join(c.dir, HashKey(key)+".json")
}

// ResolveDir is the cache directory for a configured dir: dir itself, or the
// platform default when it is empty.
func ResolveDir(dir string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	return defaultCacheDir()
}

func defaultCacheDir() (string, error) {
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "prism"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Caches", "prism"), nil
	case "windows":
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			return filepath.Join(localAppData, "prism", "cache"), nil
		}
		return filepath.Join(home, "AppData", "Local", "prism", "cache"), nil
	default:
		return filepath.Join(home, ".cache", "prism"), nil
	}
}
