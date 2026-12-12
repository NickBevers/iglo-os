package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"iglo/dev/videofixture/fixture"
)

func main() {
	dir := flag.String("dir", "", "Directory for fixture media, credentials and state")
	binary := flag.String("binary", "", "Use an existing iglo-video binary")
	lan := flag.Int("lan-port", 8791, "Local device HTTPS port")
	control := flag.Int("control-port", 8792, "Local control HTTPS port")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *dir, *binary, *lan, *control); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dir, binary string, lan, control int) error {
	if dir == "" || lan < 1 || lan > 65535 || control < 1 || control > 65535 || lan == control {
		return fmt.Errorf("provide -dir and use two distinct TCP ports")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	ffmpeg, _ := exec.LookPath("ffmpeg")
	lib, err := fixture.Build(ctx, dir, ffmpeg)
	if err != nil {
		return err
	}
	if !lib.HasMedia {
		fmt.Fprintln(os.Stderr, "ffmpeg is missing. Wrote NFOs, artwork and SRTs. The catalogue has no video files.")
	}
	files, err := fixture.CreateTLS(dir)
	if err != nil {
		return err
	}
	if binary == "" {
		binary = filepath.Join(dir, "iglo-video")
		build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/iglo-video")
		build.Stdout, build.Stderr = os.Stdout, os.Stderr
		if err := build.Run(); err != nil {
			return err
		}
	}
	service := exec.Command(binary,
		"-media-root", lib.Root, "-library-config", lib.ConfigPath, "-data-dir", filepath.Join(dir, "data"),
		"-listen", "127.0.0.1:"+strconv.Itoa(lan), "-control-listen", "127.0.0.1:"+strconv.Itoa(control),
		"-cert", files.Cert, "-key", files.Key, "-control-credential-file", files.Control,
	)
	service.Stdout, service.Stderr = os.Stdout, os.Stderr
	if err := service.Start(); err != nil {
		return err
	}
	fmt.Printf("LAN URL https://video.iglo.local:%d/api/v1\n", lan)
	fmt.Printf("Control URL https://video.iglo.local:%d/api/v1/control\n", control)
	fmt.Printf("CA file %s\nControl credential file %s\n", files.CA, files.Control)
	done := make(chan error, 1)
	go func() { done <- service.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = service.Process.Signal(syscall.SIGTERM)
	}
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		_ = service.Process.Kill()
		<-done
	}
	return nil
}
