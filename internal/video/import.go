package video

import (
	"errors"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	ImportMaxEntries    = 5000
	ImportMaxBytes      = 8 << 20
	ImportMaxTargets    = 10000
	ImportMaxTitleBytes = 512
)

var (
	ErrImportConflict = errors.New("import_conflict")
	ErrImportNotFound = errors.New("import_not_found")
	ErrImportTooLarge = errors.New("import_too_large")
)

type ImportEntry struct {
	SourceItemID string     `json:"source_item_id"`
	Path         string     `json:"path"`
	Title        string     `json:"title,omitempty"`
	Played       bool       `json:"played"`
	PositionMS   int64      `json:"position_ms"`
	LastPlayedAt *time.Time `json:"last_played_at"`
	Season       *int       `json:"season,omitempty"`
	Episode      *int       `json:"episode,omitempty"`
	EpisodeEnd   *int       `json:"episode_end,omitempty"`
}

type ImportInput struct {
	ViewerID string        `json:"viewer_id"`
	Entries  []ImportEntry `json:"entries"`
}

type ImportRequest struct {
	ImportID string        `json:"import_id"`
	ViewerID string        `json:"viewer_id"`
	Entries  []ImportEntry `json:"entries"`
}

type ImportMatch struct {
	SourceItemID string `json:"source_item_id"`
	ItemID       string `json:"item_id"`
	Action       string `json:"action"`
}

type ImportMiss struct {
	SourceItemID string `json:"source_item_id"`
	Reason       string `json:"reason"`
}

type ImportPreview struct {
	Matched   []ImportMatch `json:"matched"`
	Unmatched []ImportMiss  `json:"unmatched"`
}

type ImportResult struct {
	ImportID string `json:"import_id"`
	ImportPreview
	Applied int `json:"applied"`
}

type ImportSummary struct {
	ImportID  string                 `json:"import_id"`
	ViewerID  string                 `json:"viewer_id"`
	CreatedAt time.Time              `json:"created_at"`
	Applied   int                    `json:"applied"`
	Unmatched int                    `json:"unmatched"`
	Rollback  *ImportRollbackSummary `json:"rollback"`
}

type ImportRollbackSummary struct {
	Restored int `json:"restored"`
	Kept     int `json:"kept"`
}

type ImportHistory struct {
	Items      []ImportSummary `json:"items"`
	NextBefore int64           `json:"next_before,omitempty"`
}

type ImportRollback struct {
	ImportID string   `json:"import_id"`
	Restored int      `json:"restored"`
	Kept     []string `json:"kept"`
}

func ValidImportID(id string) bool {
	return len(id) > 0 && len(id) <= 128 &&
		strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

// CleanImportPath checks a POSIX path without resolving or rewriting it.
func CleanImportPath(name string, absolute bool) bool {
	return name != "" && name != "." && name != ".." && name != "/" &&
		path.IsAbs(name) == absolute && path.Clean(name) == name &&
		!strings.HasPrefix(name, "../") && !strings.ContainsAny(name, `\:`) &&
		strings.IndexFunc(name, unicode.IsControl) == -1
}

func ImportTitle(title string) string {
	if len(title) <= ImportMaxTitleBytes {
		return title
	}
	end := ImportMaxTitleBytes
	for end > 0 && !utf8.RuneStart(title[end]) {
		end--
	}
	return title[:end]
}
