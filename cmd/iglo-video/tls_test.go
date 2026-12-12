package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"iglo/dev/videofixture/fixture"
)

func TestTLSCertificateReload(t *testing.T) {
	dir := t.TempDir()
	files, err := fixture.CreateTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := newTLSCertificate(files.Cert, files.Key)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := cert.get(nil)
	initialTimes := cert.modTimes

	if err := os.WriteFile(files.Key, []byte("incomplete key"), 0600); err != nil {
		t.Fatal(err)
	}
	cert.reload()
	current, _ := cert.get(nil)
	if first != current || !cert.failed {
		t.Fatal("failed reload did not preserve the certificate")
	}

	if _, err := fixture.CreateTLS(dir); err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{files.Cert, files.Key} {
		if err := os.Chtimes(path, initialTimes[i], initialTimes[i]); err != nil {
			t.Fatal(err)
		}
	}
	cert.nextCheck = time.Time{}
	if current, _ := cert.get(nil); first != current {
		t.Fatal("periodic reload replaced a certificate with unchanged mtime")
	}
	cert.reload()
	second, _ := cert.get(nil)
	if bytes.Equal(first.Certificate[0], second.Certificate[0]) {
		t.Fatal("forced reload did not load the replacement certificate")
	}

	if _, err := fixture.CreateTLS(dir); err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(time.Second)
	if err := os.Chtimes(files.Cert, next, next); err != nil {
		t.Fatal(err)
	}
	if current, _ := cert.get(nil); second != current {
		t.Fatal("handshake checked for rotation too soon")
	}
	cert.nextCheck = time.Time{}
	third, _ := cert.get(nil)
	if bytes.Equal(second.Certificate[0], third.Certificate[0]) {
		t.Fatal("periodic reload did not load the replacement certificate")
	}
}

func TestControlCredentialPermissions(t *testing.T) {
	dir := t.TempDir()
	files, err := fixture.CreateTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(files.Control)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("fixture credential has mode %o", info.Mode().Perm())
	}
	if _, err := readControlCredential(files.Control); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "public.credential")
	if err := os.Rename(files.Control, path); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0640, 0604} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := readControlCredential(path); err == nil {
			t.Errorf("accepted credential with mode %o", mode)
		}
	}
}
