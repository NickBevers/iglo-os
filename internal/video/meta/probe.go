package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/language"

	"iglo/internal/video"
)

type ProbeResult struct {
	Media        *video.Media
	Tags         video.Metadata
	VideoDisplay *VideoDisplay `json:"-"`
	// Boundaries must come from reliable per episode intervals in source order.
	Boundaries []video.Boundary
}

type FrameRate struct {
	Num int `json:"num"`
	Den int `json:"den"`
}

type VideoDisplay struct {
	Width          *int       `json:"width"`
	Height         *int       `json:"height"`
	FrameRate      *FrameRate `json:"frame_rate"`
	ColorRange     *string    `json:"color_range"`
	ColorPrimaries *string    `json:"color_primaries"`
	ColorTransfer  *string    `json:"color_transfer"`
	ColorSpace     *string    `json:"color_space"`
	PixelFormat    *string    `json:"pix_fmt"`
}

type Prober interface {
	Probe(context.Context, *os.File) (ProbeResult, error)
}

type FFProbe struct {
	binary      string
	timeout     time.Duration
	slots       chan struct{}
	frameMu     sync.Mutex
	frameOption *bool
}

func NewFFProbe(binary string, timeout time.Duration, concurrency int) *FFProbe {
	if binary == "" {
		binary = "ffprobe"
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	if concurrency <= 0 {
		concurrency = 2
	}
	return &FFProbe{binary: binary, timeout: timeout, slots: make(chan struct{}, concurrency)}
}

var ErrProbe = errors.New("video probe failed")

func (p *FFProbe) Probe(ctx context.Context, file *os.File) (ProbeResult, error) {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return ProbeResult{}, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	data, err := p.read(ctx, file, "-show_format", "-show_streams")
	if err != nil {
		return ProbeResult{}, err
	}
	result, err := parseProbe(data, file.Name())
	if err != nil {
		return ProbeResult{}, err
	}
	if v := result.Media.Video; v != nil && (v.BitDepth >= 10 || v.HDRFormat == "hdr10") && v.HDRFormat != "dolby_vision" {
		p.sampleHDR(ctx, file, v)
	}
	return result, nil
}

func (p *FFProbe) read(ctx context.Context, file *os.File, options ...string) ([]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, ErrProbe
	}
	flags := []string{"-v", "error", "-protocol_whitelist", "file", "-format_whitelist",
		"matroska,webm,mov,mp4,m4a,3gp,3g2,mj2,mpegts,avi,mpeg,asf,flv,ogg"}
	flags = append(flags, options...)
	flags = append(flags, "-of", "json", "file:/dev/fd/3")
	cmd := exec.CommandContext(ctx, p.binary, flags...)
	cmd.ExtraFiles = []*os.File{file}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrProbe
	}
	if err := cmd.Start(); err != nil {
		return nil, ErrProbe
	}
	const limit = 4 << 20
	data, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
	if len(data) > limit || readErr != nil {
		cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil || len(data) > limit || readErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrProbe
	}
	return data, nil
}

// FFprobe 9.0.1 exposes HDR10+ metadata on decoded frames. Checked 2026-12-11.
func (p *FFProbe) sampleHDR(ctx context.Context, file *os.File, v *video.Video) {
	data, err := p.read(ctx, file, "-threads", "1", "-select_streams", "V:0", "-show_frames", "-read_intervals", "%+#32",
		"-show_entries", "frame=stream_index:frame_side_data=side_data_type")
	if err != nil {
		return
	}
	var sample struct {
		Frames []struct {
			SideData []sideData `json:"side_data_list"`
		}
	}
	if json.Unmarshal(data, &sample) != nil {
		return
	}
	for _, frame := range sample.Frames {
		setHDR(v, frame.SideData)
	}
}

type sideData struct {
	Type string `json:"side_data_type"`
}

type disposition struct {
	Default     int
	Forced      int
	AttachedPic int `json:"attached_pic"`
}

// Stream fields checked against FFprobe 9.0.1 on 2026-12-11.
type probeStream struct {
	Index          int
	Type           string `json:"codec_type"`
	Codec          string `json:"codec_name"`
	Profile        string
	PixelFormat    string `json:"pix_fmt"`
	Width          int
	Height         int
	RawBits        string `json:"bits_per_raw_sample"`
	AvgFrameRate   string `json:"avg_frame_rate"`
	RealFrameRate  string `json:"r_frame_rate"`
	ColorRange     string `json:"color_range"`
	ColorPrimaries string `json:"color_primaries"`
	ColorTransfer  string `json:"color_transfer"`
	ColorSpace     string `json:"color_space"`
	Channels       int
	Tags           map[string]string
	Disposition    disposition
	SideData       []sideData `json:"side_data_list"`
}

func parseProbe(data []byte, name string) (ProbeResult, error) {
	var raw struct {
		Format struct {
			Name     string `json:"format_name"`
			Duration string
			Tags     map[string]string
		}
		Streams []probeStream
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&raw); err != nil {
		return ProbeResult{}, ErrProbe
	}
	m := &video.Media{Container: container(raw.Format.Name, name), AudioTracks: []video.Track{}, SubtitleTracks: []video.Track{}}
	if seconds, err := strconv.ParseFloat(raw.Format.Duration, 64); err == nil && seconds > 0 && seconds < float64(math.MaxInt64)/1000 {
		m.DurationMS = new(int64(math.Round(seconds * 1000)))
		if *m.DurationMS == 0 {
			m.DurationMS = nil
		}
	}
	var display *VideoDisplay
	for _, s := range raw.Streams {
		switch s.Type {
		case "video":
			if m.Video == nil && s.Disposition.AttachedPic == 0 {
				m.Video = videoInfo(s)
				display = videoDisplay(s)
			}
		case "audio":
			m.AudioTracks = append(m.AudioTracks, embeddedTrack(s, len(m.AudioTracks)))
		case "subtitle":
			m.SubtitleTracks = append(m.SubtitleTracks, embeddedTrack(s, len(m.SubtitleTracks)))
		}
	}
	tags := tagMetadata(raw.Format.Tags)
	tags.DurationMS = m.DurationMS
	return ProbeResult{Media: m, Tags: tags, VideoDisplay: display}, nil
}

func container(format, name string) string {
	switch format {
	case "matroska,webm":
		if strings.HasSuffix(strings.ToLower(name), ".webm") {
			return "webm"
		}
		return "matroska"
	case "mov,mp4,m4a,3gp,3g2,mj2":
		if strings.HasSuffix(strings.ToLower(name), ".mov") {
			return "mov"
		}
		return "mp4"
	default:
		return strings.Split(format, ",")[0]
	}
}

func embeddedTrack(s probeStream, index int) video.Track {
	track := video.Track{Index: index, EmbeddedOrder: &index, Codec: s.Codec, Channels: s.Channels,
		Source: "embedded", Language: languageTag(tag(s.Tags, "language")), Title: tag(s.Tags, "title"),
		Default: s.Disposition.Default != 0, Forced: s.Disposition.Forced != 0}
	if s.Type == "subtitle" {
		track.Format = s.Codec
		switch s.Codec {
		case "subrip":
			track.Format = "srt"
		case "webvtt":
			track.Format = "vtt"
		case "hdmv_pgs_subtitle":
			track.Format = "pgs"
		}
	}
	return track
}

var pixelDepth = regexp.MustCompile(`(?:p0?|gray|rgb|bgr)(9|10|12|14|16)(?:le|be)?$`)

func videoDisplay(s probeStream) *VideoDisplay {
	display := &VideoDisplay{
		FrameRate:      parseFrameRate(s.AvgFrameRate),
		ColorPrimaries: knownProbeValue(s.ColorPrimaries),
		ColorTransfer:  knownProbeValue(s.ColorTransfer),
		ColorSpace:     knownProbeValue(s.ColorSpace),
		PixelFormat:    knownProbeValue(s.PixelFormat),
	}
	if display.FrameRate == nil {
		display.FrameRate = parseFrameRate(s.RealFrameRate)
	}
	if s.Width > 0 && s.Height > 0 {
		display.Width, display.Height = &s.Width, &s.Height
	}
	if s.ColorRange == "tv" || s.ColorRange == "pc" {
		display.ColorRange = &s.ColorRange
	}
	return display
}

func parseFrameRate(value string) *FrameRate {
	num, den, ok := strings.Cut(value, "/")
	if !ok {
		return nil
	}
	n, numErr := strconv.Atoi(num)
	d, denErr := strconv.Atoi(den)
	if numErr != nil || denErr != nil || n <= 0 || d <= 0 {
		return nil
	}
	return &FrameRate{Num: n, Den: d}
}

func knownProbeValue(value string) *string {
	switch value {
	case "", "unknown", "unspecified", "reserved", "N/A":
		return nil
	default:
		return &value
	}
}

func videoInfo(s probeStream) *video.Video {
	v := &video.Video{Codec: s.Codec, Profile: s.Profile}
	v.BitDepth, _ = strconv.Atoi(s.RawBits)
	if v.BitDepth == 0 {
		if match := pixelDepth.FindStringSubmatch(s.PixelFormat); match != nil {
			v.BitDepth, _ = strconv.Atoi(match[1])
		} else if strings.HasPrefix(s.PixelFormat, "yuv") || s.PixelFormat == "nv12" || s.PixelFormat == "rgb24" {
			v.BitDepth = 8
		}
	}
	switch s.ColorTransfer {
	case "smpte2084":
		v.HDRFormat = "hdr10"
	case "arib-std-b67":
		v.HDRFormat = "hlg"
	case "", "unknown", "unspecified":
	default:
		v.HDRFormat = "sdr"
	}
	setHDR(v, s.SideData)
	return v
}

func setHDR(v *video.Video, data []sideData) {
	for _, side := range data {
		kind := strings.ToLower(side.Type)
		switch {
		case strings.Contains(kind, "dovi") || strings.Contains(kind, "dolby vision"):
			v.HDRFormat = "dolby_vision"
		case v.HDRFormat != "dolby_vision" && (strings.Contains(kind, "2094-40") || strings.Contains(kind, "hdr10+")):
			v.HDRFormat = "hdr10_plus"
		}
	}
}

func languageTag(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "und") {
		return ""
	}
	lang, err := language.Parse(strings.ReplaceAll(value, "_", "-"))
	if err != nil || lang == language.Und {
		return ""
	}
	return lang.String()
}

func tag(tags map[string]string, wanted string) string {
	if exact := strings.TrimSpace(tags[wanted]); exact != "" {
		return exact
	}
	for key, value := range tags {
		if strings.EqualFold(key, wanted) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func tagMetadata(tags map[string]string) video.Metadata {
	m := video.Metadata{Title: tag(tags, "title"), ProviderIDs: map[string]string{}}
	for _, key := range []string{"year", "date"} {
		value := tag(tags, key)
		if len(value) >= 4 {
			m.Year = positiveYear(value[:4])
		}
		if m.Year != nil {
			break
		}
	}
	for _, key := range []string{"plot", "synopsis", "description", "comment"} {
		if value := tag(tags, key); value != "" {
			m.Synopsis = &value
			break
		}
	}
	for _, provider := range []string{"tmdb", "tvdb", "imdb"} {
		for _, key := range []string{provider, provider + "_id", provider + "id"} {
			if value := tag(tags, key); value != "" {
				m.ProviderIDs[provider] = value
				break
			}
		}
	}
	return m
}
