package videosvc

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iglo/internal/agent"
	"iglo/internal/apps"
	"iglo/internal/tlsca"
)

type Guest interface {
	VideoGuest(context.Context) (apps.VideoTarget, error)
	VideoInstalling(context.Context) bool
}

type Agent interface {
	VideoConnection(context.Context, int) (agent.VideoConnection, error)
	ProvisionVideo(context.Context, int, agent.VideoCertificate) error
}

type Service struct {
	guest     Guest
	agent     Agent
	authority *tlsca.Authority
	client    *Client
	roots     *x509.CertPool
	hostname  string
	changed   func()
	logger    *slog.Logger

	generation atomic.Uint64
	spawn      chan struct{}
	recover    chan struct{}
	scan       chan string
	connection ttlCache[agent.VideoConnection]
	status     ttlCache[Status]

	arrMu           sync.Mutex
	arrCache        ttlCache[ArrStatus]
	arrInstalled    chan int
	arrLast         arrObservation
	arrGeneration   uint64
	arrResetPending bool
}

func New(guest Guest, agent Agent, authority *tlsca.Authority, managerHostname string, dev bool, changed func(), logger *slog.Logger) *Service {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(authority.CertPEM())
	hostname := "video." + managerHostname
	return &Service{
		guest: guest, agent: agent, authority: authority, roots: roots, hostname: hostname,
		client: NewClient(roots, hostname, dev), changed: changed, logger: logger,
		spawn: make(chan struct{}, 1), recover: make(chan struct{}, 1), scan: make(chan string, 1),
		arrInstalled: make(chan int, 1),
	}
}

// A generation change drops both caches after an app lifecycle transition.
func (s *Service) LifecycleChanged() {
	s.generation.Add(1)
	signal(s.spawn)
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

type ttlCache[T any] struct {
	mu         sync.Mutex
	value      T
	err        error
	expires    time.Time
	generation uint64
}

func (c *ttlCache[T]) get(generation uint64, ttl, failureTTL time.Duration, load func() (T, error)) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == generation && time.Now().Before(c.expires) {
		return c.value, c.err
	}
	value, err := load()
	if err != nil {
		ttl = failureTTL
	}
	c.value, c.err, c.expires, c.generation = value, err, time.Now().Add(ttl), generation
	return value, err
}

func (c *ttlCache[T]) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	c.value, c.err, c.expires = zero, nil, time.Time{}
}

func (s *Service) connect(ctx context.Context) (agent.VideoConnection, error) {
	return s.connection.get(s.generation.Load(), time.Minute, 15*time.Second, func() (agent.VideoConnection, error) {
		target, err := s.guest.VideoGuest(ctx)
		var addressError apps.VideoAddressError
		switch {
		case errors.Is(err, apps.ErrNotInstalled):
			return agent.VideoConnection{}, &Error{Status: 404, Code: "not_installed", Message: "Install Video from Apps and select a Videos share."}
		case errors.As(err, &addressError):
			return agent.VideoConnection{}, videoAddressError(err.Error())
		case err != nil:
			return agent.VideoConnection{}, serviceDown()
		}
		return s.targetConnection(ctx, target)
	})
}

func (s *Service) targetConnection(ctx context.Context, target apps.VideoTarget) (agent.VideoConnection, error) {
	connection, err := s.agent.VideoConnection(ctx, target.VMID)
	if err != nil {
		return agent.VideoConnection{}, serviceDown()
	}
	if connection.Address != target.Address.String() {
		return agent.VideoConnection{}, videoAddressError("The Video address recorded by the agent differs from the static address in Proxmox.")
	}
	return connection, nil
}

func videoAddressError(message string) *Error {
	return &Error{Status: 502, Code: "certificate_problem", Message: message}
}

func read[T any](ctx context.Context, s *Service, method, path string, input any) (T, error) {
	var output T
	connection, err := s.connect(ctx)
	if err != nil {
		return output, err
	}
	err = s.client.call(ctx, connection, method, path, input, &output)
	s.recoverConnection(err)
	return output, err
}

func (s *Service) recoverConnection(err error) {
	var failure *Error
	if errors.As(err, &failure) {
		switch failure.Code {
		case "service_down", "certificate_problem", "control_unauthorized":
			signal(s.recover)
		}
	}
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	return s.status.get(s.generation.Load(), 3*time.Second, 0, func() (Status, error) {
		status, err := read[Status](ctx, s, http.MethodGet, "status", nil)
		if err != nil {
			return status, err
		}
		connection, err := s.connect(ctx)
		status.Address, status.Hostname, status.Port = connection.Address, s.hostname, agent.VideoLANPort
		if status.State == "unavailable" {
			reason := ""
			if status.Reason != nil {
				reason = *status.Reason
			}
			status.Error = shareError(reason).Message
		}
		return status, err
	})
}

func (s *Service) Pairings(ctx context.Context) (Items[Pairing], error) {
	return read[Items[Pairing]](ctx, s, http.MethodGet, "pairing/pending", nil)
}

func (s *Service) Devices(ctx context.Context) (Items[Device], error) {
	return read[Items[Device]](ctx, s, http.MethodGet, "devices", nil)
}

func (s *Service) Viewers(ctx context.Context) (Items[Viewer], error) {
	return read[Items[Viewer]](ctx, s, http.MethodGet, "viewers", nil)
}

func mutate[T any](ctx context.Context, s *Service, method, path string, input any) (T, error) {
	output, err := read[T](ctx, s, method, path, input)
	if err == nil {
		s.status.forget()
		s.changed()
	}
	return output, err
}

func (s *Service) Approve(ctx context.Context, input ApproveRequest) (Approval, error) {
	return mutate[Approval](ctx, s, http.MethodPost, "pairing/approve", input)
}

func (s *Service) Revoke(ctx context.Context, id string) (Revocation, error) {
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" || len(id) > 100 {
		return Revocation{}, &Error{Status: 400, Code: "invalid_request", Message: "Choose a Video device to revoke."}
	}
	return mutate[Revocation](ctx, s, http.MethodDelete, "devices/"+url.PathEscape(id), nil)
}

func (s *Service) SaveViewer(ctx context.Context, input Viewer) (ViewerResult, error) {
	return mutate[ViewerResult](ctx, s, http.MethodPut, "viewers", input)
}

func (s *Service) Rescan(ctx context.Context) (QueuedScan, error) {
	result, err := mutate[QueuedScan](ctx, s, http.MethodPost, "rescan", nil)
	if err == nil && result.ID != "" {
		select {
		case s.scan <- result.ID:
		default:
		}
	}
	return result, err
}

func (s *Service) watchScans(ctx context.Context) {
	var active string
	var tick <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case active = <-s.scan:
			tick = time.After(4 * time.Second)
		case <-tick:
			status, err := s.Status(ctx)
			if err == nil && status.ActiveScan != nil && status.ActiveScan.ID == active {
				tick = time.After(4 * time.Second)
				continue
			}
			tick = nil
			s.changed()
		}
	}
}
