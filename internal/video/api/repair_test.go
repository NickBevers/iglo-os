package api

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestArtworkCacheEvictsLeastRecentlyUsed(t *testing.T) {
	dir := t.TempDir()
	cache := artworkCache{dir: dir, limit: 6}
	cache.put("jpeg_a", []byte("one"))
	cache.put("jpeg_b", []byte("two"))
	old := time.Now().Add(-time.Hour)
	for _, key := range []string{"jpeg_a", "jpeg_b"} {
		if err := os.Chtimes(cache.path(key), old, old); err != nil {
			t.Fatal(err)
		}
	}

	reopened := artworkCache{dir: dir, limit: 6}
	file, size := reopened.open("jpeg_a")
	if file == nil || size != 3 {
		t.Fatal("cached variant did not survive reopening")
	}
	defer file.Close()
	reopened.put("jpeg_c", []byte("new"))
	if _, err := os.Stat(cache.path("jpeg_b")); !os.IsNotExist(err) {
		t.Fatalf("least recently used variant is still present: %v", err)
	}
	for _, key := range []string{"jpeg_a", "jpeg_c"} {
		if _, err := os.Stat(cache.path(key)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLimiterEvictsClosestExpiry(t *testing.T) {
	now := time.Now()
	l := limiter{entries: map[string]window{"oldest": {until: now.Add(time.Minute)}}, sweep: now.Add(time.Minute)}
	for i := range 4095 {
		l.entries[fmt.Sprint(i)] = window{until: now.Add(2 * time.Minute)}
	}
	if retry := l.allow("new", 1, time.Minute); retry != 0 {
		t.Fatalf("new source was blocked for %d seconds", retry)
	}
	if _, exists := l.entries["oldest"]; exists || len(l.entries) != 4096 {
		t.Fatal("full limiter did not replace the entry closest to expiry")
	}
}

func TestLimiterSourceKey(t *testing.T) {
	for source, want := range map[string]string{
		"[2001:db8:0:1::1]:42":  "2001:db8:0:1::/64",
		"[2001:db8:0:1::2]:80":  "2001:db8:0:1::/64",
		"[2001:db8:0:2::1]:42":  "2001:db8:0:2::/64",
		"[fe80::1%en0]:42":      "fe80::/64",
		"[::ffff:192.0.2.1]:42": "192.0.2.1",
		"192.0.2.1:42":          "192.0.2.1",
	} {
		if got := sourceKey(&http.Request{RemoteAddr: source}); got != want {
			t.Errorf("source %q has key %q, want %q", source, got, want)
		}
	}
}
