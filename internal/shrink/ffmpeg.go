package shrink

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Stream struct {
	Duration    string            `json:"duration"`
	Index       int               `json:"index"`
	Type        string            `json:"codec_type"`
	Codec       string            `json:"codec_name"`
	Profile     string            `json:"profile"`
	Width       int               `json:"width"`
	Height      int               `json:"height"`
	Pixel       string            `json:"pix_fmt"`
	Bits        string            `json:"bits_per_raw_sample"`
	Transfer    string            `json:"color_transfer"`
	Primaries   string            `json:"color_primaries"`
	Space       string            `json:"color_space"`
	Channels    int               `json:"channels"`
	BitRate     string            `json:"bit_rate"`
	AvgRate     string            `json:"avg_frame_rate"`
	BaseRate    string            `json:"r_frame_rate"`
	Tags        map[string]string `json:"tags"`
	Disposition map[string]int    `json:"disposition"`
	SideData    []SideData        `json:"side_data_list"`
}

// SideData is one entry of FFprobe's stream side data. Mastering display
// values are rationals like "34000/50000"; light levels are integers. Names
// from fftools/ffprobe.c print_pkt_side_data and libavcodec/packet.c in
// Jellyfin FFmpeg v7.1.4-3, checked 2026-12-02.
type SideData struct {
	Type         string `json:"side_data_type"`
	RedX         string `json:"red_x,omitempty"`
	RedY         string `json:"red_y,omitempty"`
	GreenX       string `json:"green_x,omitempty"`
	GreenY       string `json:"green_y,omitempty"`
	BlueX        string `json:"blue_x,omitempty"`
	BlueY        string `json:"blue_y,omitempty"`
	WhiteX       string `json:"white_point_x,omitempty"`
	WhiteY       string `json:"white_point_y,omitempty"`
	MinLuminance string `json:"min_luminance,omitempty"`
	MaxLuminance string `json:"max_luminance,omitempty"`
	MaxContent   int    `json:"max_content,omitempty"`
	MaxAverage   int    `json:"max_average,omitempty"`
}

const (
	masteringDisplay  = "Mastering display metadata"
	contentLightLevel = "Content light level metadata"
)

type Probe struct {
	Streams  []Stream          `json:"streams"`
	Chapters []json.RawMessage `json:"chapters"`
	Format   struct {
		Duration string            `json:"duration"`
		Tags     map[string]string `json:"tags,omitempty"`
	} `json:"format"`
	// FramesChecked says the first frames of a PQ source were decoded to look
	// for HDR10+, which FFprobe only shows per frame. Iglo-OS sets both
	// fields; FFprobe's own output has no such keys.
	FramesChecked bool `json:"iglo_frames_checked,omitempty"`
	HDR10Plus     bool `json:"iglo_hdr10_plus,omitempty"`
}

const upscaleProfileTag = "IGLO_PROFILE"

func (p Probe) hasUpscaleTag() bool {
	for key, value := range p.Format.Tags {
		if strings.EqualFold(key, upscaleProfileTag) && value == Upscale {
			return true
		}
	}
	return false
}

const hdr10Plus = "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"

// needsFrameCheck is true for PQ video whose frames were not checked yet.
// Dolby Vision is skipped anyway.
func (p Probe) needsFrameCheck() bool {
	v, err := p.Video()
	return err == nil && v.Transfer == "smpte2084" && !v.DolbyVision() && !p.FramesChecked
}

func (p Probe) Duration() float64 {
	if d := p.VideoDuration(); d > 0 {
		return d
	}
	d, _ := strconv.ParseFloat(p.Format.Duration, 64)
	return d
}
func (p Probe) VideoDuration() float64 {
	v, err := p.Video()
	if err != nil {
		return 0
	}
	if d, err := strconv.ParseFloat(v.Duration, 64); err == nil && validDuration(d) {
		return d
	}
	for key, value := range v.Tags {
		if strings.EqualFold(key, "DURATION") || strings.EqualFold(key, "DURATION-eng") {
			parts := strings.Split(value, ":")
			if len(parts) != 3 {
				continue
			}
			hours, e1 := strconv.ParseFloat(parts[0], 64)
			minutes, e2 := strconv.ParseFloat(parts[1], 64)
			seconds, e3 := strconv.ParseFloat(parts[2], 64)
			if e1 == nil && e2 == nil && e3 == nil {
				d := hours*3600 + minutes*60 + seconds
				if validDuration(d) {
					return d
				}
			}
		}
	}
	return 0
}

// FrameRate is the primary video's average frame rate, or its base rate when
// FFprobe has no average. It is 0 when neither is known.
func (p Probe) FrameRate() float64 {
	v, err := p.Video()
	if err != nil {
		return 0
	}
	for _, rate := range []string{v.AvgRate, v.BaseRate} {
		num, den, ok := strings.Cut(rate, "/")
		if !ok {
			continue
		}
		n, e1 := strconv.ParseFloat(num, 64)
		d, e2 := strconv.ParseFloat(den, 64)
		if e1 == nil && e2 == nil && n > 0 && d > 0 {
			return n / d
		}
	}
	return 0
}

// readProgress turns FFmpeg's -progress blocks into a fraction of the source.
// FFmpeg 7.1 reports out_time_us as the lowest DTS over all output streams and
// prints N/A while any stream has written nothing (fftools/ffmpeg_sched.c,
// trailing_dts, Jellyfin FFmpeg v7.1.4-3, checked 2026-11-11). Matroska
// attachments never write a packet, so with fonts mapped out_time_us stays N/A
// for the whole encode. The frame line counts packets of the first video
// output, which is the primary video here, so it is the fallback.
func readProgress(r io.Reader, p Probe, progress func(float64)) error {
	duration := p.Duration()
	frames := duration * p.FrameRate()
	report := func(v float64) {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			progress(math.Max(0, math.Min(0.99, v)))
		}
	}
	var frame float64
	timed := false
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		key, value, ok := strings.Cut(scan.Text(), "=")
		if !ok {
			continue
		}
		switch key {
		case "frame":
			frame, _ = strconv.ParseFloat(value, 64)
		case "out_time_us":
			v, err := strconv.ParseFloat(value, 64)
			timed = err == nil
			if timed && duration > 0 {
				report(v / 1e6 / duration)
			}
		case "progress":
			// One block ends here. Use frames only when it had no time.
			if !timed && frames > 0 {
				report(frame / frames)
			}
			timed = false
		}
	}
	return scan.Err()
}

func validDuration(d float64) bool { return d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) }
func (p Probe) UnsupportedReason() string {
	videos := 0
	for _, s := range p.Streams {
		switch s.Type {
		case "video":
			if s.Disposition["attached_pic"] == 0 {
				videos++
			}
		case "data":
			return "data streams are not supported"
		case "audio", "subtitle", "attachment":
		default:
			return "unsupported stream type"
		}
	}
	if videos != 1 {
		return "use exactly one primary video stream"
	}
	if !validDuration(p.VideoDuration()) {
		return "video stream duration is unavailable"
	}
	return ""
}
func coverStreams(p Probe) []Stream {
	covers := []Stream{}
	for _, s := range p.Streams {
		if s.Type == "video" && s.Disposition["attached_pic"] != 0 {
			covers = append(covers, s)
		}
	}
	return covers
}
func (p Probe) Video() (Stream, error) {
	for _, s := range p.Streams {
		if s.Type == "video" && s.Disposition["attached_pic"] == 0 {
			return s, nil
		}
	}
	return Stream{}, errors.New("no video stream")
}

// HDR is true for PQ (HDR10, HDR10+), HLG and Dolby Vision video.
func (s Stream) HDR() bool {
	return s.Transfer == "smpte2084" || s.Transfer == "arib-std-b67" || s.DolbyVision()
}

// UHD is true for video wider than 1920 or taller than 1080 pixels. It goes
// to the paired remote encoder, and is skipped without one: on 4K HLG
// samples, Shrink's QSV settings looked worse on the TV than NVENC on the
// home PC, and an original is gone once replaced (2 December 2026).
func (s Stream) UHD() bool {
	return s.Width > 1920 || s.Height > 1080
}

// Upscalable is true for SDR video of at most 1920x1080, which the paired
// encoder can upscale to 4K. HDR sources are left alone: libplacebo would
// have to keep their metadata through the upscale, which is untested.
func (s Stream) Upscalable() bool {
	return s.Width > 0 && s.Height > 0 && !s.UHD() && !s.HDR()
}

// UpscaleSize is the 4K frame size for a source: the largest size that keeps
// its aspect ratio within 3840x2160, rounded to even numbers for HEVC.
// 1920x1036 becomes 3840x2072.
func UpscaleSize(width, height int) (int, int) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	f := min(3840/float64(width), 2160/float64(height))
	even := func(v float64) int { return int(math.Round(v/2)) * 2 }
	return min(even(float64(width)*f), 3840), min(even(float64(height)*f), 2160)
}

// DolbyVision files are skipped: re-encoding drops the Dolby Vision layer,
// and the Pi 4 can't play Dolby Vision without an HDR fallback.
func (s Stream) DolbyVision() bool {
	for _, d := range s.SideData {
		v := strings.ToLower(d.Type)
		if strings.Contains(v, "dovi") || strings.Contains(v, "dolby vision") {
			return true
		}
	}
	return false
}

func (s Stream) sideData(kind string) (SideData, bool) {
	for _, d := range s.SideData {
		if d.Type == kind {
			return d, true
		}
	}
	return SideData{}, false
}

// rational reads FFprobe's "num/den" form. ok is false for anything else.
func rational(v string) (float64, bool) {
	num, den, found := strings.Cut(v, "/")
	n, e1 := strconv.ParseFloat(num, 64)
	d, e2 := strconv.ParseFloat(den, 64)
	if !found || e1 != nil || e2 != nil || d == 0 {
		return 0, false
	}
	return n / d, true
}

// verifyHDR checks that an HDR10 or HLG result kept its colour description
// and static HDR metadata. Both encoders take the metadata from the decoded
// frames and the Matroska muxer writes it from the encoder (libavcodec
// decode.c ff_decode_frame_props, encode.c, libx265.c handle_side_data,
// qsvenc_hevc.c qsv_hevc_set_encode_ctrl, matroskaenc.c; Jellyfin FFmpeg
// v7.1.4-3, checked 2026-12-02). HDR10+ and Dolby Vision are skipped before
// this. hevc_qsv rounds chromaticity to 1/50000 and luminance to
// 1/10000 cd/m², so values compare within those steps.
func verifyHDR(src, out Stream) error {
	if src.Transfer != "smpte2084" && src.Transfer != "arib-std-b67" {
		return nil
	}
	if out.Transfer != src.Transfer || out.Primaries != src.Primaries || out.Space != src.Space {
		return errors.New("HDR colour verification failed")
	}
	if want, ok := src.sideData(masteringDisplay); ok {
		got, found := out.sideData(masteringDisplay)
		if !found {
			return errors.New("HDR mastering display verification failed")
		}
		pairs := [][3]string{
			{want.RedX, got.RedX, "c"}, {want.RedY, got.RedY, "c"}, {want.GreenX, got.GreenX, "c"}, {want.GreenY, got.GreenY, "c"},
			{want.BlueX, got.BlueX, "c"}, {want.BlueY, got.BlueY, "c"}, {want.WhiteX, got.WhiteX, "c"}, {want.WhiteY, got.WhiteY, "c"},
			{want.MinLuminance, got.MinLuminance, "l"}, {want.MaxLuminance, got.MaxLuminance, "l"},
		}
		for _, p := range pairs {
			if p[0] == "" {
				continue
			}
			a, ok1 := rational(p[0])
			b, ok2 := rational(p[1])
			step := 1.0 / 50000
			if p[2] == "l" {
				step = 1.0 / 10000
			}
			if !ok1 || !ok2 || math.Abs(a-b) > step {
				return errors.New("HDR mastering display verification failed")
			}
		}
	}
	if want, ok := src.sideData(contentLightLevel); ok {
		got, found := out.sideData(contentLightLevel)
		if !found || got.MaxContent != min(want.MaxContent, 65535) || got.MaxAverage != min(want.MaxAverage, 65535) {
			return errors.New("HDR light level verification failed")
		}
	}
	return nil
}
func (s Stream) Depth() int {
	if b, _ := strconv.Atoi(s.Bits); b > 0 {
		return b
	}
	for _, b := range []int{16, 14, 12, 10, 9} {
		if strings.Contains(s.Pixel, strconv.Itoa(b)) {
			return b
		}
	}
	return 8
}

// toOpus is true for audio that a result of profile turns into Opus: lossless
// tracks of a shrink. An upscale keeps lossless audio as it is.
func toOpus(s Stream, profile string) bool { return profile != Upscale && lossless(s) }

// keptAudio is the audio a result keeps, for every profile. Anime keeps only
// its Japanese tracks when it has any, so the dubs go. An upscale copies the
// kept tracks unchanged, lossless ones too.
func keptAudio(p Probe, kind string) []Stream {
	all, jpn := []Stream{}, []Stream{}
	for _, s := range p.Streams {
		if s.Type == "audio" {
			all = append(all, s)
			if s.Tags["language"] == "jpn" {
				jpn = append(jpn, s)
			}
		}
	}
	if (kind == "anime" || kind == "anime-movies") && len(jpn) > 0 {
		return jpn
	}
	return all
}

// partialSubtitle reports a track with only signs and songs. Dual audio
// releases flag it default and forced for the dub, like Death March by
// YURASUKA, checked 2026-11-29.
func partialSubtitle(s Stream) bool {
	title := strings.ToLower(s.Tags["title"])
	if strings.Contains(title, "full") || strings.Contains(title, "dialog") {
		return false
	}
	return s.Disposition["forced"] != 0 || strings.Contains(title, "sign") || strings.Contains(title, "song")
}

// subtitleDispositions moves the default from a signs and songs track to the
// full track in its language, when an anime keeps only Japanese audio. With
// the dub gone, the signs track alone leaves the dialogue untranslated. The
// result holds the new dispositions by stream index.
func subtitleDispositions(p Probe, kind string, audio []Stream) map[int]map[string]int {
	if (kind != "anime" && kind != "anime-movies") || len(audio) == 0 {
		return nil
	}
	for _, s := range audio {
		if s.Tags["language"] != "jpn" {
			return nil
		}
	}
	subs := []Stream{}
	for _, s := range p.Streams {
		if s.Type == "subtitle" {
			subs = append(subs, s)
		}
	}
	i := slices.IndexFunc(subs, func(s Stream) bool { return s.Disposition["default"] != 0 })
	if i < 0 || !partialSubtitle(subs[i]) {
		return nil
	}
	partial := subs[i]
	j := slices.IndexFunc(subs, func(s Stream) bool {
		return !partialSubtitle(s) && s.Tags["language"] == partial.Tags["language"]
	})
	if j < 0 {
		return nil
	}
	full := subs[j]
	cleared := maps.Clone(partial.Disposition)
	cleared["default"], cleared["forced"] = 0, 0
	chosen := maps.Clone(full.Disposition)
	if chosen == nil {
		chosen = map[string]int{}
	}
	chosen["default"] = 1
	return map[int]map[string]int{partial.Index: cleared, full.Index: chosen}
}
func lossless(s Stream) bool {
	return s.Codec == "flac" || s.Codec == "truehd" || s.Codec == "alac" || strings.HasPrefix(s.Codec, "pcm_") || (s.Codec == "dts" && (strings.Contains(strings.ToUpper(s.Profile), "MA") || strings.Contains(strings.ToUpper(s.Profile), "MASTER")))
}
func opusRate(ch int) int64 {
	if ch > 6 {
		return 512000
	}
	if ch > 2 {
		return 384000
	}
	return 160000
}
func Estimate(p Probe, kind, profile string) int64 {
	v, err := p.Video()
	if err != nil {
		return 0
	}
	rate := 1550000.0
	if profile == "high" || profile == Upscale {
		rate = 2100000
	}
	width, height := v.Width, v.Height
	if profile == Upscale {
		width, height = UpscaleSize(width, height)
	}
	rate *= float64(width) * float64(height) / (1920 * 1080)
	for _, a := range keptAudio(p, kind) {
		if toOpus(a, profile) {
			rate += float64(opusRate(a.Channels))
		} else {
			b, _ := strconv.ParseFloat(a.BitRate, 64)
			if b <= 0 {
				for _, key := range []string{"BPS", "BPS-eng"} {
					if value, e := strconv.ParseFloat(a.Tags[key], 64); e == nil && value > 0 {
						b = value
						break
					}
				}
			}
			if b <= 0 {
				b = float64(opusRate(a.Channels))
			}
			rate += b
		}
	}
	return int64(p.Duration() * rate / 8)
}

// Jellyfin FFmpeg 7 QSV settings were measured on the owner's UHD 770,
// checked 2026-11-08. Debian's QSV runtime is not a substitute. Metadata and
// dispositions are mapped explicitly so removing an audio stream keeps them.
// Anime without its dub gets the full subtitles as default, not signs only.
func Arguments(p Probe, kind, profile, input, output string, gpu bool) []string {
	if gpu {
		return ArgumentsFor(p, kind, profile, input, output, QSV)
	}
	return ArgumentsFor(p, kind, profile, input, output, CPU)
}

// VideoEncoder picks the video encoder. Streams, metadata and audio are the
// same for all of them, so verification treats their results alike.
type VideoEncoder int

const (
	CPU VideoEncoder = iota
	QSV
	// NVENC is the remote encoder's NVIDIA GPU, like the home PC's RTX 4070.
	NVENC
)

// ArgumentsFor builds the FFmpeg arguments for one encoder.
func ArgumentsFor(p Probe, kind, profile, input, output string, encoder VideoEncoder) []string {
	return argumentsFor(p, kind, profile, input, output, encoder, "")
}

// UpscaleArguments builds the arguments of an Upscale job for the paired
// NVIDIA encoder. shader is the Anime4K file for anime; other kinds use
// libplacebo's own upscaler.
func UpscaleArguments(p Probe, kind, input, output, shader string) []string {
	return argumentsFor(p, kind, Upscale, input, output, NVENC, shader)
}

// AnimeKind is true for the library folders that hold anime.
func AnimeKind(kind string) bool { return kind == "anime" || kind == "anime-movies" }

// upscaleFilter scales the video to 4K with libplacebo on Vulkan. It takes
// the decoded frames and returns 10-bit frames for hevc_nvenc. Color options
// default to the source's. Options checked in vf_libplacebo.c of
// jellyfin-ffmpeg v7.1.4-3 on 8 December 2026.
func upscaleFilter(video Stream, shader string) string {
	w, h := UpscaleSize(video.Width, video.Height)
	f := fmt.Sprintf("libplacebo=w=%d:h=%d:upscaler=ewa_lanczossharp:format=p010le", w, h)
	if shader != "" {
		// iglo-encoder writes the shader to a path without characters that
		// filter graph parsing treats as special.
		f += ":custom_shader_path=" + shader
	}
	return f
}

func argumentsFor(p Probe, kind, profile, input, output string, encoder VideoEncoder, shader string) []string {
	a := []string{"-nostdin", "-v", "error", "-n", "-progress", "pipe:1"}
	switch {
	case encoder == QSV:
		a = append(a, "-init_hw_device", "vaapi=va:/dev/dri/renderD128", "-init_hw_device", "qsv=qs@va", "-filter_hw_device", "qs", "-hwaccel", "qsv", "-hwaccel_output_format", "qsv")
	case encoder == NVENC && profile == Upscale:
		// The libplacebo of jellyfin-ffmpeg v7.1.4-3 is not linked against
		// the Vulkan loader, so it can't make a device of its own: "No
		// vkGetInstanceProcAddr function provided". FFmpeg makes the device
		// and hands it to the filter. Tried on an RTX 4070, 8 December 2026.
		a = append(a, "-init_hw_device", "vulkan=vk", "-filter_hw_device", "vk")
	case encoder == NVENC:
		// An upscale decodes on the CPU, because libplacebo takes system
		// frames and has no CUDA import.
		a = append(a, "-hwaccel", "cuda", "-hwaccel_output_format", "cuda")
	}
	video, _ := p.Video()
	a = append(a, "-protocol_whitelist", "file,pipe", "-format_whitelist", "matroska,webm", "-i", input, "-map", fmt.Sprintf("0:%d", video.Index))
	covers := coverStreams(p)
	for _, cover := range covers {
		a = append(a, "-map", fmt.Sprintf("0:%d", cover.Index))
	}
	audio := keptAudio(p, kind)
	for _, s := range audio {
		a = append(a, "-map", fmt.Sprintf("0:%d", s.Index))
	}
	a = append(a, "-map", "0:s?", "-map", "0:t?", "-map_metadata", "0", "-map_chapters", "0", "-c:v", "copy", "-c:a", "copy", "-c:s", "copy", "-c:t", "copy")
	// Jellyfin FFmpeg v7.1.4-3, checked 2026-12-12. matroskaenc.c writes
	// global metadata as tags. FFprobe reports it under format.tags.
	if profile == Upscale {
		a = append(a, "-metadata:g", upscaleProfileTag+"="+Upscale)
	}
	switch encoder {
	case NVENC:
		// Settings from 4K HLG samples of Blue Planet III on an RTX 4070,
		// 2 December 2026: without spatial or temporal AQ, cq26 was about
		// 10 to 25% smaller than QSV High at the same VMAF and looked as
		// good as the original on the TV. AQ moved bits to flat areas and
		// lost detail in particles. Options checked in the FFmpeg n7.1
		// source of nvenc_hevc.c and vf_scale_cuda.c on 3 December 2026.
		q := "28"
		if profile == "high" || profile == Upscale {
			q = "26"
		}
		if profile == Upscale {
			a = append(a, "-filter:v:0", upscaleFilter(video, shader))
		} else if video.Depth() < 10 {
			// Main10 needs 10-bit frames, like QSV: convert on the GPU.
			a = append(a, "-filter:v:0", "scale_cuda=format=p010le")
		}
		a = append(a, "-c:v:0", "hevc_nvenc", "-profile:v:0", "main10", "-preset:v:0", "p7", "-tune:v:0", "hq", "-rc:v:0", "vbr", "-cq:v:0", q, "-b:v:0", "0",
			"-multipass:v:0", "fullres", "-rc-lookahead:v:0", "32", "-bf:v:0", "3", "-b_ref_mode:v:0", "middle")
	case QSV:
		q := "21"
		if profile == "high" {
			q = "17"
		}
		if video.Depth() < 10 {
			// QSV decodes an 8-bit source to 8-bit surfaces, and hevc_qsv
			// refuses Main10 for those: "Current profile is unsupported",
			// exit status 218. Convert to P010 on the GPU first. Jellyfin
			// FFmpeg 7.1.4-3 on the UHD 770, checked 2026-11-20.
			a = append(a, "-filter:v:0", "vpp_qsv=format=p010")
		}
		a = append(a, "-c:v:0", "hevc_qsv", "-profile:v:0", "main10", "-preset:v:0", "veryslow", "-global_quality:v:0", q)
	default:
		q := "19"
		if profile == "high" {
			q = "17"
		}
		a = append(a, "-c:v:0", "libx265", "-preset:v:0", "slow", "-crf:v:0", q, "-pix_fmt:v:0", "yuv420p10le", "-x265-params:v:0", "aq-mode=3:no-sao=1:pools=2:frame-threads=2")
	}
	groups := map[string]int{}
	selected := []Stream{}
	v, _ := p.Video()
	selected = append(selected, v)
	selected = append(selected, covers...)
	selected = append(selected, audio...)
	for _, typ := range []string{"subtitle", "attachment"} {
		for _, s := range p.Streams {
			if s.Type == typ {
				selected = append(selected, s)
			}
		}
	}
	specs := map[string]string{"video": "v", "audio": "a", "subtitle": "s", "attachment": "t"}
	subtitles := subtitleDispositions(p, kind, audio)
	for _, s := range selected {
		spec := fmt.Sprintf("%s:%d", specs[s.Type], groups[s.Type])
		groups[s.Type]++
		dispositions := s.Disposition
		if d, ok := subtitles[s.Index]; ok && s.Type == "subtitle" {
			dispositions = d
		}
		names := []string{}
		for name, on := range dispositions {
			if on != 0 {
				names = append(names, name)
			}
		}
		// Sort map keys for stable command arguments and tests.
		slices.Sort(names)
		disposition := "0"
		if len(names) > 0 {
			disposition = strings.Join(names, "+")
		}
		a = append(a, "-disposition:"+spec, disposition)
		if (s.Type == "video" && s.Disposition["attached_pic"] == 0) || (s.Type == "audio" && toOpus(s, profile)) {
			for _, tag := range statisticsTags(s.Tags) {
				a = append(a, "-metadata:s:"+spec, tag+"=")
			}
		}
		if s.Type == "audio" && toOpus(s, profile) {
			a = append(a, "-c:"+spec, "libopus", "-b:"+spec, strconv.FormatInt(opusRate(s.Channels)/1000, 10)+"k")
			if s.Channels > 2 {
				a = append(a, "-mapping_family:"+spec, "1")
			}
		}
	}
	return append(a, output)
}
func statisticsTags(tags map[string]string) []string {
	out := []string{}
	for tag := range tags {
		upper := strings.ToUpper(tag)
		if strings.HasPrefix(upper, "_STATISTICS_") {
			out = append(out, tag)
			continue
		}
		for _, base := range []string{"BPS", "NUMBER_OF_BYTES", "NUMBER_OF_FRAMES", "DURATION"} {
			if upper == base || strings.HasPrefix(upper, base+"-") {
				out = append(out, tag)
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

// Verify checks a shrink result against its source.
func Verify(src, out Probe, kind string) error { return VerifyFor(src, out, kind, "") }

// VerifyFor checks a result of profile against its source. An Upscale result
// has the 4K size of UpscaleSize instead of the source's.
func VerifyFor(src, out Probe, kind, profile string) error {
	if reason := src.UnsupportedReason(); reason != "" {
		return errors.New(reason)
	}
	if reason := out.UnsupportedReason(); reason != "" {
		return errors.New(reason)
	}
	d, v := src.VideoDuration(), out.VideoDuration()
	if !validDuration(d) || !validDuration(v) || math.Round(math.Abs(v-d)*1e9) > math.Round(math.Min(3, 1+d*0.001)*1e9) {
		return errors.New("video duration verification failed")
	}
	if len(src.Chapters) != len(out.Chapters) {
		return errors.New("chapter count verification failed")
	}
	count := func(p Probe, typ string) int {
		n := 0
		for _, s := range p.Streams {
			if s.Type == typ {
				n++
			}
		}
		return n
	}
	if count(out, "video") != 1+len(coverStreams(src)) {
		return errors.New("video stream verification failed")
	}
	covers, originalCovers := coverStreams(out), coverStreams(src)
	if len(covers) != len(originalCovers) {
		return errors.New("cover image verification failed")
	}
	for i, cover := range covers {
		before := originalCovers[i]
		if cover.Codec != before.Codec || cover.Width != before.Width || cover.Height != before.Height {
			return errors.New("cover image verification failed")
		}
	}
	video, _ := out.Video()
	sourceVideo, _ := src.Video()
	width, height := sourceVideo.Width, sourceVideo.Height
	if profile == Upscale {
		width, height = UpscaleSize(width, height)
	}
	if video.Codec != "hevc" || video.Depth() != 10 || video.Width != width || video.Height != height {
		return errors.New("HEVC Main10 verification failed")
	}
	if sourceVideo.DolbyVision() {
		return errors.New("Dolby Vision is not supported")
	}
	if src.HDR10Plus || src.needsFrameCheck() {
		return errors.New("HDR10+ is not supported")
	}
	if err := verifyHDR(sourceVideo, video); err != nil {
		return err
	}
	for _, typ := range []string{"subtitle", "attachment"} {
		if count(src, typ) != count(out, typ) {
			return fmt.Errorf("%s stream verification failed", typ)
		}
	}
	expected := keptAudio(src, kind)
	actual := []Stream{}
	for _, s := range out.Streams {
		if s.Type == "audio" {
			actual = append(actual, s)
		}
	}
	if len(expected) != len(actual) {
		return errors.New("audio stream count verification failed")
	}
	for i, s := range expected {
		codec := s.Codec
		if toOpus(s, profile) {
			codec = "opus"
		}
		if actual[i].Codec != codec || actual[i].Channels != s.Channels || actual[i].Tags["language"] != s.Tags["language"] {
			return errors.New("audio stream verification failed")
		}
	}
	return nil
}

var ErrNotSmaller = errors.New("result is not below 90 percent of source size")

func CheckSize(source, result int64) error {
	if result <= 0 || float64(result) >= float64(source)*0.9 {
		return ErrNotSmaller
	}
	return nil
}

// ErrTooBig stops an upscale that would take much more room than its source.
var ErrTooBig = errors.New("result is more than twice the source size")

// CheckSizeFor checks a result's size for its profile. An upscale may be
// bigger than its source, up to twice its size.
func CheckSizeFor(profile string, source, result int64) error {
	if profile != Upscale {
		return CheckSize(source, result)
	}
	if result <= 0 || result > 2*source {
		return ErrTooBig
	}
	return nil
}

type Encoder struct {
	FFmpeg, FFprobe string
	GPU             bool
}

func NewEncoder() *Encoder {
	return &Encoder{FFmpeg: "/usr/lib/jellyfin-ffmpeg/ffmpeg", FFprobe: "/usr/lib/jellyfin-ffmpeg/ffprobe"}
}

// Process groups let cancellation stop nice/ionice and all their children.
func lowCommand(ctx context.Context, binary string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "nice", append([]string{"-n", "15", "ionice", "-c", "3", binary}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, errors.New("tool output too large")
	}
	return b.Buffer.Write(p)
}
func (e *Encoder) Probe(ctx context.Context, f *os.File) (Probe, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	f.Seek(0, 0)
	cmd := lowCommand(ctx, e.FFprobe, "-v", "error", "-protocol_whitelist", "file,pipe", "-format_whitelist", "mov,matroska,webm,avi,mpegts,mpeg", "-show_streams", "-show_format", "-show_chapters", "-of", "json", "/dev/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	b := &limitedBuffer{limit: 1 << 20}
	cmd.Stdout = b
	cmd.Stderr = &limitedBuffer{limit: 8192}
	if err := cmd.Run(); err != nil {
		return Probe{}, fmt.Errorf("ffprobe failed: %w", err)
	}
	var p Probe
	if err := json.Unmarshal(b.Bytes(), &p); err != nil {
		return p, err
	}
	d := p.Duration()
	v, err := p.Video()
	if err != nil || d <= 0 || math.IsNaN(d) || math.IsInf(d, 0) || v.Width <= 0 || v.Height <= 0 {
		return p, errors.New("invalid video probe")
	}
	if p.needsFrameCheck() {
		plus, static, err := e.checkFrames(ctx, f)
		if err != nil {
			return p, err
		}
		p.addFrames(plus, static)
	}
	return p, nil
}

// addFrames stores what checkFrames found. HDR10 data from the frames only
// fills in what the stream probe lacks.
func (p *Probe) addFrames(plus bool, static []SideData) {
	v, err := p.Video()
	if err != nil {
		return
	}
	for i, s := range p.Streams {
		if s.Index != v.Index {
			continue
		}
		for _, d := range static {
			if _, ok := s.sideData(d.Type); !ok {
				p.Streams[i].SideData = append(p.Streams[i].SideData, d)
			}
		}
	}
	p.HDR10Plus = plus
	p.FramesChecked = true
}

// checkFrames decodes the first three video frames. The HEVC decoder attaches
// HDR10+ SEI to each frame as AV_FRAME_DATA_DYNAMIC_HDR_PLUS, named
// hdr10Plus (hevc/hevcdec.c and libavutil/frame.c, Jellyfin FFmpeg
// v7.1.4-3, checked 2026-12-02). Re-encoding would drop it for good, so these
// files are skipped.
func (e *Encoder) checkFrames(ctx context.Context, f *os.File) (bool, []SideData, error) {
	f.Seek(0, 0)
	cmd := lowCommand(ctx, e.FFprobe, "-v", "error", "-protocol_whitelist", "file,pipe", "-format_whitelist", "mov,matroska,webm,avi,mpegts,mpeg", "-read_intervals", "%+#3", "-select_streams", "v:0", "-show_frames", "-of", "json", "/dev/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	b := &limitedBuffer{limit: 1 << 20}
	cmd.Stdout = b
	cmd.Stderr = &limitedBuffer{limit: 8192}
	if err := cmd.Run(); err != nil {
		return false, nil, fmt.Errorf("ffprobe frames failed: %w", err)
	}
	return parseFrames(b.Bytes())
}

// parseFrames also returns the HDR10 mastering display and light level data
// of the first frames. Some files carry it only in the HEVC stream and not
// in the Matroska Colour element, so the stream probe shows none, and
// verification would have nothing to compare. A sample muxed by FFmpeg 9
// did that; hevc_qsv in Jellyfin FFmpeg 7.1.4-3 kept the data anyway,
// checked on the UHD 770 on 2 December 2026.
func parseFrames(data []byte) (bool, []SideData, error) {
	var out struct {
		Frames []struct {
			SideData []SideData `json:"side_data_list"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return false, nil, err
	}
	if len(out.Frames) == 0 {
		return false, nil, errors.New("ffprobe decoded no frames")
	}
	plus := false
	var static []SideData
	seen := map[string]bool{}
	for _, frame := range out.Frames {
		for _, d := range frame.SideData {
			switch {
			case d.Type == hdr10Plus:
				plus = true
			case (d.Type == masteringDisplay || d.Type == contentLightLevel) && !seen[d.Type]:
				seen[d.Type] = true
				static = append(static, d)
			}
		}
	}
	return plus, static, nil
}
func (e *Encoder) DetectGPU(ctx context.Context) bool {
	e.GPU = false
	if _, err := os.Stat("/dev/dri/renderD128"); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := lowCommand(ctx, e.FFmpeg, "-nostdin", "-v", "error", "-init_hw_device", "vaapi=va:/dev/dri/renderD128", "-init_hw_device", "qsv=qs@va", "-filter_hw_device", "qs", "-f", "lavfi", "-i", "color=s=128x128:d=0.2", "-vf", "format=p010le,hwupload=extra_hw_frames=16", "-c:v", "hevc_qsv", "-profile:v", "main10", "-preset", "veryslow", "-global_quality:v", "21", "-f", "null", "-")
	cmd.Stdout = &limitedBuffer{limit: 8192}
	cmd.Stderr = &limitedBuffer{limit: 8192}
	e.GPU = cmd.Run() == nil
	return e.GPU
}
func (e *Encoder) Encode(ctx context.Context, f *os.File, out string, p Probe, kind, profile string, progress func(float64)) error {
	if reason := p.UnsupportedReason(); reason != "" {
		return errors.New(reason)
	}
	cmd := lowCommand(ctx, e.FFmpeg, Arguments(p, kind, profile, "/dev/fd/3", out, e.GPU)...)
	cmd.ExtraFiles = []*os.File{f}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr := &limitedBuffer{limit: 32768}
	cmd.Stderr = stderr
	if err = cmd.Start(); err != nil {
		return err
	}
	scanErr := readProgress(pipe, p, progress)
	err = cmd.Wait()
	if err != nil {
		if reason := firstError(stderr.String()); reason != "" {
			return fmt.Errorf("ffmpeg failed: %w: %s", err, reason)
		}
		return fmt.Errorf("ffmpeg failed: %w", err)
	}
	return scanErr
}

// firstError is the first line FFmpeg wrote with -v error. It names the cause;
// later lines only report the failure spreading. libva writes its own info
// lines to the same stream, so those are skipped. Paths in it are library
// paths that the job already shows.
func firstError(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "libva info:") {
			continue
		}
		if len(line) > 300 {
			line = line[:300]
		}
		return line
	}
	return ""
}
