package meta

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type FrameInterval struct {
	StartMS, SeekMS, EndMS int64
	Width                  int
}

type FrameGrabber interface {
	GrabFrame(ctx context.Context, file *os.File, interval FrameInterval, jpeg io.Writer) error
}

var (
	errFrame            = errors.New("video frame grab failed")
	ErrFrameUnavailable = errors.New("video frame grab unavailable")
)

// GrabFrame uses the FFmpeg binary beside the configured FFprobe or on PATH.
func (p *FFProbe) GrabFrame(ctx context.Context, file *os.File, interval FrameInterval, jpeg io.Writer) error {
	binary := "ffmpeg"
	if filepath.Base(p.binary) != p.binary {
		probe, err := filepath.Abs(p.binary)
		if err != nil {
			return ErrFrameUnavailable
		}
		binary = filepath.Join(filepath.Dir(probe), binary)
	}
	ffmpeg, err := exec.LookPath(binary)
	if err != nil {
		return ErrFrameUnavailable
	}
	keyframes, err := p.keyframeOption(ctx, ffmpeg)
	if err != nil {
		return err
	}
	if !keyframes && (interval.Width <= 0 || interval.Width > 1920) {
		return ErrFrameUnavailable
	}
	// FFmpeg 7.1.6 uses nokey to discard non-keyframes. With input seek
	// and noaccurate_seek, it retains the keyframe before the seek point.
	// Checked for the Debian 13 package on 2026-12-12.
	args := []string{"-n", "15", ffmpeg,
		"-v", "error", "-nostdin", "-threads", "1", "-filter_threads", "1",
		"-protocol_whitelist", "fd", "-fd", "3",
		"-format_whitelist", "matroska,webm,mov,mp4,m4a,3gp,3g2,mpegts,avi,mpeg,asf,flv,ogg"}
	filter := "scale=w='min(1280,iw)':h='min(2560,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2"
	readMS := interval.EndMS - interval.SeekMS
	if keyframes {
		args = append(args, "-skip_frame", "nokey", "-noaccurate_seek", "-copyts", "-start_at_zero")
		// End the read at the seek point if the preceding keyframe cannot be used.
		readMS = 1
		start := strconv.FormatInt(interval.StartMS, 10)
		seek := strconv.FormatInt(interval.SeekMS, 10)
		filter = "select='between(t," + start + "/1000," + seek + "/1000)'," + filter
	}
	args = append(args,
		"-ss", strconv.FormatInt(interval.SeekMS, 10)+"ms", "-t", strconv.FormatInt(readMS, 10)+"ms", "-i", "fd:",
		"-map", "0:V:0", "-frames:v", "1",
		"-vf", filter,
		"-c:v", "mjpeg", "-threads", "1", "-f", "image2pipe", "pipe:1")
	cmd := exec.CommandContext(ctx, "nice", args...)
	cmd.ExtraFiles = []*os.File{file}
	cmd.Stdout = jpeg
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() == 126 || exit.ExitCode() == 127 {
			return ErrFrameUnavailable
		}
		return errFrame
	}
	return nil
}

func (p *FFProbe) keyframeOption(ctx context.Context, binary string) (bool, error) {
	p.frameMu.Lock()
	defer p.frameMu.Unlock()
	if p.frameOption == nil {
		help, err := exec.CommandContext(ctx, binary, "-hide_banner", "-h", "full").Output()
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return false, ErrFrameUnavailable
		}
		text := string(help)
		p.frameOption = new(strings.Contains(text, "-skip_frame ") && strings.Contains(text, " nokey "))
	}
	return *p.frameOption, nil
}
