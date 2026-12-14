package requests

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Kind string

const (
	Film   Kind = "film"
	Series Kind = "series"
)

type Status string

const (
	Absent      Status = "not-in-library"
	Missing     Status = "missing"
	Downloading Status = "downloading"
	Available   Status = "available"
	Unmonitored Status = "unmonitored"
	// Partial is a series with files for some, but not all, counted episodes.
	Partial Status = "partial"
	// Importing is a finished download that Sonarr or Radarr has yet to import.
	Importing Status = "importing"
	// ImportProblem is a download that needs the user before it can import.
	ImportProblem Status = "import-problem"
)

type Search struct {
	Kind  Kind   `json:"kind"`
	Query string `json:"query"`
}

func (s *Search) Validate() error {
	s.Query = strings.TrimSpace(s.Query)
	if (s.Kind != Film && s.Kind != Series) || !utf8.ValidString(s.Query) ||
		s.Query == "" || utf8.RuneCountInString(s.Query) > 120 || strings.ContainsFunc(s.Query, unicode.IsControl) {
		return errors.New("choose Films or Series and enter a search of 1 to 120 characters")
	}
	return nil
}

type Add struct {
	Kind    Kind   `json:"kind"`
	ID      int    `json:"id"`
	Anime   *bool  `json:"anime"`
	FourK   bool   `json:"fourK,omitempty"`
	Seasons string `json:"seasons,omitempty"`
}

func (a Add) Validate() error {
	if a.ID <= 0 || a.ID > 2147483647 {
		return errors.New("invalid title ID")
	}
	if a.Anime == nil {
		return errors.New("choose whether this title is anime")
	}
	if a.FourK && *a.Anime {
		return errors.New("the 4K option is for films using the regular route")
	}
	if a.Kind == Film && a.Seasons == "" || a.Kind == Series && !a.FourK && (a.Seasons == "all" || a.Seasons == "first") {
		return nil
	}
	return errors.New("invalid request options")
}

type Title struct {
	Kind     Kind   `json:"kind"`
	ID       int    `json:"id"`
	Title    string `json:"title"`
	Year     int    `json:"year"`
	Overview string `json:"overview,omitempty"`
	Poster   string `json:"poster,omitempty"`
	Language string `json:"language,omitempty"`
	Anime    bool   `json:"anime"`
	Status   Status `json:"status"`
	Progress *int   `json:"progress,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// EpisodeFiles and Episodes count the episodes that decide a series'
	// status, so the page can say "12 of 80 episodes".
	EpisodeFiles int             `json:"episodeFiles,omitempty"`
	Episodes     int             `json:"episodes,omitempty"`
	Added        time.Time       `json:"added,omitzero"`
	Profile      string          `json:"profile,omitempty"`
	Routing      *RoutingOptions `json:"routing,omitempty"`
}

type RoutingOptions struct {
	NormalProfile string `json:"normalProfile"`
	AnimeProfile  string `json:"animeProfile"`
	AnimeRoot     bool   `json:"animeRoot"`
	FourKProfile  string `json:"fourKProfile,omitempty"`
	FourKDefault  bool   `json:"fourKDefault,omitempty"`
}

const RetryWindow = 3 * time.Minute

type AddResult struct {
	Title     Title  `json:"title"`
	Duplicate bool   `json:"duplicate,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

const BodyLimit = 4096

func Decode(r io.Reader, out any) error {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}
