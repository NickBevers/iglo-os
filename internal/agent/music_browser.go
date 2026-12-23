package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// The sign in browser of Music is a Chromium in the Music container, on a
// virtual screen that x11vnc shares on a Unix socket
// (deploy/stacks/music/youtube-browser). The page shows that screen through
// the manager and this agent, which connects to the socket with pct exec.
// Nothing listens on the network. Saving closes Chromium, lets yt-dlp export
// its cookies, and seals them like a pasted export. The cookies stay in the
// agent: no route returns them, and errors never quote them.

const (
	maxMusicBrowserViews = 2
	maxMusicBrowserInput = 64 << 10
	// A Google sign in export is a few KiB. CleanYouTubeCookies checks the
	// size again.
	maxMusicBrowserExport = 1 << 20
)

// startMusicBrowser prints "update" when the Music container has no sign in
// browser yet, and "ready" once its screen can be shared.
const startMusicBrowser = `if ! systemctl cat iglo-music-browser.service >/dev/null 2>&1; then echo update; exit 0; fi
systemctl start iglo-music-browser.service
for _ in $(seq 1 60); do
    if [[ -S /run/iglo-music-browser/vnc.sock ]] && pgrep -r R,S,D -u iglo-music-browser -x chromium >/dev/null; then
        sleep 1
        if pgrep -r R,S,D -u iglo-music-browser -x chromium >/dev/null; then echo ready; exit 0; fi
    fi
    sleep 0.25
done
systemctl stop iglo-music-browser.service
echo "The sign in browser did not start." >&2
exit 1`

const stopMusicBrowser = `systemctl stop iglo-music-browser.service 2>/dev/null || true`

// readMusicBrowser closes Chromium, so it writes its cookies to its profile,
// and prints "cookies" and the yt-dlp export of them. Chromium writes new
// cookies about every 30 seconds, and a SIGTERM skips the last write, so a
// sign in just before Save was lost. Closing its window with Ctrl+Shift+W
// through the screen's own keyboard makes it quit normally and write them,
// checked on the live Music guest on 2026-12-23.
// SIGTERM stays as the fallback. A closed Chromium stays a zombie under
// x11vnc, so the checks look only at running processes. yt-dlp 2026.12.12 reads
// the Chromium profile with --cookies-from-browser and writes the cookie file
// when it closes. A file URL keeps it off the network. Checked 2026-12-23 on
// Debian 13 with Chromium 156. The browser stops either way, which removes
// the profile and the export from the tmpfs. It prints "closed" when the
// browser is not open.
const readMusicBrowser = `dir=/run/iglo-music-browser
trap 'systemctl stop iglo-music-browser.service 2>/dev/null || true' EXIT
if [[ ! -d "$dir/profile" ]]; then echo closed; exit 0; fi
running() { pgrep -r R,S,D -u iglo-music-browser -x chromium >/dev/null; }
for _ in $(seq 1 5); do
    running || break
    # The X socket is in the service's private /tmp.
    pid=$(systemctl show -p MainPID --value iglo-music-browser.service)
    [[ "$pid" =~ ^[1-9][0-9]*$ ]] || break
    nsenter --target "$pid" --mount -- runuser -u iglo-music-browser -- env DISPLAY=:9 XAUTHORITY="$dir/Xauthority" \
        xdotool key --clearmodifiers ctrl+shift+w >/dev/null 2>&1 || true
    for _ in $(seq 1 12); do
        running || break
        sleep 0.25
    done
done
if running; then
    pkill -TERM -u iglo-music-browser -x chromium || true
    for _ in $(seq 1 40); do
        running || break
        sleep 0.25
    done
    pkill -KILL -u iglo-music-browser -x chromium || true
fi
out="$dir/export.txt"
runuser -u iglo-music-browser -- env HOME="$dir" /usr/local/bin/yt-dlp --ignore-config --no-cache-dir \
    --cookies-from-browser "chromium:$dir/profile" --cookies "$out" \
    --enable-file-urls --skip-download --quiet --no-warnings file:///dev/null >/dev/null 2>&1 || true
if [[ ! -s "$out" ]]; then echo "Could not read the sign in from the browser." >&2; exit 1; fi
echo cookies
cat "$out"`

// ErrMusicBrowserUpdate is a Music container from before the sign in browser.
var ErrMusicBrowserUpdate = ErrMusicAccount("Update Music from Apps first. This Music container has no sign in browser yet.")

// ErrMusicBrowserClosed is a save or a view without an open browser.
var ErrMusicBrowserClosed = ErrMusicAccount("The sign in browser is closed. Open it again.")

type musicBrowser struct {
	Logger  *slog.Logger
	account *musicAccount
	guest   func(ctx context.Context, vmid int) error
	// script runs a constant script in the Music container and returns stdout.
	script func(ctx context.Context, vmid int, script string) ([]byte, error)
	// view connects stdin and stdout to the shared screen of the browser.
	view func(vmid int) *exec.Cmd

	mu    sync.Mutex
	views int
	// saving holds one save at a time per container.
	saving sync.Mutex
}

func newMusicBrowser(logger *slog.Logger, account *musicAccount) *musicBrowser {
	return &musicBrowser{
		Logger:  logger,
		account: account,
		guest: func(ctx context.Context, vmid int) error {
			return workerGuest(ctx, MusicApp, vmid)
		},
		script: func(ctx context.Context, vmid int, script string) ([]byte, error) {
			cmd := musicGuestCommand(ctx, vmid, script)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				return nil, err
			}
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			out, readErr := io.ReadAll(io.LimitReader(stdout, maxMusicBrowserExport+1))
			io.Copy(io.Discard, stdout)
			if err := cmd.Wait(); err != nil {
				return nil, err
			}
			if readErr != nil || len(out) > maxMusicBrowserExport {
				return nil, errors.New("the browser export is too large")
			}
			return out, nil
		},
		view: func(vmid int) *exec.Cmd {
			return exec.Command("pct", "exec", strconv.Itoa(vmid), "--",
				"socat", "STDIO", "UNIX-CONNECT:/run/iglo-music-browser/vnc.sock")
		},
	}
}

func (b *musicBrowser) start(ctx context.Context, vmid int) error {
	if err := b.guest(ctx, vmid); err != nil {
		return err
	}
	b.saving.Lock()
	defer b.saving.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := b.script(ctx, vmid, startMusicBrowser)
	if err != nil {
		return errors.New("The sign in browser did not start.")
	}
	if strings.TrimSpace(string(out)) == "update" {
		return ErrMusicBrowserUpdate
	}
	return nil
}

func (b *musicBrowser) stop(ctx context.Context, vmid int) error {
	if err := b.guest(ctx, vmid); err != nil {
		return err
	}
	// A save closes the browser itself. Waiting for it keeps a stop from
	// ending the export halfway.
	b.saving.Lock()
	defer b.saving.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := b.script(ctx, vmid, stopMusicBrowser); err != nil {
		return errors.New("could not close the sign in browser")
	}
	return nil
}

// save reads the cookies of the browser and seals them as the account.
func (b *musicBrowser) save(ctx context.Context, vmid int) (bool, error) {
	if err := b.guest(ctx, vmid); err != nil {
		return false, err
	}
	b.saving.Lock()
	defer b.saving.Unlock()
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	out, err := b.script(read, vmid, readMusicBrowser)
	if err != nil {
		return false, ErrMusicAccount("Could not read the sign in from the browser. Open it and try again.")
	}
	kind, export, _ := bytes.Cut(out, []byte("\n"))
	switch string(kind) {
	case "closed":
		return false, ErrMusicBrowserClosed
	case "cookies":
	default:
		return false, ErrMusicAccount("Could not read the sign in from the browser. Open it and try again.")
	}
	cookies, err := CleanYouTubeCookies(export)
	clear(export)
	if err != nil {
		return false, ErrMusicAccount("The browser is not signed in to YouTube. Open it again and sign in first.")
	}
	// The profile is gone by now, so finish the seal even when the caller
	// stops waiting.
	return b.account.change(context.WithoutCancel(ctx), vmid, cookies)
}

// serveView relays the shared screen: binary messages are the VNC stream in
// both directions.
func (b *musicBrowser) serveView(w http.ResponseWriter, r *http.Request, vmid int) {
	b.mu.Lock()
	if b.views >= maxMusicBrowserViews {
		b.mu.Unlock()
		http.Error(w, "the sign in browser is open in another tab", http.StatusTooManyRequests)
		return
	}
	b.views++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.views--
		b.mu.Unlock()
	}()

	cmd := b.view(vmid)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		http.Error(w, "could not open the sign in browser", http.StatusBadGateway)
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		http.Error(w, "could not open the sign in browser", http.StatusBadGateway)
		return
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	// The VNC server speaks first. Without its greeting the browser is closed.
	screen := bufio.NewReaderSize(stdout, 32<<10)
	greeting := make(chan error, 1)
	go func() {
		_, err := screen.Peek(12)
		greeting <- err
	}()
	select {
	case err := <-greeting:
		if err != nil {
			http.Error(w, ErrMusicBrowserClosed.Error(), http.StatusConflict)
			return
		}
	case <-time.After(10 * time.Second):
		http.Error(w, ErrMusicBrowserClosed.Error(), http.StatusConflict)
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxMusicBrowserInput)
	if b.Logger != nil {
		b.Logger.Info("music sign in browser shown", "vmid", vmid)
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		copyToSocket(ctx, conn, screen)
	}()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if kind != websocket.MessageBinary {
			continue
		}
		if _, err := stdin.Write(data); err != nil {
			break
		}
	}
	stdin.Close()
	conn.Close(websocket.StatusNormalClosure, "")
}

func registerMusicBrowser(mux *http.ServeMux, b *musicBrowser) {
	respond := func(w http.ResponseWriter, err error) bool {
		var message ErrMusicAccount
		switch {
		case err == nil:
			return false
		case errors.As(err, &message):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, ErrMusicAccountUpdate):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, ErrInvalidContainer):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, err.Error(), http.StatusBadGateway)
		}
		return true
	}
	vmid := func(r *http.Request) int {
		id, _ := strconv.Atoi(r.PathValue("vmid"))
		return id
	}
	mux.HandleFunc("POST /v1/music/{vmid}/youtube-browser", func(w http.ResponseWriter, r *http.Request) {
		if !respond(w, b.start(r.Context(), vmid(r))) {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("DELETE /v1/music/{vmid}/youtube-browser", func(w http.ResponseWriter, r *http.Request) {
		if !respond(w, b.stop(r.Context(), vmid(r))) {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("POST /v1/music/{vmid}/youtube-browser/save", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		applied, err := b.save(r.Context(), vmid(r))
		if !respond(w, err) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(MusicAccountResult{Applied: applied})
		}
	})
	mux.HandleFunc("GET /v1/music/{vmid}/youtube-browser/view", func(w http.ResponseWriter, r *http.Request) {
		id := vmid(r)
		if respond(w, b.guest(r.Context(), id)) {
			return
		}
		b.serveView(w, r, id)
	})
}

func (c *Client) StartMusicBrowser(ctx context.Context, vmid int) error {
	_, err := c.musicBrowser(ctx, http.MethodPost, vmid, "")
	return err
}

func (c *Client) StopMusicBrowser(ctx context.Context, vmid int) error {
	_, err := c.musicBrowser(ctx, http.MethodDelete, vmid, "")
	return err
}

func (c *Client) SaveMusicBrowser(ctx context.Context, vmid int) (MusicAccountResult, error) {
	var result MusicAccountResult
	body, err := c.musicBrowser(ctx, http.MethodPost, vmid, "/save")
	if err != nil {
		return result, err
	}
	return result, json.Unmarshal(body, &result)
}

func (c *Client) musicBrowser(ctx context.Context, method string, vmid int, suffix string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://agent/v1/music/"+strconv.Itoa(vmid)+"/youtube-browser"+suffix, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, errors.New("could not reach the host agent")
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	switch {
	case response.StatusCode == http.StatusBadRequest:
		return nil, ErrMusicAccount(strings.TrimSpace(string(body)))
	case response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed:
		return nil, ErrMusicAccount("Update Iglo-OS to sign in with a browser.")
	case response.StatusCode >= 300:
		return nil, errors.New("the host agent could not use the sign in browser")
	}
	return body, nil
}

// OpenMusicBrowser connects to the shared screen of the sign in browser.
func (c *Client) OpenMusicBrowser(ctx context.Context, vmid int) (*websocket.Conn, error) {
	conn, response, err := websocket.Dial(ctx, "ws://agent/v1/music/"+strconv.Itoa(vmid)+"/youtube-browser/view", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: c.http.Transport},
	})
	if err != nil {
		if response != nil && response.Body != nil {
			message, _ := io.ReadAll(io.LimitReader(response.Body, 512))
			response.Body.Close()
			if text := strings.TrimSpace(string(message)); text != "" && response.StatusCode < 500 {
				return nil, ErrMusicAccount(text)
			}
		}
		return nil, errors.New("could not open the sign in browser")
	}
	return conn, nil
}
