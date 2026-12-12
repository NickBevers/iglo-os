package api

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

type assignedDevice struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	ViewerID   string   `json:"viewer_id"`
	LibraryIDs []string `json:"library_ids"`
}

type deviceRow struct {
	assignedDevice
	PairedAt  time.Time  `json:"paired_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

func (s *Server) deviceRow(r *request, d store.Device) (deviceRow, error) {
	ids, err := s.catalogue.grants(r.Context(), d.ID, false)
	return deviceRow{assignedDevice{d.ID, d.Label, d.ViewerID, ids}, d.CreatedAt.UTC(), d.RevokedAt}, err
}

func (s *Server) pending(r *request) error {
	rows, err := s.store.PendingPairings(r.Context())
	if err != nil {
		return err
	}
	type pendingRow struct {
		ID     string `json:"pairing_id"`
		Code   string `json:"code"`
		Label  string `json:"device_label"`
		Source string `json:"source_ip"`
		Age    int64  `json:"age_seconds"`
	}
	items := make([]pendingRow, 0, len(rows))
	for _, row := range rows {
		items = append(items, pendingRow{row.ID, row.Code, row.Label, row.SourceIP, int64(time.Since(row.CreatedAt) / time.Second)})
	}
	r.json(200, map[string]any{"items": items})
	return nil
}

func (s *Server) approve(r *request) error {
	ip := sourceKey(r.Request)
	if retry := s.approvals.blocked(ip, 5); retry != 0 {
		r.retryAfter = retry
		return video.ErrRateLimited
	}
	var body struct {
		ID       string `json:"pairing_id"`
		Code     string `json:"code"`
		ViewerID string `json:"viewer_id"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if !validID(body.ID) || !validID(body.ViewerID) || len(body.Code) != 6 || strings.Trim(body.Code, "0123456789") != "" {
		return video.ErrInvalidRequest
	}
	pair, err := s.store.ApprovePairing(r.Context(), body.ID, body.Code, body.ViewerID)
	if err != nil {
		if errors.Is(err, video.ErrPairingNotFound) || errors.Is(err, video.ErrPairingExpired) ||
			errors.Is(err, video.ErrPairingConflict) || errors.Is(err, video.ErrNotFound) {
			return r.limit(&s.approvals, ip, 5, time.Minute, err)
		}
		return err
	}
	ids, err := s.catalogue.grants(r.Context(), pair.ID, true)
	if err != nil {
		return err
	}
	viewers, err := s.store.Viewers(r.Context())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(viewers, func(v store.Viewer) bool { return v.ID == pair.ViewerID })
	if i < 0 {
		return video.ErrNotFound
	}
	r.json(200, map[string]any{
		"status": "approved", "pairing_id": pair.ID,
		"device": assignedDevice{pair.DeviceID, pair.Label, pair.ViewerID, ids},
		"viewer": viewers[i],
	})
	return nil
}

func (s *Server) viewers(r *request) error {
	items, err := s.store.Viewers(r.Context())
	if err == nil {
		if items == nil {
			items = []store.Viewer{}
		}
		r.json(200, map[string]any{"items": items})
	}
	return err
}

func (s *Server) saveViewer(r *request) error {
	var body struct {
		ID         *string  `json:"id"`
		Label      string   `json:"label"`
		LibraryIDs []string `json:"library_ids"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	label := strings.TrimSpace(body.Label)
	if label == "" || utf8.RuneCountInString(label) > 64 || body.LibraryIDs == nil {
		return video.ErrInvalidRequest
	}
	var id string
	if body.ID != nil {
		id = *body.ID
		if !validID(id) {
			return video.ErrNotFound
		}
	}

	libraries, err := s.store.LibraryStatus(r.Context())
	if err != nil {
		return err
	}
	available := make(map[string]bool, len(libraries))
	for _, library := range libraries {
		available[library.ID] = true
	}
	for _, libraryID := range body.LibraryIDs {
		if !available[libraryID] {
			return video.ErrInvalidRequest
		}
		delete(available, libraryID)
	}

	viewer, err := s.store.SaveViewer(r.Context(), id, label, body.LibraryIDs)
	if err == nil {
		r.json(200, map[string]any{"viewer": viewer})
	}
	return err
}

func (s *Server) devices(r *request) error {
	rows, err := s.store.Devices(r.Context())
	if err != nil {
		return err
	}
	items := make([]deviceRow, 0, len(rows))
	for _, row := range rows {
		item, err := s.deviceRow(r, row)
		if err != nil {
			return err
		}
		items = append(items, item)
	}
	r.json(200, map[string]any{"items": items})
	return nil
}

func (s *Server) revoke(r *request) error {
	id := r.PathValue("device_id")
	s.mutation.Lock()
	d, err := s.store.RevokeDevice(r.Context(), id)
	if err == nil {
		for sessionID, media := range s.sessions {
			if media.deviceID == id {
				s.release(sessionID)
			}
		}
	}
	s.mutation.Unlock()
	if err != nil {
		return err
	}
	row, err := s.deviceRow(r, d)
	if err == nil {
		r.json(200, map[string]any{"device": row})
	}
	return err
}

func (s *Server) rescan(r *request) error {
	if id := s.scanner.RequestIfActive(); id != "" {
		r.json(202, map[string]string{"scan_id": id, "status": "queued"})
		return nil
	}
	libraries, err := s.store.LibraryStatus(r.Context())
	if err != nil {
		return err
	}
	for _, library := range libraries {
		root, err := s.store.ResolveLibrary(r.Context(), library.ID)
		if err != nil {
			var unavailable video.Unavailable
			if errors.As(err, &unavailable) {
				s.scanner.Request()
			}
			return err
		}
		root.Close()
	}
	id := s.scanner.Request()
	r.json(202, map[string]string{"scan_id": id, "status": "queued"})
	return nil
}

func (s *Server) status(r *request) error {
	libraries, err := s.store.LibraryStatus(r.Context())
	if err != nil {
		return err
	}
	snapshot, err := s.catalogue.snapshot(r.Context())
	if err != nil {
		return err
	}
	state := "empty"
	var reason any
	for _, library := range libraries {
		if library.State == "unavailable" {
			state, reason = "unavailable", library.Reason
			break
		}
		if library.State == "scanning" {
			state = "scanning"
		} else if library.ItemCount > 0 && state == "empty" {
			state = "ok"
		}
	}
	var active, last any
	if id, started := s.scanner.Active(); id != "" {
		active = map[string]any{"id": id, "status": "running", "started_at": started.UTC()}
		if state != "unavailable" {
			state = "scanning"
		}
	}
	result, err := s.scanner.Last(r.Context())
	if err != nil {
		return err
	}
	if result != nil {
		var scanReason any
		if result.Reason != "" {
			scanReason = result.Reason
		}
		last = map[string]any{
			"id": result.ID, "outcome": result.Outcome, "reason": scanReason,
			"started_at": result.StartedAt.UTC(), "finished_at": result.FinishedAt.UTC(),
		}
	}
	r.json(200, map[string]any{
		"state": state, "reason": reason, "libraries": libraries, "snapshot": snapshot,
		"active_scan": active, "last_scan": last,
		"share": map[string]string{"id": s.shareID, "label": s.shareLabel, "access": "read_only"},
	})
	return nil
}
