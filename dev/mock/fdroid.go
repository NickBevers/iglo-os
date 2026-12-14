package main

import (
	_ "embed"
	"net/http"
	"os"
)

//go:embed fdroid-repository.json
var fdroidRepository []byte

func registerFDroid(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/fdroid/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(statePath("fdroid-installed")); err != nil || r.PathValue("vmid") != "230" {
			http.Error(w, "F-Droid repository details are unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(fdroidRepository)
	})
}
