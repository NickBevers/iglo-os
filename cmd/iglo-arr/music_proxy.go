package main

import (
	"errors"
	"net/http"
	"os"
	"time"

	"iglo/internal/musicproxy"
)

func serveMusicProxy(args []string) error {
	if len(args) != 0 {
		return errors.New("unexpected Music proxy arguments")
	}
	const ready = "/run/iglo-music-proxy/ready"
	password, err := os.ReadFile(musicproxy.PasswordFile)
	if err != nil {
		return errors.New("could not load the Music proxy credential")
	}
	server, err := musicproxy.Server(password)
	if err != nil {
		return err
	}
	server.Addr, err = musicproxy.BridgeListen()
	if err != nil {
		return err
	}
	// Allow the host to repair the firewall without restarting this service.
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(3 * time.Second)
	}
	handler := server.Handler
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lease, err := os.Stat("/run/iglo-music-proxy/peer")
		if _, readyErr := os.Stat(ready); readyErr != nil || err != nil || time.Since(lease.ModTime()) >= 100*time.Second {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	})
	return server.ListenAndServe()
}
