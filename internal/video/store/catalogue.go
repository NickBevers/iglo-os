package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/cases"

	"iglo/internal/video"
	"iglo/internal/video/meta"
)

type Fingerprint struct {
	Size  int64
	MTime int64
}

type ScanFile struct {
	Path string
	Fingerprint
	Identity     string
	MoveEligible bool
	Probe        meta.ProbeResult
	Subtitles    []meta.LocalSubtitle
	Items        []ScanItem
}

type ScanItem struct {
	Identity  string
	Kind      video.ItemKind
	Metadata  video.Metadata
	Artwork   []meta.LocalArt
	SeriesKey string
	SeasonKey string
	Season    *int
	Episode   *int
	Absolute  *int
	Synthetic bool
}

type ScanUpdate struct {
	Files   []ScanFile
	Parents []ScanItem
}

func (s *Store) CachedProbe(ctx context.Context, libraryID, path string, fingerprint Fingerprint) (meta.ProbeResult, bool, error) {
	var serialized string
	var display sql.NullString
	err := s.reader.QueryRowContext(ctx, `
		SELECT probe,video_display FROM files WHERE library_id=? AND path=? AND size=? AND mtime=?
		ORDER BY active DESC,id LIMIT 1
	`, libraryID, path, fingerprint.Size, fingerprint.MTime).Scan(&serialized, &display)
	if errors.Is(err, sql.ErrNoRows) {
		return meta.ProbeResult{}, false, nil
	}
	if err != nil {
		return meta.ProbeResult{}, false, dbError(err)
	}
	result, err := decodeProbe(serialized, display)
	hit := err == nil && result.Media != nil && (result.Media.Video == nil || result.VideoDisplay != nil)
	return result, hit, err
}

func decodeProbe(serialized string, display sql.NullString) (meta.ProbeResult, error) {
	var result meta.ProbeResult
	if err := decode(serialized, &result); err != nil {
		return result, err
	}
	if display.Valid {
		if err := decode(display.String, &result.VideoDisplay); err != nil {
			return result, err
		}
	}
	return result, nil
}

// ProbeRetryPending reports whether an attempt failed and whether it is still in backoff.
func (s *Store) ProbeRetryPending(ctx context.Context, libraryID, path string, fp Fingerprint, now time.Time) (failed, pending bool, err error) {
	var attempted int64
	var attempts int
	err = s.reader.QueryRowContext(ctx, `
		SELECT attempted,attempts FROM probe_failures WHERE library_id=? AND path=? AND size=? AND mtime=?
	`, libraryID, path, fp.Size, fp.MTime).Scan(&attempted, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, dbError(err)
	}
	delays := [...]time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour}
	return true, now.Before(instant(attempted).Add(delays[min(attempts, len(delays))-1])), nil
}

// RecordProbeAttempt records a failed attempt or clears backoff after a success.
func (s *Store) RecordProbeAttempt(ctx context.Context, libraryID, path string, fp Fingerprint, at time.Time, failed bool) error {
	if !failed {
		_, err := s.db.ExecContext(ctx, "DELETE FROM probe_failures WHERE library_id=? AND path=?", libraryID, path)
		return dbError(err)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO probe_failures(library_id,path,size,mtime,attempted,attempts) VALUES(?,?,?,?,?,1)
		ON CONFLICT(library_id,path) DO UPDATE SET size=excluded.size,mtime=excluded.mtime,attempted=excluded.attempted,
			attempts=CASE WHEN (probe_failures.size,probe_failures.mtime)=(excluded.size,excluded.mtime)
				THEN min(probe_failures.attempts+1,3) ELSE 1 END
	`, libraryID, path, fp.Size, fp.MTime, stamp(at))
	return dbError(err)
}

// StartLibraryScan marks a library as scanning and returns its previous state.
func (s *Store) StartLibraryScan(ctx context.Context, id string) (string, string, error) {
	var state, reason string
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT state,reason FROM libraries WHERE id=? AND configured", id).Scan(&state, &reason); err != nil {
			return dbError(err)
		}
		_, err := tx.ExecContext(ctx, "UPDATE libraries SET state='scanning',reason='' WHERE id=? AND (state<>'scanning' OR reason<>'')", id)
		return dbError(err)
	})
	return state, reason, err
}

func (s *Store) SetLibraryState(ctx context.Context, id, state, reason string) error {
	switch state {
	case "scanning", "ok", "empty", "unavailable":
	default:
		return video.ErrInvalidRequest
	}
	_, err := s.db.ExecContext(ctx, "UPDATE libraries SET state=?,reason=? WHERE id=? AND configured AND (state<>? OR reason<>?)",
		state, reason, id, state, reason)
	return dbError(err)
}

// RestoreLibraryState keeps a published catalogue readable after an aborted scan.
func (s *Store) RestoreLibraryState(ctx context.Context, id, reason string) (string, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `
		UPDATE libraries SET state=CASE
			WHEN snapshot='' THEN 'unavailable'
			WHEN EXISTS(SELECT 1 FROM items WHERE library_id=libraries.id AND active) THEN 'ok'
			ELSE 'empty' END,
		reason=CASE WHEN snapshot='' THEN ? ELSE '' END
		WHERE id=? AND configured RETURNING state
	`, reason, id).Scan(&state)
	return state, dbError(err)
}

type oldFile struct {
	id, path, identity, revision string
	active                       bool
}

type oldItem struct {
	id, fileID, identity string
	active               bool
	item                 video.Item
	data                 string
	group, number        int
	whole                bool
	start, end           sql.NullInt64
	reason               string
	artwork              map[string]oldArtwork
	frame                frameRecord
}

type oldArtwork struct {
	path, revision string
	size, mtime    sql.NullInt64
}

type catalogue struct {
	files             map[string]oldFile
	byPath            map[string][]oldFile
	activeByIdentity  map[string][]oldFile
	retiredByIdentity map[string][]oldFile
	activePaths       map[string]bool
	itemsByFile       map[string][]oldItem
	parents           map[string]oldItem
}

func readCatalogue(ctx context.Context, tx *sql.Tx, library string) (catalogue, error) {
	c := catalogue{files: map[string]oldFile{}, byPath: map[string][]oldFile{}, activeByIdentity: map[string][]oldFile{}, retiredByIdentity: map[string][]oldFile{}, activePaths: map[string]bool{},
		itemsByFile: map[string][]oldItem{}, parents: map[string]oldItem{}}
	err := eachRow(ctx, tx, "SELECT id,path,identity,revision,active FROM files WHERE library_id=?", []any{library}, func(rows *sql.Rows) error {
		var f oldFile
		if err := rows.Scan(&f.id, &f.path, &f.identity, &f.revision, &f.active); err != nil {
			return dbError(err)
		}
		c.files[f.id] = f
		c.byPath[f.path] = append(c.byPath[f.path], f)
		if f.active {
			c.activeByIdentity[f.identity] = append(c.activeByIdentity[f.identity], f)
			c.activePaths[f.path] = true
		} else {
			c.retiredByIdentity[f.identity] = append(c.retiredByIdentity[f.identity], f)
		}
		return nil
	})
	if err != nil {
		return c, err
	}
	art := map[string]map[string]oldArtwork{}
	err = eachRow(ctx, tx, `
		SELECT a.item_id,a.kind,a.path,a.revision,a.size,a.mtime FROM artwork a
		JOIN items i ON i.id=a.item_id WHERE i.library_id=?
	`, []any{library}, func(rows *sql.Rows) error {
		var id, kind string
		var previous oldArtwork
		if err := rows.Scan(&id, &kind, &previous.path, &previous.revision, &previous.size, &previous.mtime); err != nil {
			return dbError(err)
		}
		if art[id] == nil {
			art[id] = map[string]oldArtwork{}
		}
		art[id][kind] = previous
		return nil
	})
	if err != nil {
		return c, err
	}
	err = eachRow(ctx, tx, `
		SELECT i.id,COALESCE(i.file_id,''),i.identity,i.active,i.data,i.order_group,i.order_number,i.whole_file,
			i.source_start,i.source_end,i.unplayable,COALESCE(e.file_revision,''),COALESCE(e.revision,''),
			e.source_start,e.source_end
		FROM items i LEFT JOIN episode_frames e ON e.item_id=i.id WHERE i.library_id=?
	`, []any{library}, func(rows *sql.Rows) error {
		var i oldItem
		if err := rows.Scan(&i.id, &i.fileID, &i.identity, &i.active, &i.data, &i.group, &i.number,
			&i.whole, &i.start, &i.end, &i.reason, &i.frame.fileRevision, &i.frame.revision,
			&i.frame.start, &i.frame.end); err != nil {
			return dbError(err)
		}
		if err := decode(i.data, &i.item); err != nil {
			return err
		}
		i.artwork = art[i.id]
		if i.fileID == "" {
			c.parents[i.identity] = i
		} else {
			c.itemsByFile[i.fileID] = append(c.itemsByFile[i.fileID], i)
		}
		return nil
	})
	return c, err
}

func eachRow(ctx context.Context, tx *sql.Tx, query string, args []any, visit func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return dbError(err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return dbError(rows.Err())
}

func (s *Store) Publish(ctx context.Context, library string, update ScanUpdate) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var previous string
		if err := tx.QueryRowContext(ctx, "SELECT snapshot FROM libraries WHERE id=? AND configured", library).Scan(&previous); err != nil {
			return dbError(err)
		}
		c, err := readCatalogue(ctx, tx, library)
		if err != nil {
			return err
		}
		return publish(ctx, tx, library, previous, c, update)
	})
}

func matchFiles(c catalogue, files []ScanFile) []oldFile {
	paths := make(map[string]bool, len(files))
	identities := make(map[string]int, len(files))
	matches := make([]oldFile, len(files))
	for _, f := range files {
		paths[f.Path] = true
		identities[f.Identity]++
	}
	for i, f := range files {
		var retired []oldFile
		for _, old := range c.byPath[f.Path] {
			if old.identity != f.Identity {
				continue
			}
			if old.active {
				matches[i] = old
				break
			}
			retired = append(retired, old)
		}
		if matches[i].id != "" {
			continue
		}
		if len(retired) == 1 {
			matches[i] = retired[0]
			continue
		}
		old := c.activeByIdentity[f.Identity]
		if f.MoveEligible && len(old) == 1 && identities[f.Identity] == 1 && !paths[old[0].path] && !c.activePaths[f.Path] {
			matches[i] = old[0]
		} else if retired := c.retiredByIdentity[f.Identity]; f.MoveEligible && len(old) == 0 &&
			len(retired) == 1 && identities[f.Identity] == 1 && !c.activePaths[f.Path] {
			matches[i] = retired[0]
		}
	}
	return matches
}

func sameProvider(a, b map[string]string) bool {
	matched := false
	for provider, id := range a {
		if other := b[provider]; other != "" && id != "" {
			if id != other {
				return false
			}
			matched = true
		}
	}
	return matched
}

func matchItem(input ScanItem, candidates []oldItem, used map[string]bool) oldItem {
	var retired []oldItem
	for _, old := range candidates {
		if used[old.id] || old.identity != input.Identity {
			continue
		}
		if old.active {
			return old
		}
		retired = append(retired, old)
	}
	if len(retired) == 1 {
		return retired[0]
	}
	return oldItem{}
}

type episodeLocation struct {
	path, identity string
}

type providerKey struct {
	series, provider, id string
}

func (p *publisher) numberingCorrections(c catalogue, files []ScanFile, matches []oldFile) map[episodeLocation]oldItem {
	paths := make(map[string]bool, len(files))
	kept := make(map[string]bool, len(files))
	newCounts := make(map[providerKey]int)
	for i, f := range files {
		paths[f.Path] = true
		kept[matches[i].id] = true
		for _, ep := range f.Items {
			series := p.parents[ep.SeriesKey].ID
			if ep.Kind != video.EpisodeItem || series == "" {
				continue
			}
			for provider, id := range ep.Metadata.ProviderIDs {
				if id != "" {
					newCounts[providerKey{series, provider, id}]++
				}
			}
		}
	}
	oldByProvider := make(map[providerKey][]oldItem)
	for file, items := range c.itemsByFile {
		if !c.files[file].active {
			continue
		}
		for _, ep := range items {
			if !ep.active || ep.item.Kind != video.EpisodeItem || ep.item.Numbering == nil {
				continue
			}
			for provider, id := range ep.item.ProviderIDs {
				key := providerKey{ep.item.Numbering.SeriesID, provider, id}
				if id != "" && newCounts[key] == 1 {
					oldByProvider[key] = append(oldByProvider[key], ep)
				}
			}
		}
	}
	result := make(map[episodeLocation]oldItem)
	correctionCounts := make(map[string]int)
	for i, f := range files {
		if c.activePaths[f.Path] || matches[i].id != "" {
			continue
		}
		for _, ep := range f.Items {
			if ep.Kind != video.EpisodeItem {
				continue
			}
			var matched oldItem
			series := p.parents[ep.SeriesKey].ID
			for provider, id := range ep.Metadata.ProviderIDs {
				old := oldByProvider[providerKey{series, provider, id}]
				if len(old) != 1 || paths[c.files[old[0].fileID].path] || kept[old[0].fileID] ||
					!sameProvider(ep.Metadata.ProviderIDs, old[0].item.ProviderIDs) {
					continue
				}
				if matched.id != "" && matched.id != old[0].id {
					matched = oldItem{}
					break
				}
				matched = old[0]
			}
			if matched.id != "" {
				result[episodeLocation{f.Path, ep.Identity}] = matched
				correctionCounts[matched.id]++
			}
		}
	}
	for location, episode := range result {
		if correctionCounts[episode.id] != 1 {
			delete(result, location)
		}
	}
	return result
}

type publisher struct {
	ctx         context.Context
	tx          *sql.Tx
	library     string
	now         time.Time
	current     map[string]bool
	changed     bool
	parents     map[string]video.Item
	corrections map[episodeLocation]oldItem
}

func publish(ctx context.Context, tx *sql.Tx, library, previous string, c catalogue, update ScanUpdate) error {
	p := publisher{ctx: ctx, tx: tx, library: library, now: time.Now().UTC(), current: map[string]bool{},
		parents: map[string]video.Item{}, changed: previous == ""}
	matches := matchFiles(c, update.Files)
	filesKept := make(map[string]bool)
	for _, file := range matches {
		filesKept[file.id] = true
	}
	for id, file := range c.files {
		if file.active && !filesKept[id] {
			if _, err := tx.ExecContext(ctx, "UPDATE files SET active=0 WHERE id=?", id); err != nil {
				return dbError(err)
			}
			p.changed = true
		}
	}
	for _, input := range update.Parents {
		item, err := p.saveItem(input, c.parents[input.Identity], "", "", nil, nil, "", false)
		if err != nil {
			return err
		}
		p.parents[input.Identity] = item
	}
	p.corrections = p.numberingCorrections(c, update.Files, matches)
	for idx, file := range update.Files {
		old := matches[idx]
		id, revision, err := p.saveFile(file, old)
		if err != nil {
			return err
		}
		var candidates []oldItem
		if old.path != file.Path && old.id != "" {
			candidates = c.itemsByFile[old.id]
		} else {
			for _, atPath := range c.byPath[file.Path] {
				candidates = append(candidates, c.itemsByFile[atPath.id]...)
			}
		}
		if err := p.saveEpisodes(file, id, revision, candidates, old.path == file.Path || old.id == ""); err != nil {
			return err
		}
	}
	for _, group := range c.itemsByFile {
		for _, item := range group {
			if err := p.retire(item); err != nil {
				return err
			}
		}
	}
	for _, item := range c.parents {
		if err := p.retire(item); err != nil {
			return err
		}
	}
	state := "ok"
	if len(p.current) == 0 {
		state = "empty"
	}
	snapshot := previous
	if p.changed {
		snapshot = video.NewID("cs")
	}
	_, err := tx.ExecContext(ctx, "UPDATE libraries SET state=?,reason='',snapshot=? WHERE id=?", state, snapshot, library)
	return dbError(err)
}

func (p *publisher) retire(item oldItem) error {
	if item.active && !p.current[item.id] {
		p.changed = true
		_, err := p.tx.ExecContext(p.ctx, "UPDATE items SET active=0 WHERE id=?", item.id)
		return dbError(err)
	}
	return nil
}

func (p *publisher) saveFile(f ScanFile, old oldFile) (string, string, error) {
	if !safeRelative(f.Path) {
		return "", "", video.ErrInvalidRequest
	}
	for _, track := range f.Subtitles {
		if !safeRelative(track.Path) {
			return "", "", video.ErrInvalidRequest
		}
	}
	id := old.id
	if id == "" {
		id = video.NewID("fil")
	}
	revision := video.Revision("mr", struct {
		Path string
		Fingerprint
		Probe     meta.ProbeResult
		Subtitles []meta.LocalSubtitle
		Display   *meta.VideoDisplay `json:",omitempty"`
	}{f.Path, f.Fingerprint, f.Probe, f.Subtitles, f.Probe.VideoDisplay})
	if old.active && old.revision == revision {
		return id, revision, nil
	}
	p.changed = true
	var display any
	if f.Probe.VideoDisplay != nil {
		display = encode(f.Probe.VideoDisplay)
	}
	_, err := p.tx.ExecContext(p.ctx, `
		INSERT INTO files(id,library_id,path,identity,size,mtime,revision,probe,video_display,active)
		VALUES(?,?,?,?,?,?,?,?,?,1) ON CONFLICT(id) DO UPDATE SET
		path=excluded.path,identity=excluded.identity,size=excluded.size,mtime=excluded.mtime,
		revision=excluded.revision,probe=excluded.probe,video_display=excluded.video_display,active=1
	`, id, p.library, f.Path, f.Identity, f.Size, f.MTime, revision, encode(f.Probe), display)
	if err != nil {
		return "", "", dbError(err)
	}
	if _, err := p.tx.ExecContext(p.ctx, `
		INSERT INTO old_subtitle_links(id,file_id,revision,retired)
		SELECT id,file_id,revision,unixepoch() FROM subtitle_links WHERE file_id=?
	`, id); err != nil {
		return "", "", dbError(err)
	}
	if _, err := p.tx.ExecContext(p.ctx, "DELETE FROM subtitle_links WHERE file_id=?", id); err != nil {
		return "", "", dbError(err)
	}
	if _, err := p.tx.ExecContext(p.ctx, "DELETE FROM tracks WHERE file_id=?", id); err != nil {
		return "", "", dbError(err)
	}
	if f.Probe.Media != nil {
		for _, track := range f.Probe.Media.AudioTracks {
			if err := p.track(id, "audio", track, ""); err != nil {
				return "", "", err
			}
		}
		for _, track := range f.Probe.Media.SubtitleTracks {
			if err := p.track(id, "subtitle", track, ""); err != nil {
				return "", "", err
			}
		}
	}
	offset := 0
	if f.Probe.Media != nil {
		offset = len(f.Probe.Media.SubtitleTracks)
	}
	for i, subtitle := range f.Subtitles {
		subtitle.Index = offset + i
		subtitle.ID = video.NewID("sub")
		if _, err := p.tx.ExecContext(p.ctx, "INSERT INTO subtitle_links(id,file_id,revision,source_revision) VALUES(?,?,?,?)",
			subtitle.ID, id, revision, subtitle.Revision); err != nil {
			return "", "", dbError(err)
		}
		if err := p.track(id, "subtitle", subtitle.Track, subtitle.Path); err != nil {
			return "", "", err
		}
	}
	return id, revision, nil
}

func (p *publisher) track(file, kind string, track video.Track, path string) error {
	var id *string
	if track.ID != "" {
		id = &track.ID
	}
	_, err := p.tx.ExecContext(p.ctx, "INSERT INTO tracks(file_id,kind,idx,data,path,id) VALUES(?,?,?,?,?,?)",
		file, kind, track.Index, encode(track), path, id)
	return dbError(err)
}

func validSplit(media *video.Media, boundaries []video.Boundary, count int) bool {
	if media == nil || len(boundaries) != count {
		return false
	}
	var previous int64
	for _, b := range boundaries {
		if b.StartMS < previous || b.EndMS <= b.StartMS || (media.DurationMS != nil && b.EndMS > *media.DurationMS) {
			return false
		}
		previous = b.EndMS
	}
	return true
}

func (p *publisher) saveEpisodes(f ScanFile, id, revision string, candidates []oldItem, samePath bool) error {
	inputs := slices.Clone(f.Items)
	slices.SortStableFunc(inputs, func(a, b ScanItem) int {
		ag, an := itemOrder(a)
		bg, bn := itemOrder(b)
		if ag != bg {
			return ag - bg
		}
		return an - bn
	})
	known := len(inputs) > 1 && validSplit(f.Probe.Media, f.Probe.Boundaries, len(inputs))
	matches := make([]oldItem, len(inputs))
	for i, input := range inputs {
		matches[i] = matchItem(input, candidates, p.current)
		if matches[i].id != "" {
			p.current[matches[i].id] = true
		}
	}
	for i, input := range inputs {
		old := matches[i]
		if old.id == "" {
			correction := p.corrections[episodeLocation{f.Path, input.Identity}]
			if !p.current[correction.id] {
				old = correction
			}
		}
		if old.id == "" && samePath && input.Kind == video.EpisodeItem {
			var correction []oldItem
			for _, candidate := range candidates {
				if !p.current[candidate.id] && candidate.active &&
					sameProvider(input.Metadata.ProviderIDs, candidate.item.ProviderIDs) {
					correction = append(correction, candidate)
				}
			}
			if len(correction) == 1 {
				count := 0
				for _, other := range inputs {
					if sameProvider(other.Metadata.ProviderIDs, correction[0].item.ProviderIDs) {
						count++
					}
				}
				if count == 1 {
					old = correction[0]
				}
			}
		}
		reason := f.Probe.Media.UnsupportedReason()
		var start, end *int64
		whole := false
		if len(inputs) > 1 {
			switch {
			case known:
				b := f.Probe.Boundaries[i]
				start, end = &b.StartMS, &b.EndMS
				input.Metadata.DurationMS = new(b.EndMS - b.StartMS)
			case i == 0:
				whole = true
				start = new(int64(0))
				if f.Probe.Media != nil {
					end = f.Probe.Media.DurationMS
					input.Metadata.DurationMS = end
				}
			default:
				reason = "episode_boundary_unknown"
				input.Metadata.DurationMS = nil
			}
		} else {
			start = new(int64(0))
			if f.Probe.Media != nil {
				end = f.Probe.Media.DurationMS
			}
		}
		if reason != "" {
			start, end = nil, nil
		}
		if _, err := p.saveItem(input, old, id, revision, start, end, reason, whole); err != nil {
			return err
		}
	}
	return nil
}

const unknownOrder = 1 << 30

func itemOrder(input ScanItem) (int, int) {
	if input.Synthetic {
		if input.Absolute != nil {
			return unknownOrder, *input.Absolute
		}
		return unknownOrder, unknownOrder
	}
	group, number := unknownOrder, unknownOrder
	if input.Season != nil {
		group = *input.Season
	}
	if input.Episode != nil {
		number = *input.Episode
	}
	return group, number
}

func (p *publisher) saveItem(input ScanItem, old oldItem, file, fileRevision string, start, end *int64, reason string, whole bool) (video.Item, error) {
	item := video.Item{ID: old.id, LibraryID: p.library, Kind: input.Kind, AddedAt: old.item.AddedAt, Metadata: input.Metadata,
		Artwork: make([]video.Artwork, 0, len(input.Artwork))}
	if item.ID == "" {
		item.ID = video.NewID("itm")
		item.AddedAt = p.now
	}
	p.current[item.ID] = true
	for _, art := range input.Artwork {
		if !safeRelative(art.Path) {
			return item, video.ErrInvalidRequest
		}
		item.Artwork = append(item.Artwork, art.Artwork)
	}
	if input.Kind == video.EpisodeItem && !whole && reason == "" && primaryArtwork(item).Kind == "" &&
		old.frame.revision != "" && old.frame.fileRevision == fileRevision &&
		old.frame.start == nullableInt(start) && old.frame.end == nullableInt(end) {
		item.Artwork = slices.Insert(item.Artwork, 0, generatedArtwork(old.frame.revision))
	}
	group, number := itemOrder(input)
	if input.Kind == video.SeasonItem || input.Kind == video.EpisodeItem {
		series, ok := p.parents[input.SeriesKey]
		if !ok {
			return item, video.ErrInvalidRequest
		}
		item.Numbering = &video.Numbering{SeriesID: series.ID, Season: input.Season,
			Special: input.Season != nil && *input.Season == 0}
		seasonNumber := input.Season
		if input.Kind == video.EpisodeItem {
			season, ok := p.parents[input.SeasonKey]
			if !ok || season.Numbering == nil {
				return item, video.ErrInvalidRequest
			}
			item.Numbering.SeriesTitle = series.Title
			item.Numbering.SeasonID = season.ID
			item.Numbering.Episode = input.Episode
			item.Numbering.Absolute = input.Absolute
			seasonNumber = season.Numbering.Season
		}
		if input.Synthetic {
			group = unknownOrder + 1
			if seasonNumber != nil {
				group = *seasonNumber
			}
		}
	}
	data := encode(item)
	var fileID *string
	if file != "" {
		fileID = &file
	}
	if !old.active || old.fileID != file || old.identity != input.Identity || old.data != data ||
		old.group != group || old.number != number || old.whole != whole ||
		old.start != nullableInt(start) || old.end != nullableInt(end) || old.reason != reason {
		folder := cases.Fold()
		_, err := p.tx.ExecContext(p.ctx, `
			INSERT INTO items(id,library_id,file_id,identity,kind,added,active,data,order_group,order_number,whole_file,
				source_start,source_end,unplayable,search_title,sort_title)
			VALUES(?,?,?,?,?,?,1,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
			file_id=excluded.file_id,identity=excluded.identity,active=1,data=excluded.data,
			order_group=excluded.order_group,order_number=excluded.order_number,whole_file=excluded.whole_file,
			source_start=excluded.source_start,source_end=excluded.source_end,unplayable=excluded.unplayable,
			search_title=excluded.search_title,sort_title=excluded.sort_title
		`, item.ID, p.library, fileID, input.Identity, input.Kind, stamp(item.AddedAt), data, group, number, whole, start, end,
			reason, searchKey(folder, item.Title), folder.String(item.Title))
		if err != nil {
			return item, dbError(err)
		}
		p.changed = true
	}

	for _, art := range input.Artwork {
		size, mtime := nullableInt(art.Size), nullableInt(art.MTime)
		if old.artwork[art.Kind] == (oldArtwork{path: art.Path, revision: art.Revision, size: size, mtime: mtime}) {
			continue
		}
		if _, err := p.tx.ExecContext(p.ctx, `
			INSERT INTO artwork(item_id,kind,revision,path,size,mtime,checked_revision) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(item_id,kind) DO UPDATE SET revision=excluded.revision,path=excluded.path,
				size=excluded.size,mtime=excluded.mtime,checked_revision=excluded.checked_revision
		`, item.ID, art.Kind, art.Revision, art.Path, size, mtime, art.Revision); err != nil {
			return item, dbError(err)
		}
	}
	for kind := range old.artwork {
		if slices.ContainsFunc(input.Artwork, func(art meta.LocalArt) bool { return art.Kind == kind }) {
			continue
		}
		if _, err := p.tx.ExecContext(p.ctx, "DELETE FROM artwork WHERE item_id=? AND kind=?", item.ID, kind); err != nil {
			return item, dbError(err)
		}
	}
	return item, nil
}

func nullableInt(n *int64) sql.NullInt64 {
	if n == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *n, Valid: true}
}

// Identity normalizes text for matching while preserving accents.
func Identity(parts ...string) string {
	for i, part := range parts {
		parts[i] = strings.ToLower(strings.Join(strings.Fields(part), " "))
	}
	return encode(parts)
}
