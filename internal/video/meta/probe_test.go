package meta

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestProbeFrameRate(t *testing.T) {
	for _, tt := range []struct {
		name, average, nominal string
		want                   *FrameRate
	}{
		{"prefer average", "24000/1001", "25/1", &FrameRate{Num: 24000, Den: 1001}},
		{"whole rate", "25/1", "50/1", &FrameRate{Num: 25, Den: 1}},
		{"fallback from zero", "0/0", "25/1", &FrameRate{Num: 25, Den: 1}},
		{"fallback from missing", "", "25/1", &FrameRate{Num: 25, Den: 1}},
		{"zero rates", "0/0", "0/0", nil},
		{"unknown rates", "N/A", "", nil},
		{"invalid rates", "25/0", "-1/1", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := fmt.Appendf(nil, `{"streams":[{"codec_type":"video","avg_frame_rate":%q,"r_frame_rate":%q}]}`, tt.average, tt.nominal)
			result, err := parseProbe(data, "sample.mkv")
			if err != nil {
				t.Fatal(err)
			}
			got := result.VideoDisplay.FrameRate
			if tt.want == nil && got != nil || tt.want != nil && (got == nil || *got != *tt.want) {
				t.Errorf("frame rate = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestProbeVideoColor(t *testing.T) {
	result, err := parseProbe([]byte(`{"streams":[
		{"codec_type":"video","codec_name":"mjpeg","pix_fmt":"yuvj420p","disposition":{"attached_pic":1}},
		{"codec_type":"video","codec_name":"hevc","pix_fmt":"yuv420p10le","color_range":"tv",
		"color_primaries":"bt2020","color_transfer":"smpte2084","color_space":"bt2020nc"}
	]}`), "hdr.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if v := result.Media.Video; v.HDRFormat != "hdr10" || v.BitDepth != 10 {
		t.Fatalf("HDR video = %+v", v)
	}
	d := result.VideoDisplay
	for _, field := range []struct {
		got  *string
		want string
	}{
		{d.ColorRange, "tv"},
		{d.ColorPrimaries, "bt2020"},
		{d.ColorTransfer, "smpte2084"},
		{d.ColorSpace, "bt2020nc"},
		{d.PixelFormat, "yuv420p10le"},
	} {
		if field.got == nil || *field.got != field.want {
			t.Errorf("missing or incorrect value for %q", field.want)
		}
	}

	result, err = parseProbe([]byte(`{"streams":[{"codec_type":"video","color_range":"pc",
		"color_primaries":"unknown","color_transfer":"unspecified","color_space":"reserved","pix_fmt":"N/A"}]}`), "sample.mkv")
	if err != nil {
		t.Fatal(err)
	}
	d = result.VideoDisplay
	if d.ColorRange == nil || *d.ColorRange != "pc" || d.ColorPrimaries != nil ||
		d.ColorTransfer != nil || d.ColorSpace != nil || d.PixelFormat != nil {
		t.Fatalf("unexpected full range or unknown values: %+v", d)
	}
}

func TestFFProbe(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatal("ffmpeg is installed but ffprobe is missing")
	}
	path := filepath.Join(t.TempDir(), "sample.mkv")
	cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", "color=size=64x64:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440", "-t", "2", "-c:v", "mpeg4", "-c:a", "aac",
		"-metadata", "title=Probe sample", "-metadata:s:a:0", "language=eng", path)
	if err := cmd.Run(); err != nil {
		t.Fatalf("sample generation failed: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal("open sample failed")
	}
	defer file.Close()
	result, err := NewFFProbe(ffprobe, 10*time.Second, 1).Probe(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	m := result.Media
	if m == nil || m.Video == nil || m.Video.Codec != "mpeg4" || m.Container != "matroska" || m.DurationMS == nil ||
		*m.DurationMS < 1900 || *m.DurationMS > 2200 || len(m.AudioTracks) != 1 || m.AudioTracks[0].Language != "en" ||
		result.Tags.Title != "Probe sample" || *m.AudioTracks[0].EmbeddedOrder != 0 {
		t.Fatalf("unexpected probe result %+v", m)
	}
}

func TestHDRHints(t *testing.T) {
	for _, test := range []struct{ name, transfer, side, want string }{
		{"PQ", "smpte2084", "", "hdr10"},
		{"HLG", "arib-std-b67", "", "hlg"},
		{"HDR10+", "smpte2084", "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)", "hdr10_plus"},
		{"Dolby Vision", "smpte2084", "DOVI configuration record", "dolby_vision"},
		{"SDR", "bt709", "", "sdr"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := probeStream{PixelFormat: "yuv420p10le", ColorTransfer: test.transfer}
			stream.SideData = append(stream.SideData, sideData{Type: test.side})
			v := videoInfo(stream)
			if v.HDRFormat != test.want || v.BitDepth != 10 {
				t.Fatalf("video info %+v", v)
			}
		})
	}
}

func TestProbeFrameSize(t *testing.T) {
	for _, tt := range []struct {
		name, stream  string
		width, height int
	}{
		{"both known", `"width":3840,"height":2160`, 3840, 2160},
		{"missing height", `"width":1920`, 0, 0},
		{"zero size", `"width":0,"height":0`, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseProbe([]byte(`{"streams":[{"codec_type":"video","codec_name":"h264",`+tt.stream+`}]}`), "size.mkv")
			if err != nil {
				t.Fatal(err)
			}
			d := result.VideoDisplay
			if tt.width == 0 {
				if d.Width != nil || d.Height != nil {
					t.Fatalf("size = %v x %v, want null", d.Width, d.Height)
				}
				return
			}
			if d.Width == nil || d.Height == nil || *d.Width != tt.width || *d.Height != tt.height {
				t.Fatalf("size = %v x %v, want %d x %d", d.Width, d.Height, tt.width, tt.height)
			}
		})
	}
}
