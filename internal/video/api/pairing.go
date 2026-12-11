package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"iglo/internal/video"
	"iglo/internal/video/store"
)

const pollAfter = 2

type pairingReply struct {
	State     string    `json:"state,omitempty"`
	Status    string    `json:"status"`
	ID        string    `json:"pairing_id"`
	Code      string    `json:"code,omitempty"`
	Secret    string    `json:"pairing_secret,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	PollAfter int       `json:"poll_after_seconds,omitempty"`
}

func pairingStatus(p store.Pairing) pairingReply {
	reply := pairingReply{ID: p.ID, Status: p.Status, ExpiresAt: p.ExpiresAt.UTC()}
	if p.Status == "pending" {
		reply.State, reply.PollAfter = "pairing_pending", pollAfter
	}
	return reply
}

func (s *Server) pairStart(r *request) error {
	if err := r.limit(&s.starts, sourceKey(r.Request), 5, time.Minute, nil); err != nil {
		return err
	}
	var body struct {
		Label string `json:"device_label"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	label := strings.TrimSpace(body.Label)
	if label == "" || utf8.RuneCountInString(label) > 80 || strings.ContainsFunc(label, unicode.IsControl) {
		return video.ErrInvalidRequest
	}
	secret := video.NewID("proof")
	hash := sha256.Sum256([]byte(secret))
	for range 8 {
		code, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return err
		}
		pair, err := s.store.CreatePairing(r.Context(), label, sourceIP(r.Request), fmt.Sprintf("%06d", code.Int64()), hash)
		if errors.Is(err, video.ErrPairingConflict) {
			continue
		}
		if err != nil {
			if errors.Is(err, video.ErrRateLimited) {
				r.retryAfter = pollAfter
			}
			return err
		}
		reply := pairingStatus(pair)
		reply.Code, reply.Secret = pair.Code, secret
		r.json(201, reply)
		return nil
	}
	return video.ErrRateLimited
}

func (s *Server) pairProof(exchange bool) handler {
	return func(r *request) error {
		if err := r.limit(&s.proofs, sourceKey(r.Request), 75, time.Minute, nil); err != nil {
			return err
		}
		var body struct {
			ID     string `json:"pairing_id"`
			Secret string `json:"pairing_secret"`
		}
		if err := readBody(r, &body); err != nil {
			return err
		}
		if body.ID == "" || body.Secret == "" {
			return video.ErrInvalidRequest
		}
		proof := sha256.Sum256([]byte(body.Secret))
		if !exchange {
			pair, err := s.store.PollPairing(r.Context(), body.ID, proof)
			if err == nil {
				r.json(200, pairingStatus(pair))
			}
			return err
		}
		mac := hmac.New(sha256.New, s.pairingKey[:])
		mac.Write([]byte("iglo video device token v1\x00" + body.ID + "\x00"))
		mac.Write(proof[:])
		token := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		dev, err := s.store.ExchangePairing(r.Context(), body.ID, proof, sha256.Sum256([]byte(token)))
		if err != nil {
			return err
		}
		ids, err := s.catalogue.grants(r.Context(), dev.ID, false)
		if err == nil {
			r.json(200, map[string]any{
				"device_id": dev.ID, "viewer_id": dev.ViewerID, "library_ids": ids,
				"token": token, "token_type": "Bearer",
			})
		}
		return err
	}
}
