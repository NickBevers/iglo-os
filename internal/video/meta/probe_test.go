package meta

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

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
