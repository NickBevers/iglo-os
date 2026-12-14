package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"strings"
	"time"

	"iglo/internal/video"
)

type Viewer struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	LibraryIDs []string `json:"library_ids"`
}

type Device struct {
	ID        string     `json:"id"`
	Label     string     `json:"label"`
	ViewerID  string     `json:"viewer_id"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

// SaveViewer creates a viewer for an empty id or replaces their current grants.
func (s *Store) SaveViewer(ctx context.Context, id, label string, libraries []string) (Viewer, error) {
	if strings.TrimSpace(label) == "" {
		return Viewer{}, video.ErrInvalidRequest
	}
	create := id == ""
	if create {
		id = video.NewID("vwr")
	}
	var viewer Viewer
	err := s.write(ctx, func(tx *sql.Tx) error {
		if create {
			if _, err := tx.ExecContext(ctx, "INSERT INTO viewers(id,label) VALUES(?,?)", id, label); err != nil {
				return dbError(err)
			}
		} else {
			row, err := tx.ExecContext(ctx, "UPDATE viewers SET label=? WHERE id=?", label, id)
			if err != nil {
				return dbError(err)
			}
			n, err := row.RowsAffected()
			if err != nil {
				return dbError(err)
			}
			if n == 0 {
				return video.ErrNotFound
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM viewer_libraries WHERE viewer_id=?", id); err != nil {
			return dbError(err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO viewer_libraries(viewer_id,library_id)
			SELECT ?,id FROM libraries WHERE configured AND id IN (SELECT value FROM json_each(?))
		`, id, encode(libraries)); err != nil {
			return dbError(err)
		}
		// Dropped grants close the viewer's sessions even if access is restored later.
		if _, err := tx.ExecContext(ctx, `
			UPDATE play_sessions SET closed=?,close_reason='scope_changed'
			WHERE viewer_id=? AND closed IS NULL AND item_id IN (
				SELECT i.id FROM items i WHERE NOT EXISTS(
					SELECT 1 FROM viewer_libraries g WHERE g.viewer_id=? AND g.library_id=i.library_id
				)
			)
		`, stamp(time.Now()), id, id); err != nil {
			return dbError(err)
		}
		rows, err := readViewers(ctx, tx, " WHERE v.id=?", id)
		if err != nil {
			return err
		}
		viewer = rows[0]
		return nil
	})
	return viewer, err
}

func readViewers(ctx context.Context, tx *sql.Tx, filter string, args ...any) ([]Viewer, error) {
	result := []Viewer{}
	err := eachRow(ctx, tx, `
		SELECT v.id,v.label,(
			SELECT json_group_array(g.library_id ORDER BY g.library_id) FROM viewer_libraries g
			JOIN libraries l ON l.id=g.library_id WHERE g.viewer_id=v.id AND l.configured
		) FROM viewers v
	`+filter+" ORDER BY v.label COLLATE NOCASE,v.id", args, func(rows *sql.Rows) error {
		var v Viewer
		var libraries string
		if err := rows.Scan(&v.ID, &v.Label, &libraries); err != nil {
			return dbError(err)
		}
		if err := decode(libraries, &v.LibraryIDs); err != nil {
			return err
		}
		result = append(result, v)
		return nil
	})
	return result, err
}

func (s *Store) Viewers(ctx context.Context) ([]Viewer, error) {
	var result []Viewer
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = readViewers(ctx, tx, "")
		return err
	})
	return result, err
}

// CatalogueScope grants a control read the selected viewer's current library
// grants. An empty viewer grants all configured libraries without watch state.
func (s *Store) CatalogueScope(ctx context.Context, viewerID string) (Scope, error) {
	scope := Scope{ViewerID: viewerID}
	err := s.read(ctx, func(tx *sql.Tx) error {
		if viewerID == "" {
			return eachRow(ctx, tx, "SELECT id FROM libraries WHERE configured ORDER BY id", nil, func(row *sql.Rows) error {
				var id string
				if err := row.Scan(&id); err != nil {
					return dbError(err)
				}
				scope.LibraryIDs = append(scope.LibraryIDs, id)
				return nil
			})
		}
		viewers, err := readViewers(ctx, tx, " WHERE v.id=?", viewerID)
		if err != nil {
			return err
		}
		if len(viewers) == 0 {
			return video.ErrNotFound
		}
		scope.LibraryIDs = viewers[0].LibraryIDs
		return nil
	})
	return scope, err
}

func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	result := []Device{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		return eachRow(ctx, tx, "SELECT id,label,viewer_id,created,revoked FROM devices ORDER BY created,id",
			nil, func(rows *sql.Rows) error {
				d, err := readDevice(rows)
				if err != nil {
					return err
				}
				result = append(result, d)
				return nil
			})
	})
	return result, err
}

func readDevice(row interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var created int64
	var revoked sql.NullInt64
	err := row.Scan(&d.ID, &d.Label, &d.ViewerID, &created, &revoked)
	d.CreatedAt, d.RevokedAt = instant(created), timePtr(revoked)
	return d, dbError(err)
}

func (s *Store) RevokeDevice(ctx context.Context, id string) (Device, error) {
	var device Device
	err := s.write(ctx, func(tx *sql.Tx) error {
		now := stamp(time.Now())
		_, err := tx.ExecContext(ctx, "UPDATE devices SET revoked=? WHERE id=? AND revoked IS NULL", now, id)
		if err != nil {
			return dbError(err)
		}
		device, err = readDevice(tx.QueryRowContext(ctx, "SELECT id,label,viewer_id,created,revoked FROM devices WHERE id=?", id))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE play_sessions SET closed=?,close_reason='revoked' WHERE device_id=? AND closed IS NULL
		`, now, id)
		return dbError(err)
	})
	return device, err
}

// Authenticate uses a SHA-256 token hash and returns the current effective grants.
func (s *Store) Authenticate(ctx context.Context, hash [32]byte) (Scope, error) {
	var scope Scope
	var revoked sql.NullInt64
	var libraries string
	err := s.reader.QueryRowContext(ctx, `
		SELECT d.id,d.viewer_id,d.revoked,(
			SELECT json_group_array(g.library_id ORDER BY g.library_id)
			FROM device_libraries g
			JOIN viewer_libraries v ON v.library_id=g.library_id AND v.viewer_id=d.viewer_id
			JOIN libraries l ON l.id=g.library_id
			WHERE g.device_id=d.id AND l.configured
		) FROM devices d WHERE d.token_hash=?
	`, hash[:]).Scan(&scope.DeviceID, &scope.ViewerID, &revoked, &libraries)
	if errors.Is(err, sql.ErrNoRows) {
		return Scope{}, video.ErrUnauthorized
	}
	if err != nil {
		return Scope{}, dbError(err)
	}
	if revoked.Valid {
		return Scope{}, video.ErrDeviceRevoked
	}
	err = decode(libraries, &scope.LibraryIDs)
	return scope, err
}

type Pairing struct {
	ID        string
	Label     string
	SourceIP  string
	Code      string
	CreatedAt time.Time
	ExpiresAt time.Time
	ViewerID  string
	DeviceID  string
	Status    string
}

// CreatePairing stores a hash, reserves a code and enforces the live challenge caps.
func (s *Store) CreatePairing(ctx context.Context, label, sourceIP, code string, secretHash [32]byte) (Pairing, error) {
	if label == "" || sourceIP == "" || code == "" {
		return Pairing{}, video.ErrInvalidRequest
	}
	now := time.Now().UTC()
	p := Pairing{ID: video.NewID("pair"), Label: label, SourceIP: sourceIP, Code: code, CreatedAt: now,
		ExpiresAt: now.Add(5 * time.Minute), Status: "pending"}
	err := s.write(ctx, func(tx *sql.Tx) error {
		var global, source, matchingCode int
		err := tx.QueryRowContext(ctx, `
			SELECT count(*),COALESCE(sum(source_ip=?),0),COALESCE(sum(code=?),0)
			FROM pairing_challenges WHERE expires>? AND NOT exchanged
		`, sourceIP, code, stamp(now)).Scan(&global, &source, &matchingCode)
		if err != nil {
			return dbError(err)
		}
		if global >= 5 || source >= 2 {
			return video.ErrRateLimited
		}
		if matchingCode != 0 {
			return video.ErrPairingConflict
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO pairing_challenges(id,label,source_ip,code,secret_hash,created,expires) VALUES(?,?,?,?,?,?,?)
		`, p.ID, label, sourceIP, code, secretHash[:], stamp(p.CreatedAt), stamp(p.ExpiresAt))
		return dbError(err)
	})
	return p, err
}

const readPairingSQL = `
	SELECT id,label,source_ip,code,created,expires,COALESCE(viewer_id,''),COALESCE(device_id,''),exchanged,secret_hash
	FROM pairing_challenges
`

func readPairing(row interface{ Scan(...any) error }) (Pairing, []byte, error) {
	var p Pairing
	var hash []byte
	var created, expires int64
	var exchanged bool
	err := row.Scan(&p.ID, &p.Label, &p.SourceIP, &p.Code, &created, &expires, &p.ViewerID, &p.DeviceID, &exchanged, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil, video.ErrPairingNotFound
	}
	if err != nil {
		return p, nil, dbError(err)
	}
	p.CreatedAt, p.ExpiresAt = instant(created), instant(expires)
	switch {
	case exchanged:
		p.Status = "exchanged"
	case p.ViewerID != "":
		p.Status = "approved"
	default:
		p.Status = "pending"
	}
	return p, hash, nil
}

func (s *Store) PendingPairings(ctx context.Context) ([]Pairing, error) {
	result := []Pairing{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		return eachRow(ctx, tx, readPairingSQL+" WHERE viewer_id IS NULL AND expires>? ORDER BY created,id",
			[]any{stamp(time.Now())}, func(rows *sql.Rows) error {
				p, _, err := readPairing(rows)
				if err == nil {
					result = append(result, p)
				}
				return err
			})
	})
	return result, err
}

func (s *Store) ApprovePairing(ctx context.Context, id, code, viewer string) (Pairing, error) {
	var p Pairing
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		p, _, err = readPairing(tx.QueryRowContext(ctx, readPairingSQL+" WHERE id=?", id))
		if err != nil {
			return err
		}
		if p.Code != code {
			return video.ErrPairingNotFound
		}
		if !time.Now().Before(p.ExpiresAt) {
			return video.ErrPairingExpired
		}
		if p.ViewerID != "" {
			if p.ViewerID != viewer {
				return video.ErrPairingConflict
			}
			if p.Status == "exchanged" {
				device, err := readDevice(tx.QueryRowContext(ctx, "SELECT id,label,viewer_id,created,revoked FROM devices WHERE id=?", p.DeviceID))
				if err != nil {
					return err
				}
				if device.RevokedAt != nil {
					return video.ErrPairingConflict
				}
			}
			return nil
		}
		if err := tx.QueryRowContext(ctx, "SELECT id FROM viewers WHERE id=?", viewer).Scan(&p.ViewerID); err != nil {
			return dbError(err)
		}
		p.DeviceID, p.Status = video.NewID("dev"), "approved"
		if _, err := tx.ExecContext(ctx, "UPDATE pairing_challenges SET viewer_id=?,device_id=? WHERE id=?", viewer, p.DeviceID, id); err != nil {
			return dbError(err)
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO pairing_libraries(pairing_id,library_id)
			SELECT ?,v.library_id FROM viewer_libraries v JOIN libraries l ON l.id=v.library_id
			WHERE v.viewer_id=? AND l.configured
		`, id, viewer)
		return dbError(err)
	})
	return p, err
}

func checkProof(p Pairing, stored []byte, proof [32]byte) error {
	if subtle.ConstantTimeCompare(stored, proof[:]) != 1 {
		return video.ErrPairingNotFound
	}
	if !time.Now().Before(p.ExpiresAt) {
		return video.ErrPairingExpired
	}
	return nil
}

func (s *Store) PollPairing(ctx context.Context, id string, proof [32]byte) (Pairing, error) {
	p, hash, err := readPairing(s.reader.QueryRowContext(ctx, readPairingSQL+" WHERE id=?", id))
	if err != nil {
		return Pairing{}, err
	}
	if err := checkProof(p, hash, proof); err != nil {
		return Pairing{}, err
	}
	return p, nil
}

// ExchangePairing commits one device. The caller derives the same token on a retry.
func (s *Store) ExchangePairing(ctx context.Context, id string, proof, tokenHash [32]byte) (Device, error) {
	var result Device
	err := s.write(ctx, func(tx *sql.Tx) error {
		p, hash, err := readPairing(tx.QueryRowContext(ctx, readPairingSQL+" WHERE id=?", id))
		if err != nil {
			return err
		}
		if err := checkProof(p, hash, proof); err != nil {
			return err
		}
		switch p.Status {
		case "pending":
			return video.ErrPairingPending
		case "exchanged":
			var stored []byte
			if err := tx.QueryRowContext(ctx, "SELECT token_hash FROM devices WHERE id=?", p.DeviceID).Scan(&stored); err != nil {
				return dbError(err)
			}
			if subtle.ConstantTimeCompare(stored, tokenHash[:]) != 1 {
				return video.ErrPairingConflict
			}
		case "approved":
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO devices(id,label,viewer_id,token_hash,created) VALUES(?,?,?,?,?)
			`, p.DeviceID, p.Label, p.ViewerID, tokenHash[:], stamp(time.Now())); err != nil {
				return dbError(err)
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO device_libraries(device_id,library_id)
				SELECT ?,library_id FROM pairing_libraries WHERE pairing_id=?
			`, p.DeviceID, id); err != nil {
				return dbError(err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE pairing_challenges SET exchanged=1 WHERE id=?", id); err != nil {
				return dbError(err)
			}
		}
		result, err = readDevice(tx.QueryRowContext(ctx, "SELECT id,label,viewer_id,created,revoked FROM devices WHERE id=?", p.DeviceID))
		if err == nil && result.RevokedAt != nil {
			return video.ErrPairingConflict
		}
		return err
	})
	return result, err
}

func (s *Store) PrunePairings(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM pairing_challenges WHERE expires<?", stamp(before))
	return dbError(err)
}
