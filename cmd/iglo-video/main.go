package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/api"
	"iglo/internal/video/meta"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

type options struct {
	media, libraries, data, lan, control, cert, key, credential, ffprobe string
	webhook, webhookToken                                                string
	interval                                                             time.Duration
}

type libraryConfig struct {
	ShareID    string                `json:"share_id"`
	ShareLabel string                `json:"share_label"`
	Libraries  []video.LibraryConfig `json:"libraries"`
}

func main() {
	var o options
	flag.StringVar(&o.media, "media-root", "/data/media", "Root of the Videos share")
	flag.StringVar(&o.libraries, "library-config", "", "Library configuration JSON file")
	flag.StringVar(&o.data, "data-dir", "/var/lib/iglo-video", "Directory for service state")
	flag.StringVar(&o.lan, "listen", ":8791", "LAN HTTPS listen address")
	flag.StringVar(&o.control, "control-listen", ":8792", "Manager HTTPS listen address")
	flag.StringVar(&o.cert, "cert", "", "TLS certificate PEM file")
	flag.StringVar(&o.key, "key", "", "TLS private key PEM file")
	flag.StringVar(&o.credential, "control-credential-file", "", "File containing the manager bearer credential")
	flag.StringVar(&o.webhook, "webhook-listen", "", "Arr webhook HTTP listen address")
	flag.StringVar(&o.webhookToken, "webhook-token-file", "", "Private file containing the Arr webhook token")
	flag.StringVar(&o.ffprobe, "ffprobe", "ffprobe", "Path to ffprobe")
	flag.DurationVar(&o.interval, "scan-interval", 15*time.Minute, "Interval between library scans")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o); err != nil {
		slog.Error("Video service stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options) error {
	if o.libraries == "" || o.cert == "" || o.key == "" || o.credential == "" || o.interval <= 0 {
		return errors.New("library-config, cert, key and control-credential-file are required, and scan-interval must be positive")
	}
	c, err := readConfig(o.libraries)
	if err != nil {
		return err
	}
	cert, err := newTLSCertificate(o.cert, o.key)
	if err != nil {
		return errors.New("load video TLS certificate and key")
	}
	raw, err := readControlCredential(o.credential)
	if err != nil {
		return err
	}
	credential := strings.TrimSpace(string(raw))
	if credential == "" || strings.ContainsAny(credential, " \t\r\n,") || len(credential) > 1024 {
		return errors.New("the manager credential file must contain one bearer credential")
	}
	if err := os.MkdirAll(o.data, 0700); err != nil {
		return fmt.Errorf("create video data directory: %w", err)
	}
	key, err := pairingKey(o.data)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dbPath := filepath.Join(o.data, "video.sqlite")
	db, err := store.Open(ctx, store.Options{DatabasePath: dbPath, MediaRoot: o.media})
	if err != nil {
		return err
	}
	defer db.Close()
	scanner, err := scan.New(ctx, db, meta.NewFFProbe(o.ffprobe, 20*time.Second, 2), scan.Config{
		Libraries: c.Libraries, Interval: o.interval,
	})
	if err != nil {
		return err
	}
	if err := seedViewer(ctx, db); err != nil {
		return err
	}
	service, err := api.New(api.Config{
		Store: db, Scanner: scanner, DatabasePath: dbPath, ControlCredential: credential, PairingKey: key,
		ShareID: c.ShareID, ShareLabel: c.ShareLabel,
	})
	if err != nil {
		return err
	}
	defer service.Close()
	if err := service.Recover(ctx); err != nil {
		return err
	}
	lan, err := net.Listen("tcp", o.lan)
	if err != nil {
		return fmt.Errorf("bind video LAN listener: %w", err)
	}
	defer lan.Close()
	control, err := net.Listen("tcp", o.control)
	if err != nil {
		return fmt.Errorf("bind video control listener: %w", err)
	}
	defer control.Close()

	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	defer signal.Stop(reload)
	lanServer := httpsServer(service.LAN(), cert.get)
	controlServer := httpsServer(service.Control(), cert.get)

	var webhookServer *http.Server
	var webhook net.Listener
	if o.webhook != "" || o.webhookToken != "" {
		token, err := readWebhookToken(o.webhookToken)
		if err != nil {
			return err
		}
		if token == credential {
			return errors.New("the webhook and manager credentials must differ")
		}
		host, _, err := net.SplitHostPort(o.webhook)
		ip := net.ParseIP(host)
		if err != nil || ip.To4() == nil || !ip.IsPrivate() {
			return errors.New("the webhook listener needs a private IPv4 address and port")
		}
		webhook, err = net.Listen("tcp4", o.webhook)
		if err != nil {
			return fmt.Errorf("bind video webhook listener: %w", err)
		}
		defer webhook.Close()
		webhookServer = &http.Server{
			Handler:           api.NewArrWebhook(token, scanner.QueueMediaPaths),
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
			WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second,
			MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		}
	}
	errs := make(chan error, 3)
	var group sync.WaitGroup
	group.Go(func() { errs <- lanServer.ServeTLS(lan, "", "") })
	group.Go(func() { errs <- controlServer.ServeTLS(control, "", "") })
	if webhookServer != nil {
		group.Go(func() { errs <- webhookServer.Serve(webhook) })
	}
	group.Go(func() { scanner.Run(ctx) })
	group.Go(func() { service.Run(ctx) })
	group.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-reload:
				cert.reload()
			}
		}
	})

	select {
	case <-ctx.Done():
	case err = <-errs:
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	group.Go(func() { shutdownServer(shutdown, lanServer) })
	group.Go(func() { shutdownServer(shutdown, controlServer) })
	if webhookServer != nil {
		group.Go(func() { shutdownServer(shutdown, webhookServer) })
	}
	group.Go(func() { waitForScan(shutdown, scanner) })
	_ = service.Close()
	group.Wait()
	return err
}

func httpsServer(handler http.Handler, getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)) *http.Server {
	return &http.Server{
		Handler: handler, ConnContext: api.ConnContext, TLSConfig: &tls.Config{GetCertificate: getCertificate, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
	}
}

func shutdownServer(ctx context.Context, server *http.Server) {
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
	}
}

func waitForScan(ctx context.Context, scanner *scan.Scanner) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if id, _ := scanner.Active(); id == "" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func readSmallFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readLimited(file, limit)
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("file exceeds the size limit")
	}
	return data, err
}

func readControlCredential(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("read the manager credential file")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.New("read the manager credential file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("the manager credential file must be private")
	}
	data, err := readLimited(file, 4096)
	if err != nil {
		return nil, errors.New("read the manager credential file")
	}
	return data, nil
}

func readWebhookToken(file string) (string, error) {
	raw, err := readControlCredential(file)
	token := strings.TrimSpace(string(raw))
	if err != nil {
		return "", errors.New("read the private webhook token file")
	}
	if !video.ValidWebhookToken(token) {
		return "", errors.New("the webhook token file must contain one 32-byte hex token")
	}
	return token, nil
}

func readConfig(path string) (libraryConfig, error) {
	var cfg libraryConfig
	raw, err := readSmallFile(path, 1<<20)
	if err != nil {
		return cfg, fmt.Errorf("read library config: %w", err)
	}
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		err = json.Unmarshal(raw, &cfg.Libraries)
	} else {
		err = json.Unmarshal(raw, &cfg)
	}
	if err != nil || len(cfg.Libraries) == 0 {
		return cfg, errors.New("library config must contain a nonempty libraries array")
	}
	return cfg, nil
}

func pairingKey(dir string) ([32]byte, error) {
	var key [32]byte
	path := filepath.Join(dir, "pairing.key")
	data, err := readSmallFile(path, int64(len(key)))
	if err == nil && len(data) == len(key) {
		copy(key[:], data)
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return key, errors.New("read the stored pairing key")
	}
	rand.Read(key[:])
	temp, err := os.CreateTemp(dir, "pairing-*")
	if err != nil {
		return key, err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(key[:])
	if err := errors.Join(writeErr, temp.Sync(), temp.Close()); err != nil {
		return key, err
	}
	if err := os.Link(temp.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return pairingKey(dir)
		}
		return key, err
	}
	return key, nil
}

func seedViewer(ctx context.Context, db *store.Store) error {
	viewers, err := db.Viewers(ctx)
	if err != nil || len(viewers) != 0 {
		return err
	}
	libraries, err := db.LibraryStatus(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(libraries))
	for _, library := range libraries {
		ids = append(ids, library.ID)
	}
	_, err = db.SaveViewer(ctx, "", "Household", ids)
	return err
}
