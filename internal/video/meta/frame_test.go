package meta

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestGrabFrameUsesPreviousKeyframeWithinEpisode(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is missing")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "keyframes.mp4")
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error",
		"-f", "lavfi", "-i", "color=blue:s=160x90:r=10:d=2",
		"-f", "lavfi", "-i", "color=red:s=160x90:r=10:d=2",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0",
		"-c:v", "libx264", "-threads", "1", "-g", "20", "-sc_threshold", "0", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("encode keyframe fixture: %v\n%s", err, out)
	}
	probe := NewFFProbe(filepath.Join(filepath.Dir(ffmpeg), "ffprobe"), 0, 1)
	keyframes, err := probe.keyframeOption(ctx, ffmpeg)
	if err != nil || !keyframes {
		t.Fatalf("FFmpeg did not expose skip_frame nokey: %v", err)
	}
	grab := func(start int64) (data bytes.Buffer, err error) {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		err = probe.GrabFrame(ctx, file, FrameInterval{StartMS: start, SeekMS: 2700, EndMS: 3900, Width: 160}, &data)
		return data, err
	}
	data, err := grab(1800)
	if err != nil {
		t.Fatal(err)
	}
	image, err := jpeg.Decode(&data)
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := image.At(80, 45).RGBA()
	if image.Bounds().Dx() != 160 || image.Bounds().Dy() != 90 || r <= b {
		t.Fatal("expected the red keyframe at two seconds")
	}
	data, _ = grab(2200)
	if data.Len() != 0 {
		t.Fatal("grab returned a keyframe outside the episode interval")
	}
}
