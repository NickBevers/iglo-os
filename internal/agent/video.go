package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	VideoApp         = "video"
	VideoMemoryMiB   = 1024
	VideoLANPort     = 8791
	VideoControlPort = 8792
)

type VideoAnswers struct {
	Address           string `json:"address"`
	Gateway           string `json:"gateway"`
	ManagerIP         string `json:"managerIp,omitempty"`
	Storage           string `json:"storage"`
	VideosBinding     string `json:"videosBinding"`
	MoviesFolder      string `json:"moviesFolder"`
	SeriesFolder      string `json:"seriesFolder"`
	AnimeFolder       string `json:"animeFolder"`
	AnimeMoviesFolder string `json:"animeMoviesFolder"`
}

func (a VideoAnswers) Validate() error {
	if err := validateStaticLAN(a.Address, a.Gateway); err != nil {
		return err
	}

	switch {
	case !storageID.MatchString(a.Storage):
		return fmt.Errorf("%w: select container storage", ErrInvalidAnswers)
	case !bindingID.MatchString(a.VideosBinding):
		return fmt.Errorf("%w: select a Videos share from Storage", ErrInvalidAnswers)
	case !validFolders(a.MoviesFolder, a.SeriesFolder, a.AnimeFolder, a.AnimeMoviesFolder):
		return fmt.Errorf("%w: %s", ErrInvalidAnswers, foldersMessage)
	}
	return nil
}

func (a VideoAnswers) validateManager() error {
	prefix, _ := netip.ParsePrefix(a.Address)
	if !ValidVideoIP(prefix.Addr(), a.ManagerIP) {
		return fmt.Errorf("%w: choose a private Video address different from the manager address", ErrInvalidAnswers)
	}
	return nil
}

// ValidVideoIP checks that the guest address can be used in a Video leaf.
func ValidVideoIP(ip netip.Addr, managerIP string) bool {
	manager, err := netip.ParseAddr(managerIP)
	return err == nil && manager.Is4() && manager.IsGlobalUnicast() &&
		ip.Is4() && ip.IsPrivate() && ip != manager
}

// VideoAddress reads the static address recorded in the host's container description.
func VideoAddress(description string) netip.Prefix {
	for line := range strings.Lines(strings.ReplaceAll(description, `\n`, "\n")) {
		if value, ok := strings.CutPrefix(line, "iglo-video-address: "); ok {
			address, err := netip.ParsePrefix(strings.TrimSpace(value))
			if err == nil && address.Addr().Is4() && address.Addr().IsPrivate() &&
				address.Bits() >= 16 && address.Bits() <= 30 {
				return address
			}
			break
		}
	}
	return netip.Prefix{}
}

func (a VideoAnswers) file() string {
	return fmt.Sprintf("VIDEO_ADDRESS=%s\nVIDEO_GATEWAY=%s\nMANAGER_IP=%s\nSTORAGE=%s\nVIDEOS_BINDING=%s\nMOVIES_FOLDER=%s\nSERIES_FOLDER=%s\nANIME_FOLDER=%s\nANIME_MOVIES_FOLDER=%s\n",
		a.Address, a.Gateway, a.ManagerIP, a.Storage, a.VideosBinding, a.MoviesFolder, a.SeriesFolder, a.AnimeFolder, a.AnimeMoviesFolder)
}

// VideoConnection stays on the agent socket and in manager memory.
type VideoConnection struct {
	Address     string `json:"address"`
	Credential  string `json:"credential"`
	ManagerIP   string `json:"managerIp"`
	Certificate []byte `json:"certificate,omitempty"`
	// DevPort is only used by the dev mock. A managed guest always uses 8792.
	DevPort int `json:"devPort,omitempty"`
}

type VideoCertificate struct {
	ManagerIP string `json:"managerIp"`
	Leaf      []byte `json:"leaf,omitempty"`
	Key       []byte `json:"key,omitempty"`
	CA        []byte `json:"ca,omitempty"`
}

func (c *Client) VideoConnection(ctx context.Context, vmid int) (VideoConnection, error) {
	var connection VideoConnection
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/video/%d", vmid), nil, &connection)
	return connection, err
}

func (c *Client) ProvisionVideo(ctx context.Context, vmid int, request VideoCertificate) error {
	return c.do(ctx, http.MethodPut, fmt.Sprintf("/v1/video/%d/certificate", vmid), request, nil)
}

func videoGuest(ctx context.Context, vmid int) (netip.Prefix, error) {
	if vmid < 100 || vmid > 999999999 {
		return netip.Prefix{}, ErrInvalidContainer
	}
	config, err := containerConfig(ctx, vmid)
	if err != nil {
		return netip.Prefix{}, errors.New("could not inspect the Video guest")
	}
	var description string
	var managed bool
	for line := range strings.Lines(config) {
		line = strings.TrimSuffix(line, "\n")
		if tags, ok := strings.CutPrefix(line, "tags: "); ok {
			tags = ";" + strings.TrimSpace(tags) + ";"
			managed = strings.Contains(tags, ";iglo;") && strings.Contains(tags, ";video;")
		}
		if value, ok := strings.CutPrefix(line, "description: "); ok {
			description, err = url.PathUnescape(value)
			if err != nil {
				return netip.Prefix{}, errors.New("could not read the Video container description")
			}
		}
	}
	if !managed {
		return netip.Prefix{}, errors.New("this container is not a managed Video guest")
	}
	address := VideoAddress(description)
	if !address.IsValid() {
		return netip.Prefix{}, errors.New("the Video guest has no configured static address")
	}
	return address, nil
}

func videoCommand(ctx context.Context, vmid int, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "pct", append([]string{"exec", strconv.Itoa(vmid), "--", "/opt/iglo-video/guest.sh"}, args...)...)
}

func videoConnection(ctx context.Context, vmid int) (VideoConnection, error) {
	address, err := videoGuest(ctx, vmid)
	if err != nil {
		return VideoConnection{}, err
	}
	data, err := videoCommand(ctx, vmid, "connection").Output()
	if err != nil {
		return VideoConnection{}, errors.New("the Video guest has not made its private control file available")
	}
	connection, err := parseVideoConnection(data)
	if err != nil {
		return VideoConnection{}, err
	}
	connection.Address = address.Addr().String()
	return connection, nil
}

func parseVideoConnection(data []byte) (VideoConnection, error) {
	fields := bytes.SplitN(data, []byte("\n"), 3)
	if len(fields) != 3 || len(fields[0]) != 64 || strings.Trim(string(fields[0]), "0123456789abcdef") != "" ||
		(len(fields[1]) != 0 && !videoIPv4(string(fields[1]))) {
		return VideoConnection{}, errors.New("the Video guest returned invalid connection settings")
	}
	return VideoConnection{Credential: string(fields[0]), ManagerIP: string(fields[1]), Certificate: fields[2]}, nil
}

func videoIPv4(value string) bool {
	addr, err := netip.ParseAddr(value)
	return err == nil && addr.Is4() && addr.IsGlobalUnicast()
}

func (c VideoCertificate) valid() bool {
	if !videoIPv4(c.ManagerIP) {
		return false
	}
	if len(c.Leaf)+len(c.Key)+len(c.CA) == 0 {
		return true
	}
	if !bytes.HasPrefix(c.CA, []byte("-----BEGIN CERTIFICATE-----\n")) {
		return false
	}
	_, err := tls.X509KeyPair(c.Leaf, c.Key)
	return err == nil
}

func registerVideo(mux *http.ServeMux, installer *AppInstaller) {
	arr := registerVideoArr(mux, installer)
	mux.HandleFunc("GET /v1/video/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		connection, err := videoConnection(ctx, vmid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(connection)
	})
	mux.HandleFunc("PUT /v1/video/{vmid}/certificate", func(w http.ResponseWriter, r *http.Request) {
		var request VideoCertificate
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&request); err != nil || !request.valid() {
			http.Error(w, "invalid Video certificate or manager address", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		vmid, _ := strconv.Atoi(r.PathValue("vmid"))
		address, err := videoGuest(ctx, vmid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if !ValidVideoIP(address.Addr(), request.ManagerIP) {
			http.Error(w, "the Video address must be private and different from the manager address", http.StatusBadRequest)
			return
		}
		if len(request.Leaf) != 0 {
			block, _ := pem.Decode(request.Leaf)
			leaf, err := x509.ParseCertificate(block.Bytes)
			if err != nil || len(leaf.IPAddresses) != 1 || leaf.VerifyHostname(address.Addr().String()) != nil {
				http.Error(w, "the Video certificate must use the configured static address", http.StatusBadRequest)
				return
			}
		}
		script := filepath.Join(installer.StacksDir, "video", "install.sh")
		cmd := exec.CommandContext(ctx, script, "--ctid", strconv.Itoa(vmid), "--certificate", request.ManagerIP, address.String())
		cmd.Stderr = os.Stderr
		encode := base64.StdEncoding.EncodeToString
		cmd.Stdin = strings.NewReader(encode(request.Leaf) + "\n" + encode(request.Key) + "\n" + encode(request.CA) + "\n")
		if err := cmd.Run(); err != nil {
			http.Error(w, "could not load the Video certificate and firewall in the guest", http.StatusBadGateway)
			return
		}
		if len(request.Leaf) != 0 {
			arr.invalidate(vmid)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
