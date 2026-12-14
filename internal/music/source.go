package music

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

var (
	videoID      = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	archiveID    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	bandcampHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.bandcamp\.com$`)
	bandcampSlug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
)

func Canonical(raw string) (string, error) {
	invalid := errors.New("use an HTTPS link to one YouTube video, an Archive.org item or file, or a Bandcamp track or album")
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 1800 || u.Scheme != "https" || u.User != nil ||
		strings.ContainsAny(u.Host, ":[]") || strings.Contains(raw, "#") {
		return "", invalid
	}
	host := strings.ToLower(u.Host)
	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	switch host {
	case "youtube.com", "www.youtube.com", "music.youtube.com", "youtu.be":
		id := ""
		if host == "youtu.be" && len(parts) == 1 {
			id = parts[0]
		} else if host != "youtu.be" && u.EscapedPath() == "/watch" {
			query, queryErr := url.ParseQuery(u.RawQuery)
			if queryErr == nil && len(query["v"]) == 1 {
				id = query.Get("v")
			}
		}
		if videoID.MatchString(id) {
			return "https://www.youtube.com/watch?v=" + id, nil
		}
	case "archive.org", "www.archive.org":
		if (len(parts) != 2 && len(parts) != 3) || parts[0] != "details" || !archiveID.MatchString(parts[1]) {
			return "", invalid
		}
		canonical := "https://archive.org/details/" + parts[1]
		if len(parts) == 2 {
			return canonical, nil
		}
		file, err := url.QueryUnescape(parts[2])
		if err != nil || file == "" || file == "." || file == ".." ||
			strings.ContainsAny(file, "/\\%") || strings.IndexFunc(file, unicode.IsControl) >= 0 {
			return "", invalid
		}
		// ArchiveOrgIE uses unquote_plus, so encode a literal plus.
		return canonical + "/" + strings.ReplaceAll(url.PathEscape(file), "+", "%2B"), nil
	default:
		if bandcampHost.MatchString(host) && len(parts) == 2 &&
			(parts[0] == "track" || parts[0] == "album") && bandcampSlug.MatchString(parts[1]) {
			return "https://" + host + "/" + strings.Join(parts, "/"), nil
		}
	}
	return "", invalid
}

// IsAlbum takes a canonical URL. An Archive.org item may have just one track.
func IsAlbum(canonical string) bool {
	u, err := url.Parse(canonical)
	if err != nil {
		return false
	}
	return (u.Host == "archive.org" && strings.Count(u.Path, "/") == 2) ||
		(bandcampHost.MatchString(u.Host) && strings.HasPrefix(u.Path, "/album/"))
}

func sourceLabel(canonical string) string {
	u, err := url.Parse(canonical)
	if err != nil {
		return "Untitled"
	}
	if id := u.Query().Get("v"); id != "" {
		return safeName(id, "Untitled")
	}
	label := u.Path[strings.LastIndex(u.Path, "/")+1:]
	return safeName(label, "Untitled")
}
