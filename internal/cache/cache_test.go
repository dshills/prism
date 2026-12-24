package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCache_PutGet(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	key := "test-key"
	value := `[{"severity":"high","title":"test"}]`

	// Miss before put
	if _, ok := c.Get(key); ok {
		t.Error("Expected cache miss before put")
	}

	// Put
	if err := c.Put(key, value); err != nil {
		t.Fatalf("Put error: %v", err)
	}

	// Hit after put
	got, ok := c.Get(key)
	if !ok {
		t.Fatal("Expected cache hit after put")
	}
	if got != value {
		t.Errorf("Got = %q, want %q", got, value)
	}
}

func TestCache_TTLExpiration(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 1) // 1 second TTL
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	key := "expire-test"
	if err := c.Put(key, "data"); err != nil {
		t.Fatalf("Put error: %v", err)
	}

	// Should hit immediately
	if _, ok := c.Get(key); !ok {
		t.Error("Expected cache hit before expiration")
	}

	// Wait for expiration
	time.Sleep(1100 * time.Millisecond)

	// Should miss after TTL
	if _, ok := c.Get(key); ok {
		t.Error("Expected cache miss after TTL expiration")
	}
}

func TestCache_Disabled(t *testing.T) {
	c, err := New(false, "", 0)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if c.Enabled() {
		t.Error("Cache should be disabled")
	}

	// Operations should be no-ops
	if err := c.Put("key", "value"); err != nil {
		t.Errorf("Put on disabled cache should not error: %v", err)
	}
	if _, ok := c.Get("key"); ok {
		t.Error("Get on disabled cache should always miss")
	}
	if err := c.Clear(); err != nil {
		t.Errorf("Clear on disabled cache should not error: %v", err)
	}
}

func TestCache_Clear(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	// Put some entries
	for i := 0; i < 5; i++ {
		key := string(rune('a' + i))
		if err := c.Put(key, "data"); err != nil {
			t.Fatalf("Put error: %v", err)
		}
	}

	// Verify entries exist
	entries, _ := os.ReadDir(dir)
	jsonCount := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			jsonCount++
		}
	}
	if jsonCount != 5 {
		t.Fatalf("Expected 5 cache entries, got %d", jsonCount)
	}

	// Clear
	if err := c.Clear(); err != nil {
		t.Fatalf("Clear error: %v", err)
	}

	// Verify entries are gone
	entries, _ = os.ReadDir(dir)
	jsonCount = 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			jsonCount++
		}
	}
	if jsonCount != 0 {
		t.Errorf("Expected 0 cache entries after clear, got %d", jsonCount)
	}
}

func TestCache_GetStats(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	// Empty stats
	stats, err := c.GetStats()
	if err != nil {
		t.Fatalf("GetStats error: %v", err)
	}
	if stats.Entries != 0 {
		t.Errorf("Entries = %d, want 0", stats.Entries)
	}

	// Add entries
	if err := c.Put("key1", "value1"); err != nil {
		t.Fatalf("Put key1: %v", err)
	}
	if err := c.Put("key2", "value2"); err != nil {
		t.Fatalf("Put key2: %v", err)
	}

	stats, err = c.GetStats()
	if err != nil {
		t.Fatalf("GetStats error: %v", err)
	}
	if stats.Entries != 2 {
		t.Errorf("Entries = %d, want 2", stats.Entries)
	}
	if stats.TotalBytes <= 0 {
		t.Error("TotalBytes should be > 0")
	}
	if stats.Dir != dir {
		t.Errorf("Dir = %q, want %q", stats.Dir, dir)
	}
}

func TestHashKey(t *testing.T) {
	h1 := HashKey("test")
	h2 := HashKey("test")
	h3 := HashKey("other")

	if h1 != h2 {
		t.Error("Same input should produce same hash")
	}
	if h1 == h3 {
		t.Error("Different input should produce different hash")
	}
	if len(h1) != 64 { // SHA-256 hex = 64 chars
		t.Errorf("Hash length = %d, want 64", len(h1))
	}
}

func TestBuildCacheKey(t *testing.T) {
	k1 := BuildCacheKey("anthropic", "claude-3-5-sonnet", "diff content")
	k2 := BuildCacheKey("anthropic", "claude-3-5-sonnet", "diff content")
	k3 := BuildCacheKey("openai", "gpt-4o", "diff content")

	if k1 != k2 {
		t.Error("Same inputs should produce same cache key")
	}
	if k1 == k3 {
		t.Error("Different provider should produce different cache key")
	}
}

func TestCache_GetMissingFile(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	// Get a key that was never Put
	_, ok := c.Get("nonexistent")
	if ok {
		t.Error("Expected cache miss for nonexistent key")
	}
}

func TestCache_GetCorruptedJSON(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	// Write a corrupted file at the expected path
	key := "corrupt-test"
	path := filepath.Join(dir, HashKey(key)+".json")
	if err := os.WriteFile(path, []byte("not valid json{{{"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, ok := c.Get(key)
	if ok {
		t.Error("Expected cache miss for corrupted JSON")
	}
}

func TestCache_TTLZero(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 0) // TTL=0 means no expiration
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	if err := c.Put("key", "value"); err != nil {
		t.Fatalf("Put error: %v", err)
	}

	got, ok := c.Get("key")
	if !ok {
		t.Error("Expected cache hit with TTL=0 (no expiration)")
	}
	if got != "value" {
		t.Errorf("Got = %q, want %q", got, "value")
	}
}

func TestCache_PutDisabled(t *testing.T) {
	c, _ := New(false, "", 0)
	if err := c.Put("key", "value"); err != nil {
		t.Errorf("Put on disabled cache should not error: %v", err)
	}
}

func TestCache_Dir(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if c.Dir() != dir {
		t.Errorf("Dir() = %q, want %q", c.Dir(), dir)
	}
}

func TestCache_DisabledDir(t *testing.T) {
	c, _ := New(false, "", 0)
	if c.Dir() != "" {
		t.Errorf("Dir() on disabled cache should be empty, got %q", c.Dir())
	}
}

func TestCache_GetStats_WithExpired(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 1) // 1 second TTL
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	if err := c.Put("key1", "val1"); err != nil {
		t.Fatalf("Put key1: %v", err)
	}
	time.Sleep(1100 * time.Millisecond) // Wait for expiry
	if err := c.Put("key2", "val2"); err != nil {
		t.Fatalf("Put key2: %v", err)
	} // This one is fresh

	stats, err := c.GetStats()
	if err != nil {
		t.Fatalf("GetStats error: %v", err)
	}
	if stats.Entries != 2 {
		t.Errorf("Entries = %d, want 2", stats.Entries)
	}
	if stats.Expired != 1 {
		t.Errorf("Expired = %d, want 1", stats.Expired)
	}
}

func TestCache_GetStats_Disabled(t *testing.T) {
	c, _ := New(false, "", 0)
	stats, err := c.GetStats()
	if err != nil {
		t.Fatalf("GetStats error: %v", err)
	}
	if stats.Entries != 0 {
		t.Errorf("Entries = %d, want 0 for disabled cache", stats.Entries)
	}
}

func TestCache_ClearDisabled(t *testing.T) {
	c, _ := New(false, "", 0)
	if err := c.Clear(); err != nil {
		t.Errorf("Clear on disabled cache should not error: %v", err)
	}
}

func TestCache_OverwriteExisting(t *testing.T) {
	dir := t.TempDir()
	c, err := New(true, dir, 86400)
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	if err := c.Put("key", "original"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := c.Put("key", "updated"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	got, ok := c.Get("key")
	if !ok {
		t.Fatal("Expected cache hit")
	}
	if got != "updated" {
		t.Errorf("Got = %q, want %q", got, "updated")
	}
}

// Entries that have expired are removed as new ones are written, not only
// when they are asked for again.
func TestCache_PrunesExpired(t *testing.T) {
	dir := t.TempDir()
	put := func(key string) {
		t.Helper()
		c, err := New(true, dir, 3600) // a new Cache, as each run has
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Put(key, "x"); err != nil {
			t.Fatal(err)
		}
	}
	age := func(name string, d time.Duration) {
		t.Helper()
		at := time.Now().Add(-d)
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	oldEntry, fresh := HashKey("old")+".json", HashKey("fresh")+".json"
	put("old")
	put("fresh")
	for _, name := range []string{"mine.json", tempPrefix + "1" + tempSuffix, tempPrefix + "2" + tempSuffix} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	age(oldEntry, 2*time.Hour)
	age("mine.json", 2*time.Hour)
	age(tempPrefix+"1"+tempSuffix, 2*time.Hour)

	put("a") // pruned moments ago, so not again
	if !exists(oldEntry) {
		t.Error("pruned twice within the interval")
	}
	age(pruneStamp, 2*pruneInterval)
	put("b")
	if exists(oldEntry) || exists(tempPrefix+"1"+tempSuffix) {
		t.Error("expired files are still there")
	}
	if !exists(fresh) || !exists("mine.json") || !exists(tempPrefix+"2"+tempSuffix) {
		t.Error("removed a file that is not an expired entry")
	}

	c, _ := New(true, dir, 3600)
	if err := c.Clear(); err != nil || exists(tempPrefix+"2"+tempSuffix) || exists(fresh) {
		t.Errorf("Clear left files behind (%v)", err)
	}
}
