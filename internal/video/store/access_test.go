package store

import (
	"crypto/sha256"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"iglo/internal/video"
)

func TestPairingGrantsAndRevocation(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, Options{DatabasePath: filepath.Join(t.TempDir(), "state.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	libraries, err := db.ConfigureLibraries(ctx, []video.LibraryConfig{
		{Name: "Movies", Folder: "movies", Kind: video.Movies},
		{Name: "Anime", Folder: "anime", Kind: video.Anime},
	})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := db.SaveViewer(ctx, "", "Viewer", []string{libraries[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	proof := sha256.Sum256([]byte("test proof"))
	token := sha256.Sum256([]byte("test device credential"))
	p, err := db.CreatePairing(ctx, "TV", "192.0.2.1", "012345", proof)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PollPairing(ctx, p.ID, token); !errors.Is(err, video.ErrPairingNotFound) {
		t.Fatalf("invalid proof: %v", err)
	}
	if _, err := db.ExchangePairing(ctx, p.ID, proof, token); !errors.Is(err, video.ErrPairingPending) {
		t.Fatalf("pending: %v", err)
	}
	approved, err := db.ApprovePairing(ctx, p.ID, p.Code, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveViewer(ctx, viewer.ID, "Viewer", []string{libraries[0].ID, libraries[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	var exchanges sync.WaitGroup
	for range 2 {
		exchanges.Go(func() {
			device, err := db.ExchangePairing(ctx, p.ID, proof, token)
			if err != nil || device.ID != approved.DeviceID {
				t.Errorf("exchange device=%+v err=%v", device, err)
			}
		})
	}
	exchanges.Wait()
	devices, err := db.Devices(ctx)
	if err != nil || len(devices) != 1 {
		t.Fatalf("devices %+v %v", devices, err)
	}
	scope, err := db.Authenticate(ctx, token)
	if err != nil || scope.ViewerID != viewer.ID || len(scope.LibraryIDs) != 1 || scope.LibraryIDs[0] != libraries[0].ID {
		t.Fatalf("effective scope %+v %v", scope, err)
	}
	_, err = db.SaveViewer(ctx, viewer.ID, "Viewer", []string{libraries[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	scope, err = db.Authenticate(ctx, token)
	if err != nil || len(scope.LibraryIDs) != 0 {
		t.Fatalf("reduced scope %+v %v", scope, err)
	}
	_, err = db.RevokeDevice(ctx, approved.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Authenticate(ctx, token); !errors.Is(err, video.ErrDeviceRevoked) {
		t.Fatalf("revoked credential: %v", err)
	}
	if _, err := db.ExchangePairing(ctx, p.ID, proof, token); !errors.Is(err, video.ErrPairingConflict) {
		t.Fatalf("revoked exchange: %v", err)
	}
}
