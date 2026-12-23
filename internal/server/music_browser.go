package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/coder/websocket"

	"iglo/internal/agent"
)

// The sign in browser of Music runs in the Music container. The page shows
// its screen over a websocket that the manager relays to the host agent.
// The cookies stay on the host: saving seals them there.
type musicBrowserApps interface {
	StartMusicBrowser(context.Context) error
	StopMusicBrowser(context.Context) error
	SaveMusicBrowser(context.Context) (agent.MusicAccountResult, error)
	OpenMusicBrowser(context.Context) (*websocket.Conn, error)
}

// maxMusicBrowserMessage covers the agent's VNC chunks of 32 KiB.
const maxMusicBrowserMessage = 64 << 10

func (s *server) musicBrowserApps(w http.ResponseWriter) (musicBrowserApps, bool) {
	w.Header().Set("Cache-Control", "no-store")
	a, ok := s.Apps.(musicBrowserApps)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Update Iglo-OS to sign in with a browser.")
	}
	return a, ok
}

func (s *server) musicBrowserError(w http.ResponseWriter, err error) {
	var message agent.ErrMusicAccount
	if errors.As(err, &message) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.writeAppsResult(w, err, 0)
}

func (s *server) musicBrowser(w http.ResponseWriter, r *http.Request) {
	a, ok := s.musicBrowserApps(w)
	if !ok {
		return
	}
	var err error
	if r.Method == http.MethodDelete {
		err = a.StopMusicBrowser(r.Context())
	} else {
		err = a.StartMusicBrowser(r.Context())
		if err == nil {
			s.Logger.Info("music sign in browser opened", "client", clientIP(r))
			if s.Notify != nil {
				s.Notify(s.Background, "🔑 The YouTube sign in browser of Music opened from "+clientIP(r))
			}
		}
	}
	if err != nil {
		s.musicBrowserError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) saveMusicBrowser(w http.ResponseWriter, r *http.Request) {
	a, ok := s.musicBrowserApps(w)
	if !ok {
		return
	}
	result, err := a.SaveMusicBrowser(r.Context())
	if err != nil {
		s.musicBrowserError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// viewMusicBrowser relays the screen. websocket.Accept only allows the
// page's own origin, so another site can't open it with the user's session.
func (s *server) viewMusicBrowser(w http.ResponseWriter, r *http.Request) {
	a, ok := s.musicBrowserApps(w)
	if !ok {
		return
	}
	upstream, err := a.OpenMusicBrowser(r.Context())
	if err != nil {
		s.musicBrowserError(w, err)
		return
	}
	defer upstream.CloseNow()
	upstream.SetReadLimit(maxMusicBrowserMessage)

	browser, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer browser.CloseNow()
	browser.SetReadLimit(maxMusicBrowserMessage)
	s.Logger.Info("music sign in browser shown", "client", clientIP(r))
	defer s.Logger.Info("music sign in browser view closed")

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		relay(ctx, upstream, browser)
	}()
	relay(ctx, browser, upstream)
	browser.Close(websocket.StatusNormalClosure, "")
	upstream.Close(websocket.StatusNormalClosure, "")
}
