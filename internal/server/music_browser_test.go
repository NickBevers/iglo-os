package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"iglo/internal/agent"
)

type browserApps struct {
	Apps
	started, stopped int
	saveErr          error
	screen           *httptest.Server
}

func (a *browserApps) StartMusicBrowser(context.Context) error { a.started++; return nil }
func (a *browserApps) StopMusicBrowser(context.Context) error  { a.stopped++; return nil }
func (a *browserApps) SaveMusicBrowser(context.Context) (agent.MusicAccountResult, error) {
	return agent.MusicAccountResult{Applied: true}, a.saveErr
}
func (a *browserApps) OpenMusicBrowser(ctx context.Context) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(a.screen.URL, "http"), nil)
	return conn, err
}

func TestMusicBrowserRoutes(t *testing.T) {
	// The fake screen sends a greeting and echoes what it gets.
	screen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.Write(r.Context(), websocket.MessageBinary, []byte("RFB 003.008\n"))
		_, data, err := conn.Read(r.Context())
		if err == nil {
			conn.Write(r.Context(), websocket.MessageBinary, data)
		}
	}))
	defer screen.Close()
	fake := &browserApps{screen: screen}
	server, _ := newTestServerWithOptions(t, func(options *Options) { options.Apps = fake })

	response := request(t, http.MethodPost, server.URL+"/api/music/youtube-browser", "", nil)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || fake.started != 0 {
		t.Fatal("opened the browser without a session", response.Status)
	}
	cookie := login(t, server)
	response = request(t, http.MethodPost, server.URL+"/api/music/youtube-browser", "", cookie)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent || fake.started != 1 {
		t.Fatal("start", response.Status)
	}
	response = request(t, http.MethodPost, server.URL+"/api/music/youtube-browser/save", "", cookie)
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), `"applied":true`) {
		t.Fatal("save", response.Status, string(body))
	}
	fake.saveErr = agent.ErrMusicAccount("The browser is not signed in to YouTube. Open it again and sign in first.")
	response = request(t, http.MethodPost, server.URL+"/api/music/youtube-browser/save", "", cookie)
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "not signed in") {
		t.Fatal("a failed save", response.Status, string(body))
	}
	response = request(t, http.MethodDelete, server.URL+"/api/music/youtube-browser", "", cookie)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent || fake.stopped != 1 {
		t.Fatal("stop", response.Status)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/music/youtube-browser/view", nil); err == nil {
		t.Fatal("showed the screen without a session")
	}
	header := http.Header{"Cookie": {cookie.String()}}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/music/youtube-browser/view", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if _, data, err := conn.Read(ctx); err != nil || string(data) != "RFB 003.008\n" {
		t.Fatalf("greeting %q %v", data, err)
	}
	conn.Write(ctx, websocket.MessageBinary, []byte("hello"))
	if _, data, err := conn.Read(ctx); err != nil || string(data) != "hello" {
		t.Fatalf("echo %q %v", data, err)
	}
}
