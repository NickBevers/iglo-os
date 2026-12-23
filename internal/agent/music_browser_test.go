package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func browserFixture(t *testing.T, out string) (*musicBrowser, *[]byte, *httptest.Server) {
	t.Helper()
	var sealed []byte
	account := &musicAccount{
		waiting: map[int]bool{},
		guest:   func(context.Context, int) error { return nil },
		seal: func(_ context.Context, _ int, cookies []byte) error {
			sealed = append([]byte(nil), cookies...)
			return nil
		},
		apply:  func(context.Context, int) (bool, error) { return true, nil },
		retry:  time.Millisecond,
		giveUp: time.Millisecond,
	}
	b := newMusicBrowser(nil, account)
	b.guest = func(context.Context, int) error { return nil }
	b.script = func(_ context.Context, _ int, script string) ([]byte, error) {
		if script == readMusicBrowser {
			return []byte(out), nil
		}
		return []byte("ready\n"), nil
	}
	mux := http.NewServeMux()
	registerMusicBrowser(mux, b)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return b, &sealed, server
}

func post(t *testing.T, url string) (int, string) {
	t.Helper()
	response, err := http.Post(url, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

func TestMusicBrowserSavesOnlyTheYouTubeSignIn(t *testing.T) {
	_, sealed, server := browserFixture(t, "cookies\n"+exportedCookies)
	code, body := post(t, server.URL+"/v1/music/105/youtube-browser/save")
	if code != http.StatusOK || !strings.Contains(body, `"applied":true`) {
		t.Fatalf("save answered %d %q", code, body)
	}
	if strings.Contains(string(*sealed), "example.com") || !strings.Contains(string(*sealed), "LOGIN_INFO") {
		t.Fatalf("sealed the wrong cookies: %q", *sealed)
	}
	if strings.Contains(body, "secret-value") {
		t.Fatal("the answer quotes a cookie")
	}
}

func TestMusicBrowserSaveExplainsWhatIsMissing(t *testing.T) {
	for _, tc := range []struct{ out, want string }{
		{"closed\n", "closed"},
		{"cookies\n# Netscape HTTP Cookie File\n.google.com\tTRUE\t/\tTRUE\t0\tNID\tx\n", "not signed in"},
		{"something else", "Could not read"},
	} {
		_, sealed, server := browserFixture(t, tc.out)
		code, body := post(t, server.URL+"/v1/music/105/youtube-browser/save")
		if code != http.StatusBadRequest || !strings.Contains(body, tc.want) || *sealed != nil {
			t.Fatalf("%q answered %d %q, sealed %q", tc.out, code, body, *sealed)
		}
	}
}

func TestMusicBrowserStartNeedsAnUpdatedContainer(t *testing.T) {
	b, _, server := browserFixture(t, "")
	b.script = func(context.Context, int, string) ([]byte, error) { return []byte("update\n"), nil }
	code, body := post(t, server.URL+"/v1/music/105/youtube-browser")
	if code != http.StatusBadRequest || !strings.Contains(body, "Update Music") {
		t.Fatalf("start answered %d %q", code, body)
	}
}

func TestMusicBrowserViewRelaysTheScreen(t *testing.T) {
	b, _, server := browserFixture(t, "")
	b.view = func(int) *exec.Cmd {
		return exec.Command("sh", "-c", `printf 'RFB 003.008\n'; head -c 4`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/music/105/youtube-browser/view", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for len(got) < 16 {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("got %q: %v", got, err)
		}
		got = append(got, data...)
	}
	if string(got) != "RFB 003.008\nping" {
		t.Fatalf("relayed %q", got)
	}

	b.view = func(int) *exec.Cmd { return exec.Command("true") }
	_, response, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/music/105/youtube-browser/view", nil)
	if err == nil || response == nil || response.StatusCode != http.StatusConflict {
		t.Fatalf("a closed browser opened a view: %v", err)
	}
}
