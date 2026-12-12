package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"iglo/internal/video"
)

var errOutsideRange = errors.New("range_not_satisfiable")

func (s *Server) stream(r *request) error {
	id := r.PathValue("stream_id")
	media, err := s.mediaSession(r, id)
	if err != nil {
		return err
	}

	// A session represents one opened generation. A path replacement cannot
	// change this validator. An in-place change invalidates the session.
	info, err := media.file.Stat()
	if media.closed.Load() {
		return video.ErrSessionClosed
	}
	if err != nil || info.Size() != media.info.Size() || !info.ModTime().Equal(media.info.ModTime()) {
		s.mediaChanged(r, id, media)
		return video.ErrMediaChanged
	}
	size := info.Size()
	tag := strconv.Quote(video.Revision("stream", []any{media.revision, size, info.ModTime().UnixNano()}))
	req := r.Request.Clone(r.Context())
	rangeValue, start, outside := streamRange(req, tag, size)
	req.Header.Del("If-Range")
	req.Header.Del("Range")
	if rangeValue != "" {
		req.Header.Set("Range", rangeValue)
	}
	if r.Method == http.MethodGet && size > 0 && !outside {
		endStream := s.scanner.StreamStarted()
		defer endStream()
		var first [1]byte
		if _, err := media.file.ReadAt(first[:], start); err != nil {
			if media.closed.Load() {
				return video.ErrSessionClosed
			}
			s.mediaChanged(r, id, media)
			return video.ErrMediaChanged
		}
	}
	controller := http.NewResponseController(r.ResponseWriter)
	s.mutation.Lock()
	if media.closed.Load() {
		s.mutation.Unlock()
		return video.ErrSessionClosed
	}
	media.streams[controller] = streamConnection(r.Request)
	s.mutation.Unlock()
	defer func() {
		s.mutation.Lock()
		delete(media.streams, controller)
		s.mutation.Unlock()
	}()

	r.Header().Set("Content-Type", media.mime)
	r.Header().Set("ETag", tag)
	r.Header().Set("Accept-Ranges", "bytes")
	out := &streamResponse{request: r, media: media, size: size, outside: outside}
	body := &streamReader{SectionReader: io.NewSectionReader(media.file, 0, size), media: media}
	http.ServeContent(out, req, "", info.ModTime(), body)
	if body.failed {
		s.mediaChanged(r, id, media)
	}
	if media.closed.Load() {
		panic(http.ErrAbortHandler)
	}
	return nil
}

// Normalize the single range before ServeContent sees it. Large decimal
// offsets remain valid syntax even when they exceed int64.
func streamRange(r *http.Request, tag string, size int64) (value string, start int64, outside bool) {
	if r.Method != http.MethodGet || len(r.Header.Values("Range")) != 1 {
		return "", 0, false
	}
	if vals := r.Header.Values("If-Range"); len(vals) > 0 && (len(vals) != 1 || vals[0] != tag) {
		return "", 0, false
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes=")
	if !ok {
		return "", 0, false
	}
	a, b, ok := strings.Cut(strings.TrimSpace(raw), "-")
	if !ok || (a == "" && b == "") || strings.Trim(a, "0123456789") != "" || strings.Trim(b, "0123456789") != "" {
		return "", 0, false
	}
	left, right := strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if a != "" && b != "" && (len(left) > len(right) || len(left) == len(right) && left > right) {
		return "", 0, false
	}
	offset := boundedOffset(left, size)
	end := boundedOffset(right, size)
	outside = size == 0 || a != "" && offset >= size || a == "" && end == 0
	if outside {
		// Defer the error until ServeContent evaluates the preconditions.
		return "", 0, true
	}
	if a == "" {
		return "bytes=-" + strconv.FormatInt(end, 10), size - end, false
	}
	value = "bytes=" + strconv.FormatInt(offset, 10) + "-"
	if b != "" {
		value += strconv.FormatInt(end, 10)
	}
	return value, offset, false
}

func boundedOffset(digits string, size int64) int64 {
	if digits == "" {
		return 0
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return size
	}
	return min(n, size)
}

type streamReader struct {
	*io.SectionReader
	media  *retained
	failed bool
}

func (r *streamReader) Read(b []byte) (int, error) {
	// ServeContent bounds its copy to the advertised size. Any EOF during
	// that copy is a short read from the retained file.
	if r.media.closed.Load() {
		r.failed = true
		return 0, osClosed
	}
	n, err := r.SectionReader.Read(b)
	if err != nil {
		r.failed = true
	}
	return n, err
}

var osClosed = errors.New("media handle closed")

type streamResponse struct {
	request *request
	media   *retained
	size    int64
	outside bool
	discard bool
}

func (w *streamResponse) Header() http.Header { return w.request.Header() }

func (w *streamResponse) WriteHeader(status int) {
	if w.outside && status == http.StatusOK {
		w.discard = true
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(w.size, 10))
		w.request.fail(errOutsideRange)
		return
	}
	w.request.WriteHeader(status)
}

func (w *streamResponse) Write(p []byte) (int, error) {
	if w.discard {
		return 0, io.ErrClosedPipe
	}
	if w.media.closed.Load() {
		panic(http.ErrAbortHandler)
	}
	return w.request.Write(p)
}

func (s *Server) subtitle(r *request) error {
	id, trackID, ok := splitSubtitle(r.PathValue("subtitle_id"))
	if !ok {
		return video.ErrNotFound
	}
	media, err := s.mediaSession(r, id)
	if errors.Is(err, video.ErrSessionClosed) {
		return video.ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, ok := media.subtitles[trackID]; !ok {
		return video.ErrNotFound
	}
	file, track, err := s.store.OpenSubtitle(r.Context(), r.scope, trackID)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return video.ErrMediaChanged
	}
	switch track.Format {
	case "srt":
		r.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
	case "ass":
		r.Header().Set("Content-Type", "text/x-ssa; charset=utf-8")
	case "vtt", "webvtt":
		r.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	default:
		return video.ErrNotFound
	}
	if media.closed.Load() {
		return video.ErrNotFound
	}
	r.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	r.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(r, file)
	}
	return nil
}
