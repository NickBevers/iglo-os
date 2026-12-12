package agent

import (
	"errors"
	"net"
	"strings"
	"testing"

	"iglo/internal/tlsca"
)

func TestVideoAnswers(t *testing.T) {
	valid := VideoAnswers{Address: "192.168.1.220/24", Gateway: "192.168.1.1", ManagerIP: "192.168.1.100", Storage: "local-lvm", VideosBinding: "media1", MoviesFolder: "Feature Films", SeriesFolder: "series"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*VideoAnswers){
		"public address":   func(a *VideoAnswers) { a.Address, a.Gateway = "8.8.8.8/24", "8.8.8.1" },
		"prefix missing":   func(a *VideoAnswers) { a.Address = "192.168.1.220" },
		"wrong subnet":     func(a *VideoAnswers) { a.Gateway = "192.168.2.1" },
		"broadcast":        func(a *VideoAnswers) { a.Address = "192.168.1.255/24" },
		"missing binding":  func(a *VideoAnswers) { a.VideosBinding = "" },
		"binding path":     func(a *VideoAnswers) { a.VideosBinding = "../videos" },
		"storage":          func(a *VideoAnswers) { a.Storage = "local\nSTORAGE=other" },
		"missing movies":   func(a *VideoAnswers) { a.MoviesFolder = "" },
		"folder traversal": func(a *VideoAnswers) { a.SeriesFolder = "series/.." },
		"duplicate":        func(a *VideoAnswers) { a.AnimeFolder = "Series" },
		"folder newline":   func(a *VideoAnswers) { a.AnimeMoviesFolder = "anime\nmovies" },
	} {
		t.Run(name, func(t *testing.T) {
			input := valid
			edit(&input)
			if err := input.Validate(); !errors.Is(err, ErrInvalidAnswers) {
				t.Fatalf("got %v", err)
			}
		})
	}
	if err := valid.validateManager(); err != nil {
		t.Fatal(err)
	}
	sameIP := valid
	sameIP.ManagerIP = "192.168.1.220"
	if err := sameIP.validateManager(); !errors.Is(err, ErrInvalidAnswers) {
		t.Fatalf("got %v for the manager's address", err)
	}
	if file := valid.file(); !strings.Contains(file, "VIDEOS_BINDING=media1\nMOVIES_FOLDER=Feature Films\n") || !strings.Contains(file, "ANIME_FOLDER=\nANIME_MOVIES_FOLDER=\n") {
		t.Fatalf("unexpected installer answers %q", file)
	}
}

func TestVideoConnectionParsing(t *testing.T) {
	credential := strings.Repeat("a0", 32)
	const managerIP = "192.168.1.100"
	const certificate = "-----BEGIN CERTIFICATE-----\nleaf\n-----END CERTIFICATE-----\n"
	for _, tc := range []struct {
		name, input, manager, cert string
		wantError                  bool
	}{
		{name: "ready", input: credential + "\n" + managerIP + "\n" + certificate, manager: managerIP, cert: certificate},
		{name: "bootstrap", input: credential + "\n\n"},
		{name: "empty manager IP", input: credential + "\n\n" + certificate, cert: certificate},
		{name: "empty certificate", input: credential + "\n" + managerIP + "\n", manager: managerIP},
		{name: "missing field", input: credential + "\n" + managerIP, wantError: true},
		{name: "extra field before certificate", input: credential + "\nextra\n" + managerIP + "\n" + certificate, wantError: true},
		{name: "old guest address field", input: "192.168.1.220\n" + credential + "\n\n", wantError: true},
		{name: "short credential", input: credential[1:] + "\n\n", wantError: true},
		{name: "nonhex credential", input: "g" + credential[1:] + "\n\n", wantError: true},
		{name: "invalid manager IP", input: credential + "\nnot an IP\n", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection, err := parseVideoConnection([]byte(tc.input))
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected parse result %v", err)
			}
			if err == nil && (connection.Credential != credential || connection.ManagerIP != tc.manager ||
				string(connection.Certificate) != tc.cert || connection.Address != "") {
				t.Fatal("unexpected connection settings")
			}
		})
	}
}

func TestVideoCertificateValid(t *testing.T) {
	ca, err := tlsca.Load(t.TempDir(), "iglo.local")
	if err != nil {
		t.Fatal(err)
	}
	leaf, key, err := ca.IssueGuest("video.iglo.local", net.ParseIP("192.168.1.220"))
	if err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := ca.IssueGuest("video.iglo.local", net.ParseIP("192.168.1.220"))
	if err != nil {
		t.Fatal(err)
	}
	const managerIP = "192.168.1.100"
	for _, tc := range []struct {
		name string
		in   VideoCertificate
		want bool
	}{
		{"firewall only", VideoCertificate{ManagerIP: managerIP}, true},
		{"missing manager address", VideoCertificate{}, false},
		{"complete bundle", VideoCertificate{ManagerIP: managerIP, Leaf: leaf, Key: key, CA: ca.CertPEM()}, true},
		{"CA prefix without key", VideoCertificate{ManagerIP: managerIP, Leaf: leaf, CA: ca.CertPEM()}, false},
		{"CA prefix with mismatched key", VideoCertificate{ManagerIP: managerIP, Leaf: leaf, Key: otherKey, CA: ca.CertPEM()}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.valid(); got != tc.want {
				t.Errorf("valid() = %v, want %v", got, tc.want)
			}
		})
	}
}
