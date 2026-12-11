package api

import (
	"strconv"
	"sync"
	"time"

	"iglo/internal/video"
)

type window struct {
	until time.Time
	count int
}

type limiter struct {
	mu      sync.Mutex
	entries map[string]window
	sweep   time.Time
}

func (l *limiter) allow(key string, burst int, duration time.Duration) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.entries == nil {
		l.entries = make(map[string]window)
	}
	if !now.Before(l.sweep) {
		for key, entry := range l.entries {
			if !now.Before(entry.until) {
				delete(l.entries, key)
			}
		}
		l.sweep = now.Add(time.Second)
	}
	entry, exists := l.entries[key]
	if !now.Before(entry.until) {
		if !exists && len(l.entries) >= 4096 {
			var oldest string
			var expiry time.Time
			for key, entry := range l.entries {
				if expiry.IsZero() || entry.until.Before(expiry) {
					oldest, expiry = key, entry.until
				}
			}
			delete(l.entries, oldest)
		}
		entry = window{until: now.Add(duration)}
	}
	if entry.count >= burst {
		return int((entry.until.Sub(now) + time.Second - 1) / time.Second)
	}
	entry.count++
	l.entries[key] = entry
	return 0
}

func (r *request) limit(l *limiter, key string, burst int, duration time.Duration, otherwise error) error {
	r.retryAfter = l.allow(key, burst, duration)
	if r.retryAfter != 0 {
		return video.ErrRateLimited
	}
	return otherwise
}

func secondsString(n int) string { return strconv.Itoa(n) }

func (l *limiter) blocked(key string, burst int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.entries[key]
	left := time.Until(entry.until)
	if left <= 0 || entry.count < burst {
		return 0
	}
	return int((left + time.Second - 1) / time.Second)
}
