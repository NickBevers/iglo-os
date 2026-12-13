package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
)

var errQBittorrentLogin = errors.New("qbittorrent: login failed")

type qbittorrent struct {
	baseURL string
	http    *http.Client
}

func newQBittorrent(baseURL string, client *http.Client) *qbittorrent {
	jar, _ := cookiejar.New(nil)

	return &qbittorrent{
		baseURL: strings.TrimRight(baseURL, "/") + "/api/v2",
		http:    &http.Client{Transport: client.Transport, Timeout: client.Timeout, Jar: jar},
	}
}

// ready succeeds once the Web UI answers. 403 is fine: we aren't logged in yet.
func (q *qbittorrent) ready(ctx context.Context) error {
	err := q.post(ctx, "/app/version", nil)

	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusForbidden {
		return nil
	}

	return err
}

func (q *qbittorrent) login(ctx context.Context, username, password string) error {
	if err := q.post(ctx, "/auth/login", url.Values{"username": {username}, "password": {password}}); err != nil {
		return err
	}

	target, _ := url.Parse(q.baseURL)
	// qBittorrent 5.2 names the cookie QBT_SID_<port>, older versions SID.
	for _, cookie := range q.http.Jar.Cookies(target) {
		if cookie.Name == "SID" || strings.HasPrefix(cookie.Name, "QBT_SID") {
			return nil
		}
	}

	return errQBittorrentLogin
}

func (q *qbittorrent) setPreferences(ctx context.Context, preferences map[string]any) error {
	data, err := json.Marshal(preferences)
	if err != nil {
		return err
	}

	return q.post(ctx, "/app/setPreferences", url.Values{"json": {string(data)}})
}

// qBittorrent 5.3.0 appcontroller.cpp:222 and :703 reads and writes newline
// separated wildcards. sessionimpl.cpp:3007 and torrentimpl.cpp:1928 apply
// them before starting file downloads, including after magnet metadata arrives.
// sessionimpl.cpp:4327 matches case insensitively. Checked 2026-12-12.
var executablePatterns = []string{
	"*.exe", "*.scr", "*.bat", "*.cmd", "*.com", "*.pif", "*.lnk", "*.msi",
	"*.vbs", "*.js", "*.jar", "*.ps1", "*.apk", "*.dmg",
}

func (q *qbittorrent) excludeExecutables(ctx context.Context, updates map[string]any) error {
	var current struct {
		Enabled  bool   `json:"excluded_file_names_enabled"`
		Patterns string `json:"excluded_file_names"`
	}
	if err := q.do(ctx, http.MethodGet, "/app/preferences", nil, &current); err != nil {
		return err
	}

	patterns := mergeExecutablePatterns(current.Patterns)
	if !current.Enabled || patterns != current.Patterns {
		updates["excluded_file_names_enabled"] = true
		updates["excluded_file_names"] = patterns
	}
	if len(updates) == 0 {
		return nil
	}
	return q.setPreferences(ctx, updates)
}

func mergeExecutablePatterns(current string) string {
	var lines []string
	if current != "" {
		lines = strings.Split(current, "\n")
	}
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		seen[strings.ToLower(line)] = true
	}
	for _, pattern := range executablePatterns {
		if !seen[pattern] {
			lines = append(lines, pattern)
		}
	}
	return strings.Join(lines, "\n")
}

func (q *qbittorrent) ensureCategory(ctx context.Context, name string) error {
	err := q.post(ctx, "/torrents/createCategory", url.Values{"category": {name}, "savePath": {""}})

	// 409 means the category already exists.
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusConflict {
		return nil
	}

	return err
}

func (q *qbittorrent) post(ctx context.Context, path string, form url.Values) error {
	return q.do(ctx, http.MethodPost, path, form, nil)
}

func (q *qbittorrent) do(ctx context.Context, method, path string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	request, err := http.NewRequestWithContext(ctx, method, q.baseURL+path, body)
	if err != nil {
		return err
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	response, err := q.http.Do(request)
	if err != nil {
		return fmt.Errorf("qbittorrent: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return fmt.Errorf("qbittorrent %s: %w", path, &statusError{response.StatusCode, strings.TrimSpace(string(message))})
	}

	if out == nil {
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(out); err != nil {
		return fmt.Errorf("qbittorrent %s: %w", path, err)
	}
	return nil
}
