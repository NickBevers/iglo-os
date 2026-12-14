package video

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	ErrNotFound        = errors.New("not_found")
	ErrInvalidRequest  = errors.New("invalid_request")
	ErrInvalidCursor   = errors.New("invalid_cursor")
	ErrCursorExpired   = errors.New("cursor_expired")
	ErrScanInProgress  = errors.New("scan_in_progress")
	ErrMediaChanged    = errors.New("media_changed")
	ErrArtworkMissing  = errors.New("artwork_missing")
	ErrEventConflict   = errors.New("event_conflict")
	ErrSessionClosed   = errors.New("session_closed")
	ErrStartRequired   = errors.New("start_required")
	ErrUnauthorized    = errors.New("unauthorized")
	ErrDeviceRevoked   = errors.New("device_revoked")
	ErrPairingNotFound = errors.New("pairing_not_found")
	ErrPairingExpired  = errors.New("pairing_expired")
	ErrPairingConflict = errors.New("pairing_conflict")
	ErrPairingPending  = errors.New("pairing_pending")
	ErrRateLimited     = errors.New("rate_limited")
)

type Unavailable struct{ Reason string }

func (e Unavailable) Error() string { return "library_unavailable" }

func NewID(prefix string) string {
	var bytes [18]byte
	rand.Read(bytes[:])
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(bytes[:])
}

func Revision(prefix string, value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(data)
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(digest[:])
}

type LibraryKind string

const (
	Movies      LibraryKind = "movies"
	Series      LibraryKind = "series"
	Anime       LibraryKind = "anime"
	AnimeMovies LibraryKind = "anime_movies"
)

func (k LibraryKind) Films() bool { return k == Movies || k == AnimeMovies }

type LibraryConfig struct {
	Name   string
	Kind   LibraryKind
	Folder string
}

type Library struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	ItemCount int    `json:"item_count"`
	Warning   string `json:"warning,omitempty"`
	State     string `json:"-"`
	Reason    string `json:"-"`
}

type ItemKind string

const (
	FilmItem    ItemKind = "film"
	SeriesItem  ItemKind = "series"
	SeasonItem  ItemKind = "season"
	EpisodeItem ItemKind = "episode"
)

type Metadata struct {
	Title       string            `json:"title"`
	Year        *int              `json:"year"`
	Synopsis    *string           `json:"synopsis"`
	DurationMS  *int64            `json:"duration_ms"`
	ProviderIDs map[string]string `json:"provider_ids,omitempty"`
	Genres      []string          `json:"genres,omitempty"`
}

// WithFallback fills fields missing from the higher priority source.
func (m Metadata) WithFallback(other Metadata) Metadata {
	if m.Title == "" {
		m.Title = other.Title
	}
	if m.Year == nil {
		m.Year = other.Year
	}
	if m.Synopsis == nil {
		m.Synopsis = other.Synopsis
	}
	if m.DurationMS == nil {
		m.DurationMS = other.DurationMS
	}
	if len(m.Genres) == 0 {
		m.Genres = other.Genres
	}
	providers := make(map[string]string)
	for key, id := range other.ProviderIDs {
		providers[key] = id
	}
	for key, id := range m.ProviderIDs {
		providers[key] = id
	}
	m.ProviderIDs = providers
	return m
}

type Numbering struct {
	SeriesID    string `json:"series_id"`
	SeriesTitle string `json:"series_title,omitempty"`
	SeasonID    string `json:"season_id,omitempty"`
	Season      *int   `json:"season_number"`
	Episode     *int   `json:"episode_number"`
	Absolute    *int   `json:"absolute_number"`
	Special     bool   `json:"special"`
}

func (n Numbering) MarshalJSON() ([]byte, error) {
	if n.SeasonID != "" {
		type episode Numbering
		return json.Marshal(episode(n))
	}
	return json.Marshal(struct {
		SeriesID string `json:"series_id"`
		Season   *int   `json:"season_number"`
		Special  bool   `json:"special"`
	}{n.SeriesID, n.Season, n.Special})
}

type Artwork struct {
	Kind          string   `json:"kind"`
	Revision      string   `json:"revision"`
	InheritedFrom ItemKind `json:"inherited_from,omitempty"`
	Generated     bool     `json:"generated,omitempty"`
}

type ViewerState struct {
	Watched      bool       `json:"watched"`
	ResumeMS     int64      `json:"resume_ms"`
	LastPlayedAt *time.Time `json:"last_played_at"`
}

type Item struct {
	ID        string   `json:"id"`
	LibraryID string   `json:"library_id"`
	Kind      ItemKind `json:"kind"`
	Metadata
	AddedAt   time.Time    `json:"added_at"`
	Revision  string       `json:"revision"`
	Artwork   []Artwork    `json:"artwork"`
	Numbering *Numbering   `json:"numbering"`
	Viewer    *ViewerState `json:"viewer"`
}

type Track struct {
	ID            string `json:"-"`
	Index         int    `json:"index"`
	Codec         string `json:"codec"`
	Channels      int    `json:"channels,omitempty"`
	Language      string `json:"language"`
	Title         string `json:"title"`
	Default       bool   `json:"default"`
	Forced        bool   `json:"forced"`
	Source        string `json:"source"`
	Format        string `json:"format,omitempty"`
	EmbeddedOrder *int   `json:"embedded_order,omitempty"`
}

type Video struct {
	Codec     string `json:"codec"`
	Profile   string `json:"profile"`
	BitDepth  int    `json:"bit_depth"`
	HDRFormat string `json:"hdr_format"`
}

type Media struct {
	Container      string  `json:"container"`
	DurationMS     *int64  `json:"duration_ms"`
	Video          *Video  `json:"video"`
	AudioTracks    []Track `json:"audio_tracks"`
	SubtitleTracks []Track `json:"subtitle_tracks"`
}

func (m *Media) UnsupportedReason() string {
	if m == nil {
		return "probe_failed"
	}
	switch m.Container {
	case "matroska", "webm", "mp4", "mov", "mpegts", "avi", "mpeg":
	default:
		return "unsupported_container"
	}
	if m.Video == nil {
		return "missing_video_track"
	}
	switch strings.ToLower(m.Video.Codec) {
	case "h264", "hevc", "av1", "vp8", "vp9", "mpeg2video", "mpeg4", "vc1":
		return ""
	default:
		return "unsupported_video_codec"
	}
}

type Boundary struct {
	StartMS int64
	EndMS   int64
}
