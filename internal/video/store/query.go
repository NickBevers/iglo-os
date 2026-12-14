package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"iglo/internal/video"
)

// Scope is trusted authorization for a device or control catalogue request.
type Scope struct {
	DeviceID   string
	ViewerID   string
	LibraryIDs []string
}

func (s Scope) allows(id string) bool { return slices.Contains(s.LibraryIDs, id) }

func (s Scope) signature() string {
	ids := slices.Clone(s.LibraryIDs)
	slices.Sort(ids)
	return video.Revision("scope", struct {
		Viewer    string
		Libraries []string
	}{s.ViewerID, slices.Compact(ids)})
}

type PageRequest struct {
	Limit  int
	Cursor string
}

type Page[T any] struct {
	State      string  `json:"state"`
	Items      []T     `json:"items"`
	Revision   string  `json:"revision"`
	Snapshot   *string `json:"snapshot"`
	NextCursor *string `json:"next_cursor"`
}

type Detail struct {
	State    string     `json:"state"`
	Item     video.Item `json:"item"`
	Revision string     `json:"revision"`
}

type libraryRow struct {
	video.Library
	snapshot string
}

func (s *Store) LibraryStatus(ctx context.Context) ([]video.Library, error) {
	result := []video.Library{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		libraries, err := librariesRead(ctx, tx, nil)
		for _, library := range libraries {
			result = append(result, library.Library)
		}
		return err
	})
	return result, err
}

func librariesRead(ctx context.Context, tx *sql.Tx, scope *Scope) ([]libraryRow, error) {
	where := "configured"
	var args []any
	if scope != nil {
		where += " AND id IN (SELECT value FROM json_each(?))"
		args = append(args, encode(scope.LibraryIDs))
	}
	rows := []libraryRow{}
	err := eachRow(ctx, tx, `
		SELECT id,label,kind,state,reason,snapshot,warning,
			(SELECT count(*) FROM items WHERE library_id=libraries.id AND active AND kind IN ('film','series'))
		FROM libraries WHERE `+where+" ORDER BY label COLLATE NOCASE,id", args, func(r *sql.Rows) error {
		var row libraryRow
		var kind video.LibraryKind
		if err := r.Scan(&row.ID, &row.Label, &kind, &row.State, &row.Reason, &row.snapshot, &row.Warning, &row.ItemCount); err != nil {
			return dbError(err)
		}
		row.Kind = publicKind(kind)
		rows = append(rows, row)
		return nil
	})
	return rows, err
}

func collectionState(libraries []libraryRow) (string, *string, error) {
	var snapshots []string
	scanning := false
	for _, l := range libraries {
		if l.State == "unavailable" {
			return "", nil, video.Unavailable{Reason: l.Reason}
		}
		scanning = scanning || l.State == "scanning"
		if l.snapshot != "" {
			snapshots = append(snapshots, l.ID, l.snapshot)
		}
	}
	var snapshot *string
	if len(snapshots) > 0 {
		snapshot = new(video.Revision("cs", snapshots))
	}
	if scanning {
		return "scanning", snapshot, nil
	}
	return "ok", snapshot, nil
}

func finishPage[T any](p Page[T]) Page[T] {
	if p.State == "ok" && len(p.Items) == 0 {
		p.State = "empty"
	}
	p.Revision = video.Revision("lr", p)
	return p
}

func (s *Store) Libraries(ctx context.Context, scope Scope) (Page[video.Library], error) {
	var result Page[video.Library]
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := librariesRead(ctx, tx, &scope)
		if err != nil {
			return err
		}
		state, snapshot, err := collectionState(rows)
		if err != nil {
			return err
		}
		items := make([]video.Library, 0, len(rows))
		hasMedia := false
		for _, row := range rows {
			library := row.Library
			library.Warning = ""
			items = append(items, library)
			hasMedia = hasMedia || row.ItemCount > 0
		}
		if state == "ok" && !hasMedia {
			state = "empty"
		}
		result = finishPage(Page[video.Library]{State: state, Snapshot: snapshot, Items: items})
		return nil
	})
	return result, err
}

func readItem(rows interface{ Scan(...any) error }, viewerID string) (video.Item, error) {
	var item video.Item
	var data string
	var viewer video.ViewerState
	var played sql.NullInt64
	if err := rows.Scan(&data, &viewer.Watched, &viewer.ResumeMS, &played); err != nil {
		return item, dbError(err)
	}
	if err := decode(data, &item); err != nil {
		return item, err
	}
	item.Viewer = nil
	if viewerID != "" && (item.Kind == video.FilmItem || item.Kind == video.EpisodeItem) {
		viewer.LastPlayedAt = timePtr(played)
		item.Viewer = &viewer
	}
	return item, nil
}

func readPageItems(ctx context.Context, tx *sql.Tx, scope Scope, ids []string, version int64) ([]video.Item, error) {
	items := make([]video.Item, 0, len(ids))
	if len(ids) == 0 {
		return items, nil
	}
	err := eachRow(ctx, tx, `
		SELECT COALESCE(h.data,i.data),
			CASE WHEN ph.version IS NULL THEN COALESCE(p.watched,0) ELSE ph.watched END,
			CASE WHEN ph.version IS NULL THEN COALESCE(p.resume,0) ELSE ph.resume END,
			CASE WHEN ph.version IS NULL THEN p.last_played ELSE ph.last_played END
		FROM json_each(?2) ids JOIN items i ON i.id=ids.value
		JOIN libraries l ON l.id=i.library_id AND l.configured
		LEFT JOIN progress p ON p.item_id=i.id AND p.viewer_id=?1
		LEFT JOIN item_history h ON h.item_id=i.id AND h.version=(
			SELECT min(version) FROM item_history WHERE item_id=i.id AND version>?
		)
		LEFT JOIN progress_history ph ON ph.item_id=i.id AND ph.viewer_id=?1 AND ph.version=(
			SELECT min(version) FROM progress_history WHERE item_id=i.id AND viewer_id=?1 AND version>?
		)
		WHERE i.library_id IN (SELECT value FROM json_each(?))
		ORDER BY ids.key LIMIT ?
	`, []any{scope.ViewerID, encode(ids), version, version, encode(scope.LibraryIDs), len(ids)}, func(rows *sql.Rows) error {
		item, err := readItem(rows, scope.ViewerID)
		if err == nil {
			items = append(items, item)
		}
		return err
	})
	if err == nil && len(items) != len(ids) {
		err = video.ErrCursorExpired
	}
	if err == nil {
		err = attachArtwork(ctx, tx, items, &version)
	}
	return items, err
}

func lookupLibrary(ctx context.Context, tx *sql.Tx, scope Scope, id string, kind video.ItemKind) (string, error) {
	var library string
	var actualKind video.ItemKind
	err := tx.QueryRowContext(ctx, `
		SELECT i.library_id,i.kind FROM items i JOIN libraries l ON l.id=i.library_id
		WHERE i.id=? AND i.active AND l.configured
	`, id).Scan(&library, &actualKind)
	if err == nil {
		if !scope.allows(library) || kind != "" && actualKind != kind {
			return "", video.ErrNotFound
		}
		return library, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", dbError(err)
	}
	libraries, err := librariesRead(ctx, tx, &scope)
	if err != nil {
		return "", err
	}
	if _, _, err := collectionState(libraries); err != nil {
		return "", err
	}
	for _, l := range libraries {
		if l.State == "scanning" && l.snapshot == "" {
			return "", video.ErrScanInProgress
		}
	}
	return "", video.ErrNotFound
}

func scopedLibraries(ctx context.Context, tx *sql.Tx, scope Scope, id string) ([]libraryRow, error) {
	if id != "" {
		if !scope.allows(id) {
			return nil, video.ErrNotFound
		}
		scope.LibraryIDs = []string{id}
	}
	libraries, err := librariesRead(ctx, tx, &scope)
	if err != nil {
		return nil, err
	}
	if id != "" && len(libraries) == 0 {
		return nil, video.ErrNotFound
	}
	return libraries, nil
}

func (s *Store) Item(ctx context.Context, scope Scope, id string) (Detail, error) {
	var detail Detail
	err := s.read(ctx, func(tx *sql.Tx) error {
		library, err := lookupLibrary(ctx, tx, scope, id, "")
		if err != nil {
			return err
		}
		libraries, err := scopedLibraries(ctx, tx, scope, library)
		if err != nil {
			return err
		}
		state, _, err := collectionState(libraries)
		if err != nil {
			return err
		}
		item, err := readItem(tx.QueryRowContext(ctx, `
			SELECT i.data,COALESCE(p.watched,0),COALESCE(p.resume,0),p.last_played FROM items i
			LEFT JOIN progress p ON p.item_id=i.id AND p.viewer_id=? WHERE i.id=?
		`, scope.ViewerID, id), scope.ViewerID)
		if err != nil {
			return err
		}
		items := []video.Item{item}
		if err := attachArtwork(ctx, tx, items, nil); err != nil {
			return err
		}
		detail = Detail{State: state, Item: items[0]}
		detail.Revision = video.Revision("dr", detail)
		return nil
	})
	return detail, err
}

type query struct {
	route string
	id    string
	value string
}

type lease struct {
	device   string
	scope    string
	query    query
	limit    int
	expires  time.Time
	snapshot *string
	ids      []string
	version  int64
	cursors  map[int]string
	key      string
}

type cursor struct {
	lease *lease
	start int
}

func (s *Store) Browse(ctx context.Context, scope Scope, library, sort string, page PageRequest) (Page[video.Item], error) {
	if library == "" {
		return Page[video.Item]{}, video.ErrNotFound
	}
	if sort == "" {
		sort = "title_asc"
	}
	if sort != "title_asc" && sort != "title_desc" && sort != "added_desc" {
		return Page[video.Item]{}, video.ErrInvalidRequest
	}
	return s.list(ctx, scope, query{"browse", library, sort}, page)
}

func (s *Store) Search(ctx context.Context, scope Scope, term string, page PageRequest) (Page[video.Item], error) {
	term = strings.TrimSpace(term)
	if !utf8.ValidString(term) || utf8.RuneCountInString(term) < 1 || utf8.RuneCountInString(term) > 200 {
		return Page[video.Item]{}, video.ErrInvalidRequest
	}
	return s.list(ctx, scope, query{"search", "", term}, page)
}

func (s *Store) Seasons(ctx context.Context, scope Scope, series string, page PageRequest) (Page[video.Item], error) {
	return s.list(ctx, scope, query{"seasons", series, ""}, page)
}

func (s *Store) Episodes(ctx context.Context, scope Scope, season string, page PageRequest) (Page[video.Item], error) {
	return s.list(ctx, scope, query{"episodes", season, ""}, page)
}

func (s *Store) RecentlyAdded(ctx context.Context, scope Scope, library string, page PageRequest) (Page[video.Item], error) {
	if library == "" {
		return Page[video.Item]{}, video.ErrNotFound
	}
	return s.list(ctx, scope, query{"recent", library, ""}, page)
}

func (s *Store) ContinueWatching(ctx context.Context, scope Scope, page PageRequest) (Page[video.Item], error) {
	return s.list(ctx, scope, query{"continue", "", ""}, page)
}

func (s *Store) NextUp(ctx context.Context, scope Scope, page PageRequest) (Page[video.Item], error) {
	return s.list(ctx, scope, query{"next", "", ""}, page)
}

func (s *Store) list(ctx context.Context, scope Scope, q query, request PageRequest) (Page[video.Item], error) {
	if request.Limit == 0 {
		request.Limit = 30
	}
	if request.Limit < 1 || request.Limit > 100 {
		return Page[video.Item]{}, video.ErrInvalidRequest
	}
	var result Page[video.Item]
	var pinned cursor
	if request.Cursor != "" {
		var err error
		pinned, err = s.readCursor(scope, q, request)
		if err != nil {
			return result, err
		}
	}
	var items []video.Item
	var ids []string
	var version int64
	started := time.Now()
	var state string
	var snapshot *string
	err := s.read(ctx, func(tx *sql.Tx) error {
		library := q.id
		switch q.route {
		case "seasons", "episodes":
			kind := video.SeriesItem
			if q.route == "episodes" {
				kind = video.SeasonItem
			}
			var err error
			library, err = lookupLibrary(ctx, tx, scope, q.id, kind)
			if err != nil && request.Cursor == "" {
				return err
			}
			if err != nil {
				// A published traversal survives retirement of its parent.
				err = tx.QueryRowContext(ctx, "SELECT library_id FROM items WHERE id=? AND kind=?", q.id, kind).Scan(&library)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return dbError(err)
				}
				if errors.Is(err, sql.ErrNoRows) {
					library = ""
				}
			}
		}

		libraries, err := scopedLibraries(ctx, tx, scope, library)
		if request.Cursor != "" && errors.Is(err, video.ErrNotFound) {
			return video.ErrCursorExpired
		}
		if err != nil {
			return err
		}
		state, snapshot, err = collectionState(libraries)
		if err != nil {
			return err
		}
		itemScope := scope
		itemScope.LibraryIDs = make([]string, 0, len(libraries))
		for _, library := range libraries {
			itemScope.LibraryIDs = append(itemScope.LibraryIDs, library.ID)
		}
		if request.Cursor != "" {
			l := pinned.lease
			end := min(pinned.start+l.limit, len(l.ids))
			items, err = readPageItems(ctx, tx, itemScope, l.ids[pinned.start:end], l.version)
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT version FROM catalogue_version").Scan(&version); err != nil {
			return dbError(err)
		}
		ids, err = queryIDs(ctx, tx, itemScope, q, request.Limit+1, 0)
		if err != nil {
			return err
		}
		first := min(len(ids), request.Limit)
		items, err = readPageItems(ctx, tx, itemScope, ids[:first], version)
		if err != nil || len(ids) <= request.Limit {
			return err
		}
		remaining, err := queryIDs(ctx, tx, itemScope, q, -1, len(ids))
		ids = append(ids, remaining...)
		return err
	})
	if err != nil {
		return result, err
	}
	if request.Cursor != "" {
		return s.cursorPage(pinned, items, state)
	}
	if len(ids) <= request.Limit {
		return finishPage(Page[video.Item]{State: state, Snapshot: snapshot, Items: items}), nil
	}
	return s.firstPage(scope, q, request.Limit, state, snapshot, items, ids, version, started), nil
}

func queryIDs(ctx context.Context, tx *sql.Tx, scope Scope, q query, limit, offset int) ([]string, error) {
	const visible = "i.active AND i.library_id IN (SELECT value FROM json_each(?))"
	const regular = "i.kind='episode' AND json_extract(i.data,'$.numbering.special')=0"
	query := "SELECT i.id FROM items i WHERE " + visible
	args := []any{encode(scope.LibraryIDs)}
	order := ""
	switch q.route {
	case "browse":
		query += " AND i.kind IN ('film','series')"
		switch q.value {
		case "added_desc":
			order = "i.added DESC,"
		case "title_desc":
			order = "i.sort_title DESC,"
		default:
			order = "i.sort_title,"
		}
	case "search":
		term := searchKey(cases.Fold(), q.value)
		query += " AND i.kind IN ('film','series','episode') AND instr(i.search_title,?)>0"
		order = "(i.search_title=?) DESC,i.search_title,"
		args = append(args, term, term)
	case "seasons":
		query += " AND i.kind='season' AND json_extract(i.data,'$.numbering.series_id')=?"
		order = "i.order_group,i.order_number,"
		args = append(args, q.id)
	case "episodes":
		query += " AND i.kind='episode' AND json_extract(i.data,'$.numbering.season_id')=?"
		order = "i.order_group,i.order_number,"
		args = append(args, q.id)
	case "recent":
		query += " AND i.kind IN ('film','episode') AND i.unplayable=''"
		order = "i.added DESC,"
	case "continue":
		query = `SELECT i.id FROM progress p JOIN items i ON i.id=p.item_id WHERE ` + visible +
			` AND p.viewer_id=? AND p.watched=0 AND p.resume>0 AND i.kind IN ('film','episode') AND i.unplayable=''`
		order = "COALESCE(p.last_played,0) DESC,"
		args = append(args, scope.ViewerID)
	case "next":
		query = `
			WITH watched AS (
				SELECT i.id,i.library_id,i.order_group,i.order_number,
					json_extract(i.data,'$.numbering.series_id') AS series,
					row_number() OVER (PARTITION BY json_extract(i.data,'$.numbering.series_id')
						ORDER BY i.order_group DESC,i.order_number DESC,i.id DESC) AS position,
					max(COALESCE(p.watched_at,0)) OVER (PARTITION BY json_extract(i.data,'$.numbering.series_id')) AS activity
				FROM progress p JOIN items i ON i.id=p.item_id
				WHERE ` + visible + " AND " + regular + ` AND p.viewer_id=? AND p.watched
			)
			SELECT i.id FROM watched w JOIN items i ON i.id=(
				SELECT i.id FROM items i WHERE i.active AND ` + regular + `
					AND json_extract(i.data,'$.numbering.series_id')=w.series AND i.library_id=w.library_id
					AND (i.order_group,i.order_number,i.id)>(w.order_group,w.order_number,w.id)
				ORDER BY i.order_group,i.order_number,i.id LIMIT 1
			)
			LEFT JOIN progress p ON p.item_id=i.id AND p.viewer_id=?
			WHERE w.position=1 AND i.unplayable='' AND COALESCE(p.resume,0)=0`
		order = "w.activity DESC,"
		args = append(args, scope.ViewerID, scope.ViewerID)
	}
	var ids []string
	args = append(args, limit, offset)
	err := eachRow(ctx, tx, query+" ORDER BY "+order+"i.id LIMIT ? OFFSET ?", args, func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return dbError(err)
		}
		ids = append(ids, id)
		return nil
	})
	return ids, err
}

func searchKey(folder cases.Caser, s string) string {
	s = norm.NFD.String(folder.String(s))
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, s)
}

func backfillTitles(ctx context.Context, tx *sql.Tx) error {
	type title struct {
		id, name string
	}
	var titles []title
	err := eachRow(ctx, tx, "SELECT id,json_extract(data,'$.title') FROM items", nil, func(rows *sql.Rows) error {
		var t title
		if err := rows.Scan(&t.id, &t.name); err != nil {
			return dbError(err)
		}
		titles = append(titles, t)
		return nil
	})
	if err != nil {
		return err
	}
	folder := cases.Fold()
	for _, t := range titles {
		if _, err := tx.ExecContext(ctx, "UPDATE items SET search_title=?,sort_title=? WHERE id=?",
			searchKey(folder, t.name), folder.String(t.name), t.id); err != nil {
			return dbError(err)
		}
	}
	return nil
}

const leaseLifetime = 10 * time.Minute

func pruneCatalogueHistory(ctx context.Context, tx *sql.Tx, now time.Time) error {
	// Keep an extra second because SQLite records changes at second precision.
	cutoff := now.Add(-leaseLifetime - time.Second).Unix()
	if _, err := tx.ExecContext(ctx, "DELETE FROM item_history WHERE changed<?", cutoff); err != nil {
		return dbError(err)
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM progress_history WHERE changed<?", cutoff)
	return dbError(err)
}

func (s *Store) expireCursors(now time.Time) {
	for _, l := range s.firstPages {
		if !now.Before(l.expires) {
			s.removeLease(l)
		}
	}
}

func (s *Store) removeLease(l *lease) {
	for _, token := range l.cursors {
		delete(s.cursors, token)
	}
	delete(s.firstPages, l.key)
}

func (s *Store) firstPage(scope Scope, q query, limit int, state string, snapshot *string, items []video.Item,
	ids []string, version int64, started time.Time) Page[video.Item] {
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	s.expireCursors(time.Now())
	signature := scope.signature()
	key := video.Revision("lease", []any{scope.DeviceID, signature, q.route, q.id, q.value, limit, snapshot, version, ids})
	l := s.firstPages[key]
	if l == nil {
		const perDevice = 8
		const devicePool = 32
		const controlPool = 8
		poolLimit := devicePool
		isControl := scope.DeviceID == ""
		if isControl {
			poolLimit = controlPool
		}
		var oldest, oldestDevice *lease
		poolCount, deviceCount := 0, 0
		for _, existing := range s.firstPages {
			if (existing.device == "") != isControl {
				continue
			}
			poolCount++
			if oldest == nil || existing.expires.Before(oldest.expires) {
				oldest = existing
			}
			if existing.device == scope.DeviceID {
				deviceCount++
				if oldestDevice == nil || existing.expires.Before(oldestDevice.expires) {
					oldestDevice = existing
				}
			}
		}
		switch {
		case !isControl && deviceCount >= perDevice:
			s.removeLease(oldestDevice)
		case poolCount >= poolLimit:
			s.removeLease(oldest)
		}
		l = &lease{device: scope.DeviceID, scope: signature, query: q, limit: limit, expires: started.Add(leaseLifetime),
			snapshot: snapshot, ids: ids, version: version, key: key, cursors: make(map[int]string)}
		s.firstPages[key] = l
	}
	return s.leasePage(l, 0, items, state)
}

func (s *Store) readCursor(scope Scope, q query, request PageRequest) (cursor, error) {
	token := request.Cursor
	if !strings.HasPrefix(token, "cur_") || len(token) != 28 {
		return cursor{}, video.ErrInvalidCursor
	}
	for _, r := range token[4:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_') {
			return cursor{}, video.ErrInvalidCursor
		}
	}
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	s.expireCursors(time.Now())
	c, ok := s.cursors[token]
	if !ok {
		return cursor{}, video.ErrCursorExpired
	}
	l := c.lease
	if l.device != scope.DeviceID || l.query != q || l.limit != request.Limit {
		return cursor{}, video.ErrInvalidCursor
	}
	if l.scope != scope.signature() {
		return cursor{}, video.ErrCursorExpired
	}
	return c, nil
}

func (s *Store) cursorPage(c cursor, items []video.Item, state string) (Page[video.Item], error) {
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	if s.firstPages[c.lease.key] != c.lease || !time.Now().Before(c.lease.expires) {
		return Page[video.Item]{}, video.ErrCursorExpired
	}
	return s.leasePage(c.lease, c.start, items, state), nil
}

func (s *Store) leasePage(l *lease, start int, items []video.Item, state string) Page[video.Item] {
	p := Page[video.Item]{State: state, Items: items}
	if l.snapshot != nil {
		p.Snapshot = new(*l.snapshot)
	}
	if end := start + len(items); end < len(l.ids) {
		token := l.cursors[end]
		if token == "" {
			token = video.NewID("cur")
			l.cursors[end] = token
			s.cursors[token] = cursor{l, end}
		}
		p.NextCursor = &token
	}
	return finishPage(p)
}
