package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// The YouTube account of Music is the cookie export of a signed-in browser
// session. The agent keeps only the YouTube and Google cookies, seals them
// on the host with deploy/secrets.sh as the run secret youtube_cookies, and
// gives them to the worker with LoadCredential. They never come back out:
// no route returns them, and errors never quote them.

// MaxMusicAccountBytes caps a paste. A YouTube session export is a few KiB.
const MaxMusicAccountBytes = 256 << 10

// ErrMusicAccount is a paste that is not a usable YouTube cookie export.
type ErrMusicAccount string

func (e ErrMusicAccount) Error() string { return string(e) }

// The cookies that show a signed-in session. yt-dlp 2026.12.12 looks for
// these in extractor/youtube/_base.py, checked 2026-12-17.
var musicAccountCookies = map[string]bool{
	"SID": true, "HSID": true, "SSID": true, "APISID": true, "SAPISID": true,
	"__Secure-1PSID": true, "__Secure-3PSID": true, "__Secure-1PAPISID": true,
	"__Secure-3PAPISID": true, "LOGIN_INFO": true,
}

func cookieDomain(domain, site string) bool {
	return domain == site || strings.HasSuffix(domain, "."+site)
}

// CleanYouTubeCookies checks a cookie export in the Netscape format and
// keeps only the lines of youtube.com and google.com.
func CleanYouTubeCookies(raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > MaxMusicAccountBytes || !utf8.Valid(raw) {
		return nil, ErrMusicAccount("Paste a cookies.txt export of up to 256 KiB.")
	}
	var out bytes.Buffer
	out.WriteString("# Netscape HTTP Cookie File\n")
	signedIn := false
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		cookie := strings.TrimPrefix(line, "#HttpOnly_")
		if cookie == line && strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(cookie, "\t")
		if len(fields) != 7 || strings.ContainsFunc(cookie, func(r rune) bool { return r != '\t' && unicode.IsControl(r) }) {
			return nil, ErrMusicAccount("This is not a cookies.txt export. Each cookie needs seven fields separated by tabs.")
		}
		domain := strings.ToLower(strings.TrimPrefix(fields[0], "."))
		if !cookieDomain(domain, "youtube.com") && !cookieDomain(domain, "google.com") {
			continue
		}
		_, err := strconv.ParseInt(fields[4], 10, 64)
		if fields[5] == "" || err != nil || (fields[1] != "TRUE" && fields[1] != "FALSE") || (fields[3] != "TRUE" && fields[3] != "FALSE") {
			return nil, ErrMusicAccount("This is not a cookies.txt export. Each cookie needs seven fields separated by tabs.")
		}
		out.WriteString(line)
		out.WriteByte('\n')
		if cookieDomain(domain, "youtube.com") && musicAccountCookies[fields[5]] {
			signedIn = true
		}
	}
	if !signedIn {
		return nil, ErrMusicAccount("These cookies have no YouTube sign in. Export them from youtube.com while you are signed in.")
	}
	return out.Bytes(), nil
}

// sealMusicAccount seals stdin as the account of container id, or removes
// it when stdin is empty, and refreshes the copy in RAM.
const sealMusicAccount = `source /usr/local/lib/iglo/secrets.sh
secret_put "$1" run youtube_cookies
secrets_unlock "$1"`

// applyMusicAccount runs in the Music container. It gives the worker the
// account through a drop-in, and restarts the worker only while no download
// runs: it pauses the queue first, so nothing starts in between, and puts the
// pause back as it was. It prints "busy" when a download runs.
const applyMusicAccount = `api=http://127.0.0.1:8788
account=/etc/systemd/system/iglo-music.service.d/youtube-account.conf
if [[ -s /mnt/iglo-secrets/youtube_cookies ]]; then
    install -d -m 0755 "${account%/*}"
    printf '[Service]\nLoadCredential=youtube_cookies:/mnt/iglo-secrets/youtube_cookies\n' > "$account"
else
    rm -f "$account"
fi
systemctl daemon-reload
pause() {
    curl --fail --silent --max-time 8 --request PUT --header 'Content-Type: application/json' \
        --data "{\"paused\":$1}" "$api/pause" >/dev/null
}
jobs=$(curl --fail --silent --max-time 8 "$api/jobs")
was=false
if printf '%s' "$jobs" | grep -q '"paused":true'; then was=true; fi
pause true
if curl --fail --silent --max-time 8 "$api/jobs" | grep -q '"state":"running"'; then
    pause "$was"
    echo busy
    exit 0
fi
systemctl restart iglo-music
for _ in $(seq 1 30); do
    if curl --fail --silent --max-time 2 "$api/jobs" >/dev/null; then
        pause "$was"
        echo done
        exit 0
    fi
    sleep 1
done
echo "The Music worker did not start again." >&2
exit 1`

// musicAccount applies an account change, and tries again while a download
// runs, until it has the worker restarted.
type musicAccount struct {
	mu      sync.Mutex
	waiting map[int]bool
	guest   func(ctx context.Context, vmid int) error
	seal    func(ctx context.Context, vmid int, cookies []byte) error
	apply   func(ctx context.Context, vmid int) (bool, error)
	retry   time.Duration
	giveUp  time.Duration
}

func newMusicAccount() *musicAccount {
	return &musicAccount{
		waiting: map[int]bool{},
		guest: func(ctx context.Context, vmid int) error {
			return workerGuest(ctx, MusicApp, vmid)
		},
		seal: func(ctx context.Context, vmid int, cookies []byte) error {
			cmd := exec.CommandContext(ctx, "bash", "-euc", sealMusicAccount, "music-account", strconv.Itoa(vmid))
			cmd.Stdin = bytes.NewReader(cookies)
			if err := cmd.Run(); err != nil {
				return errors.New("could not seal the YouTube account")
			}
			return nil
		},
		apply: func(ctx context.Context, vmid int) (bool, error) {
			out, err := musicGuestCommand(ctx, vmid, applyMusicAccount).Output()
			if err != nil {
				return false, errors.New("could not restart the Music worker")
			}
			return strings.TrimSpace(string(out)) == "done", nil
		},
		retry:  30 * time.Second,
		giveUp: 3 * time.Hour,
	}
}

// change seals the account (empty removes it) and applies it. It reports
// whether the worker uses it now. Otherwise it follows when the current
// download ends.
func (m *musicAccount) change(ctx context.Context, vmid int, cookies []byte) (bool, error) {
	if err := m.guest(ctx, vmid); err != nil {
		return false, err
	}
	if err := m.seal(ctx, vmid, cookies); err != nil {
		return false, err
	}
	applied, err := m.apply(ctx, vmid)
	if err != nil || applied {
		return applied, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.waiting[vmid] {
		m.waiting[vmid] = true
		go m.applyLater(vmid)
	}
	return false, nil
}

func (m *musicAccount) applyLater(vmid int) {
	defer func() {
		m.mu.Lock()
		delete(m.waiting, vmid)
		m.mu.Unlock()
	}()
	deadline := time.Now().Add(m.giveUp)
	for time.Now().Before(deadline) {
		time.Sleep(m.retry)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		applied, err := m.apply(ctx, vmid)
		cancel()
		if err == nil && applied {
			return
		}
	}
}

func registerMusicAccount(mux *http.ServeMux, m *musicAccount) {
	respond := func(w http.ResponseWriter, applied bool, err error) {
		var invalid ErrMusicAccount
		switch {
		case errors.As(err, &invalid):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, ErrInvalidContainer):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadGateway)
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(MusicAccountResult{Applied: applied})
		}
	}
	mux.HandleFunc("PUT /v1/music/{vmid}/youtube-account", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxMusicAccountBytes+1))
		if err != nil {
			raw = nil
		}
		cookies, err := CleanYouTubeCookies(raw)
		if err != nil {
			respond(w, false, err)
			return
		}
		applied, err := m.change(r.Context(), vmid, cookies)
		respond(w, applied, err)
	})
	mux.HandleFunc("DELETE /v1/music/{vmid}/youtube-account", func(w http.ResponseWriter, r *http.Request) {
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		applied, err := m.change(r.Context(), vmid, nil)
		respond(w, applied, err)
	})
}

// MusicAccountResult says whether the worker uses the change now. When it
// doesn't, the change follows when the current download ends.
type MusicAccountResult struct {
	Applied bool `json:"applied"`
}

// SaveMusicAccount sends a cookie export to the agent, which checks it again.
func (c *Client) SaveMusicAccount(ctx context.Context, vmid int, cookies []byte) (MusicAccountResult, error) {
	return c.musicAccount(ctx, http.MethodPut, vmid, cookies)
}

func (c *Client) ForgetMusicAccount(ctx context.Context, vmid int) (MusicAccountResult, error) {
	return c.musicAccount(ctx, http.MethodDelete, vmid, nil)
}

func (c *Client) musicAccount(ctx context.Context, method string, vmid int, cookies []byte) (MusicAccountResult, error) {
	var result MusicAccountResult
	request, err := http.NewRequestWithContext(ctx, method, "http://agent/v1/music/"+strconv.Itoa(vmid)+"/youtube-account", bytes.NewReader(cookies))
	if err != nil {
		return result, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return result, errors.New("could not reach the host agent")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusBadRequest {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return result, ErrMusicAccount(strings.TrimSpace(string(message)))
	}
	if response.StatusCode != http.StatusOK {
		return result, errors.New("could not change the YouTube account")
	}
	return result, json.NewDecoder(response.Body).Decode(&result)
}
