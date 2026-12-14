package music

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Metadata struct {
	Title  string   `json:"title,omitempty"`
	Artist string   `json:"artist,omitempty"`
	Album  string   `json:"album,omitempty"`
	Tracks []string `json:"tracks,omitempty"`
}

type Progress struct {
	TrackIndex int   `json:"trackIndex"`
	TrackCount int   `json:"trackCount"`
	Percent    []int `json:"percent"`
}

type TrackUpdate struct {
	Index, Count                             int
	Title, Artist, Album, Track, AlbumArtist string
	Percent                                  int
	Done                                     bool
	formats                                  []string
	formatID                                 string
}

type progressReporter func(TrackUpdate)
type reportKey struct{}

// ReportTrack also lets the development worker send updates through the real queue.
func ReportTrack(ctx context.Context, update TrackUpdate) {
	if report, ok := ctx.Value(reportKey{}).(progressReporter); ok {
		report(update)
	}
}

type runningJob struct {
	id         string
	cancel     func()
	committing bool
	committed  bool
	album      bool
	metadata   *Metadata
	progress   Progress
	lastEvent  time.Time
	timer      *time.Timer
}

const progressInterval = 5 * time.Second

func (s *Service) report(run *runningJob, update TrackUpdate) {
	if update.Index < 1 || update.Index > maxTracks {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if run != s.running || run.committing || run.committed || !s.isRunning(run.id) {
		return
	}
	n := update.Index - 1
	count := max(run.progress.TrackCount, update.Index, min(maxTracks, update.Count))
	trackStarted := update.Index != run.progress.TrackIndex
	changed := count != run.progress.TrackCount || trackStarted
	if count > run.progress.TrackCount {
		run.progress.Percent = append(run.progress.Percent, make([]int, count-run.progress.TrackCount)...)
	}
	run.progress.TrackIndex = update.Index
	run.progress.TrackCount = count
	percent := min(99, update.Percent)
	if update.Done {
		percent = 100
	}
	trackFinished := update.Done && run.progress.Percent[n] < 100
	if percent > run.progress.Percent[n] {
		changed = true
		run.progress.Percent[n] = percent
	}
	if update.Title != "" || update.Track != "" || update.Artist != "" || update.Album != "" || update.AlbumArtist != "" {
		changed = true
		if run.metadata == nil {
			run.metadata = &Metadata{}
		}
		meta := run.metadata
		artist := metadataText(update.Artist)
		track := cleanTrackTitle(metadataText(firstText(update.Track, update.Title)), artist)
		if n == 0 {
			meta.Artist = artist
			if run.album {
				meta.Artist = metadataText(firstText(update.AlbumArtist, artist))
			}
			meta.Album = metadataText(update.Album)
			meta.Title = track
		}
		if len(meta.Tracks) <= n {
			meta.Tracks = append(meta.Tracks, make([]string, n+1-len(meta.Tracks))...)
		}
		meta.Tracks[n] = track
	}
	if !changed {
		return
	}
	if trackStarted || trackFinished {
		if run.timer != nil {
			run.timer.Stop()
			run.timer = nil
		}
		run.lastEvent = time.Now()
		s.notify()
		return
	}
	if run.timer != nil {
		return
	}
	remaining := progressInterval - time.Since(run.lastEvent)
	if remaining <= 0 {
		run.lastEvent = time.Now()
		s.notify()
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(remaining, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if run.timer != timer {
			return
		}
		run.timer = nil
		if s.running == run && s.isRunning(run.id) {
			run.lastEvent = time.Now()
			s.notify()
		}
	})
	run.timer = timer
}

func (s *Service) isRunning(id string) bool {
	for _, j := range s.state.Jobs {
		if j.ID == id {
			return j.State == "running"
		}
	}
	return false
}

func firstText(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func metadataText(value string) string {
	value = strings.Join(strings.FieldsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	return limitText(value, 240)
}

func limitText(value string, size int) string {
	if len(value) <= size {
		return value
	}
	for !utf8.RuneStart(value[size]) {
		size--
	}
	return value[:size]
}

func cleanTrackTitle(title, artist string) string {
	normalize := func(value string) string {
		return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "the ")
	}
	prefix := ""
	rest := title
	for artist != "" {
		part, next, ok := strings.Cut(rest, " - ")
		if !ok {
			break
		}
		prefix += part
		if normalize(prefix) == normalize(artist) && strings.TrimSpace(next) != "" {
			return strings.TrimSpace(next)
		}
		prefix += " - "
		rest = next
	}
	return title
}

// yt-dlp 2026.10.21 options.py, YoutubeDL.py and downloader/common.py,
// checked 2026-12-14. JSON conversions preserve whitespace and quotes. Only
// after_move marks a track done, once postprocessing has finished. Progress
// comes from the current before_dl entry. The downloader info lacks autonumber.
// For separate audio and video downloads, YoutubeDL.py supplies each
// requested format's format_id to the downloader.
const (
	trackPrefix    = "iglo-track:"
	progressPrefix = "iglo-progress:"
	donePrefix     = "iglo-done:"
	trackTemplate  = "before_dl:" + trackPrefix + "[%(autonumber)j,%(n_entries)j,%(title)j,%(artist,creator,channel)j,%(album,playlist_title)j,%(track)j,%(album_artist)j,%(requested_formats.:.format_id)j]"
	tickTemplate   = "download:" + progressPrefix + "[%(progress.downloaded_bytes)j,%(progress.total_bytes)j,%(progress.total_bytes_estimate)j,%(info.format_id)j]"
	doneTemplate   = "after_move:" + donePrefix + "[%(autonumber)j]"
)

func parseTrackLine(line []byte) (TrackUpdate, bool) {
	prefix, data, ok := bytes.Cut(line, []byte(":"))
	if !ok {
		return TrackUpdate{}, false
	}
	var fields []json.RawMessage
	switch string(prefix) + ":" {
	case trackPrefix, progressPrefix, donePrefix:
		if json.Unmarshal(data, &fields) != nil || len(fields) == 0 {
			return TrackUpdate{}, false
		}
	default:
		return TrackUpdate{}, false
	}
	number := func(n int) int64 {
		value, _ := strconv.ParseInt(string(fields[n]), 10, 64)
		return value
	}
	label := func(n int) string {
		var value string
		json.Unmarshal(fields[n], &value)
		return value
	}
	update := TrackUpdate{}
	switch {
	case string(prefix)+":" == trackPrefix && len(fields) == 8:
		update.Count = int(min(maxTracks, number(1)))
		update.Title, update.Artist, update.Album, update.Track, update.AlbumArtist = label(2), label(3), label(4), label(5), label(6)
		update.Index = int(number(0))
		json.Unmarshal(fields[7], &update.formats)
	case string(prefix)+":" == progressPrefix && len(fields) == 4:
		update.formatID = label(3)
		total := number(1)
		if total <= 0 {
			total = number(2)
		}
		if total > 0 {
			update.Percent = int(100 * float64(min(total, max(0, number(0)))) / float64(total))
		}
		return update, true
	case string(prefix)+":" == donePrefix && len(fields) == 1:
		update.Done = true
		update.Index = int(number(0))
	default:
		return TrackUpdate{}, false
	}
	if update.Index < 1 || update.Index > maxTracks {
		return TrackUpdate{}, false
	}
	return update, true
}

type downloadOutput struct {
	tail
	line     []byte
	overflow bool
	index    int
	formats  map[string]int
	report   progressReporter
}

func (o *downloadOutput) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, newline := bytes.Cut(p, []byte("\n"))
		if !o.overflow {
			if len(o.line)+len(line) <= 32<<10 {
				o.line = append(o.line, line...)
			} else {
				o.overflow = true
			}
		}
		if !newline {
			break
		}
		o.flush()
		p = rest
	}
	return n, nil
}

func (o *downloadOutput) flush() {
	if !o.overflow && len(o.line) > 0 {
		line := bytes.TrimSpace(o.line)
		if event, ok := parseTrackLine(line); ok {
			switch {
			case event.Done:
				if event.Index == o.index {
					o.report(event)
					o.index = 0
				}
			case event.Index > 0:
				o.index = event.Index
				o.formats = make(map[string]int, len(event.formats))
				for _, id := range event.formats {
					if id != "" {
						o.formats[id] = 0
					}
				}
				o.report(event)
			case o.index > 0:
				event.Index = o.index
				if previous, ok := o.formats[event.formatID]; ok {
					o.formats[event.formatID] = max(previous, event.Percent)
					sum := 0
					for _, percent := range o.formats {
						sum += percent
					}
					event.Percent = sum / len(o.formats)
				}
				o.report(event)
			}
		} else {
			o.tail.Write(line)
			o.tail.Write([]byte("\n"))
		}
	}
	o.line = o.line[:0]
	o.overflow = false
}
