package scan

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"iglo/internal/video"
	"iglo/internal/video/meta"
	"iglo/internal/video/store"
)

var (
	ErrFileLimit  = errors.New("video scan file limit reached")
	ErrScanFailed = errors.New("video scan failed")
	errEntry      = errors.New("video scan entry unavailable")
)

type Config struct {
	Libraries           []video.LibraryConfig
	Concurrency         int
	FileLimit           int
	Interval            time.Duration
	Logger              *slog.Logger
	WalkTimeout         time.Duration
	FrameGrabber        meta.FrameGrabber
	PlaybackQuietPeriod time.Duration
}

type binding struct {
	id      string
	folder  string
	kind    video.LibraryKind
	workers chan struct{}
}

type Scanner struct {
	ctx      context.Context
	store    *store.Store
	prober   meta.Prober
	config   Config
	artwork  *artworkWorker
	bindings []binding
	mu       sync.Mutex
	active   *run
	nextFull *run
	pending  map[string]bool
	debounce *time.Timer
	warnings []string
}

type run struct {
	full   bool
	result Result
	done   chan struct{}
	err    error
}

type Result = store.ScanResult

type LibraryResult = store.LibraryScanResult

// New uses ctx as the lifetime of requested scans.
func New(ctx context.Context, s *store.Store, p meta.Prober, c Config) (*Scanner, error) {
	if s == nil || p == nil {
		return nil, video.ErrInvalidRequest
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 2
	}
	if c.FileLimit <= 0 {
		c.FileLimit = 50_000
	}
	if c.Interval <= 0 {
		c.Interval = 15 * time.Minute
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.WalkTimeout <= 0 {
		c.WalkTimeout = 5 * time.Minute
	}
	if c.PlaybackQuietPeriod <= 0 {
		c.PlaybackQuietPeriod = 30 * time.Second
	}
	configs, warnings := store.UniqueLibraries(c.Libraries)
	libraries, err := s.ConfigureLibraries(ctx, c.Libraries)
	if err != nil {
		return nil, err
	}
	scanner := &Scanner{ctx: ctx, store: s, prober: p, config: c}
	for i, library := range libraries {
		scanner.warnings = append(scanner.warnings, warnings[configs[i].Folder]...)
		scanner.bindings = append(scanner.bindings, binding{library.ID, configs[i].Folder, configs[i].Kind, make(chan struct{}, 2)})
	}
	grabber := c.FrameGrabber
	if grabber == nil {
		grabber, _ = p.(meta.FrameGrabber)
	}
	scanner.artwork = &artworkWorker{grabber: grabber, wake: make(chan struct{}, 1), quiet: c.PlaybackQuietPeriod}
	return scanner, nil
}

// Request queues a full scan or returns the ID of a full scan already queued or running.
func (s *Scanner) Request() string { return s.request().result.ID }

// RequestIfActive requests a full scan only when a scan is already running.
func (s *Scanner) RequestIfActive() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return ""
	}
	return s.requestLocked().result.ID
}

// Scan waits for a full scan.
func (s *Scanner) Scan(ctx context.Context) (Result, error) {
	work := s.request()
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-work.done:
		return work.result, work.err
	}
}

func (s *Scanner) request() *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requestLocked()
}

func (s *Scanner) requestLocked() *run {
	if s.active == nil {
		work := s.newRun(true)
		s.startLocked(work, s.bindings)
		return work
	}
	if s.active.full {
		return s.active
	}
	if s.nextFull == nil {
		s.nextFull = s.newRun(true)
	}
	return s.nextFull
}

func (s *Scanner) newRun(full bool) *run {
	return &run{full: full, result: Result{ID: video.NewID("sc"), Warnings: slices.Clone(s.warnings)}, done: make(chan struct{})}
}

func (s *Scanner) startLocked(work *run, bindings []binding) {
	work.result.StartedAt = time.Now().UTC()
	s.active = work
	go s.reconcile(work, bindings)
}

// QueueMediaPaths queues configured roots named by Arr paths. A window starts
// with the first event so a steady stream cannot postpone scans indefinitely.
func (s *Scanner) QueueMediaPaths(paths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	wasEmpty := len(s.pending) == 0
	for _, location := range paths {
		relative, ok := strings.CutPrefix(path.Clean(location), "/data/media/")
		if !ok {
			continue
		}
		folder, _, _ := strings.Cut(relative, "/")
		for _, b := range s.bindings {
			if b.folder == folder {
				if s.pending == nil {
					s.pending = make(map[string]bool)
				}
				s.pending[b.id] = true
				break
			}
		}
	}
	if len(s.pending) == 0 || !wasEmpty {
		return
	}
	s.debounce = time.AfterFunc(2*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.debounce = nil
		s.startPendingLocked()
	})
}

func (s *Scanner) startPendingLocked() {
	if s.active != nil || s.debounce != nil || len(s.pending) == 0 || s.ctx.Err() != nil {
		return
	}
	var bindings []binding
	for _, b := range s.bindings {
		if s.pending[b.id] {
			bindings = append(bindings, b)
		}
	}
	s.pending = nil
	s.startLocked(s.newRun(false), bindings)
}

// Active returns the current scan ID and start time.
func (s *Scanner) Active() (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return "", time.Time{}
	}
	return s.active.result.ID, s.active.result.StartedAt
}

// Last reads the last completed scan, including after a restart.
func (s *Scanner) Last(ctx context.Context) (*Result, error) {
	return s.store.LastScan(ctx)
}

// Run requests an initial scan and reconciles until ctx is canceled.
func (s *Scanner) Run(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	s.Request()
	ticker := time.NewTicker(s.config.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.Request()
		}
	}
}

func (s *Scanner) reconcile(work *run, bindings []binding) {
	ctx := s.ctx
	if !work.full {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	for _, b := range bindings {
		if ctx.Err() != nil {
			work.err = errors.Join(work.err, ctx.Err())
			break
		}
		result, err := s.scanLibrary(ctx, b)
		work.result.Libraries = append(work.result.Libraries, result)
		if err != nil {
			work.err = errors.Join(work.err, err)
			s.config.Logger.Warn("Video library scan failed", "library_id", b.id, "reason", result.Reason)
		}
	}
	work.result.FinishedAt = time.Now().UTC()
	work.result.Outcome = "succeeded"
	if work.err != nil {
		work.result.Outcome = "failed"
		work.result.Reason = "scan_failed"
		for _, library := range work.result.Libraries {
			if library.Reason != "" {
				work.result.Reason = library.Reason
				break
			}
		}
	}
	// A webhook batch that ran out of time can leave roots untouched.
	// Keep the previous completed scan in the manager status.
	if ctx.Err() == nil {
		work.err = errors.Join(work.err, s.store.RecordScan(s.ctx, work.result))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = nil
	close(work.done)
	if s.ctx.Err() == nil {
		s.queueArtwork()
	}
	if next := s.nextFull; next != nil {
		s.nextFull = nil
		s.startLocked(next, s.bindings)
		return
	}
	s.startPendingLocked()
}

type candidate struct {
	path string
	info fs.FileInfo
}

type walk struct {
	videos      []candidate
	directories map[string][]fs.DirEntry
	skipped     int
	entryErrors int
}

type scanRoot struct {
	root        *os.Root
	info        fs.FileInfo
	marker      fs.FileInfo
	markerError bool
}

func (s *Scanner) openRoot(ctx context.Context, id string) (scanRoot, error) {
	root, err := s.store.ResolveLibrary(ctx, id)
	if err != nil {
		return scanRoot{}, err
	}
	info, err := root.Stat(".")
	if err != nil {
		root.Close()
		if errors.Is(err, fs.ErrPermission) {
			return scanRoot{}, video.Unavailable{Reason: "share_unreachable"}
		}
		return scanRoot{}, video.Unavailable{Reason: "mount_missing"}
	}
	marker, err := root.Lstat(".iglo-library")
	return scanRoot{root: root, info: info, marker: marker,
		markerError: err != nil && !errors.Is(err, fs.ErrNotExist)}, nil
}

func (s *Scanner) scanLibrary(ctx context.Context, b binding) (LibraryResult, error) {
	result := LibraryResult{LibraryID: b.id}
	previous, previousReason, err := s.store.StartLibraryScan(ctx, b.id)
	if err != nil {
		return result, err
	}
	update, result, err := s.collectWithWatchdog(ctx, b)
	if err == nil {
		err = s.store.Publish(ctx, b.id, update)
	}
	if err == nil {
		return result, nil
	}
	var unavailable video.Unavailable
	result.State, result.Reason = "unavailable", "scan_failed"
	switch {
	case errors.As(err, &unavailable):
		result.Reason = unavailable.Reason
	case errors.Is(err, ErrFileLimit):
		// The prior catalogue stays published when the scan budget is exceeded.
	default:
		if ctx.Err() == nil {
			err = ErrScanFailed
		}
	}
	if ctx.Err() != nil {
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		result.State, result.Incomplete = previous, true
		return result, errors.Join(ctx.Err(), s.store.SetLibraryState(restoreCtx, b.id, previous, previousReason))
	}
	var stateErr error
	if result.Reason == "scan_failed" {
		result.Incomplete = true
		result.State = previous
		stateErr = s.store.SetLibraryState(ctx, b.id, previous, previousReason)
	} else {
		stateErr = s.store.SetLibraryState(ctx, b.id, result.State, result.Reason)
	}
	return result, errors.Join(err, stateErr)
}

type collection struct {
	update store.ScanUpdate
	result LibraryResult
	err    error
}

func (s *Scanner) collectWithWatchdog(ctx context.Context, b binding) (store.ScanUpdate, LibraryResult, error) {
	result := LibraryResult{LibraryID: b.id}
	select {
	case b.workers <- struct{}{}:
	default:
		return store.ScanUpdate{}, result, ErrScanFailed
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := time.Now()
	var lastProgress atomic.Int64
	progress := func() { lastProgress.Store(int64(time.Since(start))) }
	done := make(chan collection, 1)
	go func() {
		update, err := s.collect(ctx, b, &result, progress)
		<-b.workers
		done <- collection{update, result, err}
	}()
	timer := time.NewTimer(s.config.WalkTimeout)
	defer timer.Stop()
	for {
		select {
		case completion := <-done:
			return completion.update, completion.result, completion.err
		case <-ctx.Done():
			return store.ScanUpdate{}, LibraryResult{LibraryID: b.id}, ctx.Err()
		case <-timer.C:
			idle := time.Since(start) - time.Duration(lastProgress.Load())
			if left := s.config.WalkTimeout - idle; left > 0 {
				timer.Reset(left)
				continue
			}
			return store.ScanUpdate{}, LibraryResult{LibraryID: b.id}, ErrScanFailed
		}
	}
}

func (s *Scanner) collect(ctx context.Context, b binding, result *LibraryResult, progress func()) (store.ScanUpdate, error) {
	opened, err := s.openRoot(ctx, b.id)
	if err != nil {
		return store.ScanUpdate{}, err
	}
	defer opened.root.Close()
	files, err := walkLibrary(ctx, opened.root, s.config.FileLimit, progress)
	result.SkippedSymlinks = files.skipped
	result.SkippedEntries = files.entryErrors
	if opened.markerError {
		result.SkippedEntries++
	}
	result.Files = len(files.videos)
	if err != nil {
		return store.ScanUpdate{}, err
	}
	update, err := s.inspect(ctx, b, opened.root, files, result, progress)
	if err != nil {
		return store.ScanUpdate{}, err
	}
	current, err := s.openRoot(ctx, b.id)
	if err != nil {
		return store.ScanUpdate{}, err
	}
	defer current.root.Close()
	if current.markerError || !os.SameFile(current.info, opened.info) ||
		(opened.marker != nil && (current.marker == nil || !os.SameFile(current.marker, opened.marker))) {
		result.SkippedEntries++
		return store.ScanUpdate{}, ErrScanFailed
	}
	result.State = "ok"
	if len(update.Files) == 0 {
		result.State = "empty"
	}
	return update, nil
}

func isUnavailable(err error) bool {
	var unavailable video.Unavailable
	return errors.As(err, &unavailable)
}

type walkFS struct {
	fs.FS
	root     *os.Root
	ctx      context.Context
	progress func()
}

func (w walkFS) ReadDir(path string) ([]fs.DirEntry, error) {
	dir, err := w.root.Open(filepath.FromSlash(path))
	if err != nil {
		if path == "." && !errors.Is(err, fs.ErrPermission) {
			return nil, video.Unavailable{Reason: "mount_missing"}
		}
		return nil, err
	}
	defer dir.Close()
	var entries []fs.DirEntry
	for {
		if err := w.ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := dir.ReadDir(256)
		entries = append(entries, batch...)
		if len(batch) != 0 {
			w.progress()
		}
		if err != nil {
			slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return entries, err
		}
	}
}

func walkLibrary(ctx context.Context, root *os.Root, limit int, progress func()) (walk, error) {
	result := walk{directories: make(map[string][]fs.DirEntry)}
	err := fs.WalkDir(walkFS{root.FS(), root, ctx, progress}, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		progress()
		if walkErr != nil {
			if path == "." {
				if isUnavailable(walkErr) {
					return walkErr
				}
				reason := "share_unreachable"
				if d == nil && !errors.Is(walkErr, fs.ErrPermission) {
					reason = "mount_missing"
				}
				return video.Unavailable{Reason: reason}
			}
			result.entryErrors++
			return nil
		}
		if d.IsDir() {
			return nil
		}
		path = filepath.FromSlash(path)
		if d.Type()&fs.ModeSymlink != 0 {
			info, err := root.Stat(path)
			switch {
			case err != nil:
				var errno syscall.Errno
				if errors.As(err, &errno) && !errors.Is(err, syscall.ELOOP) {
					result.entryErrors++
				} else {
					// The root rejects links that escape confinement.
					result.skipped++
				}
				return nil
			case info.IsDir():
				// Directory links can duplicate a tree or form a loop.
				return nil
			case info.Mode().IsRegular() && meta.IsVideo(path):
				if len(result.videos) == limit {
					return ErrFileLimit
				}
				result.videos = append(result.videos, candidate{path, info})
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if !meta.IsVideo(path) {
			switch strings.ToLower(filepath.Ext(path)) {
			case ".srt", ".ass", ".vtt":
				dir := filepath.Dir(path)
				result.directories[dir] = append(result.directories[dir], d)
			}
			return nil
		}
		if len(result.videos) == limit {
			return ErrFileLimit
		}
		info, err := d.Info()
		if err != nil {
			result.entryErrors++
			return nil
		}
		result.videos = append(result.videos, candidate{path, info})
		return nil
	})
	return result, err
}

func (s *Scanner) inspect(ctx context.Context, b binding, root *os.Root, files walk, result *LibraryResult, progress func()) (store.ScanUpdate, error) {
	work := make([]inspected, len(files.videos))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(s.config.Concurrency)
	var probed, failed, skipped atomic.Int64
	directoryCounts := make(map[string]int)
	if b.kind.Films() {
		for _, c := range files.videos {
			directoryCounts[filepath.Dir(c.path)]++
		}
	}
	for i, c := range files.videos {
		if groupCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			defer progress()
			file, err := s.inspectFile(groupCtx, b, root, c, files.directories[filepath.Dir(c.path)], directoryCounts[filepath.Dir(c.path)] == 1, &probed, &failed)
			if errors.Is(err, errEntry) {
				skipped.Add(1)
				return nil
			}
			work[i] = file
			return err
		})
	}
	err := group.Wait()
	result.Probed = int(probed.Load())
	result.ProbeFailures = int(failed.Load())
	result.SkippedEntries += int(skipped.Load())
	if err != nil {
		return store.ScanUpdate{}, err
	}
	if ctx.Err() != nil {
		return store.ScanUpdate{}, ctx.Err()
	}
	if result.SkippedEntries != 0 {
		return store.ScanUpdate{}, ErrScanFailed
	}
	update, err := buildUpdate(ctx, root, work, progress)
	if errors.Is(err, errEntry) {
		result.SkippedEntries++
	}
	return update, err
}

func (s *Scanner) probe(ctx context.Context, b binding, root *os.Root, c candidate, fp store.Fingerprint, probed, failed *atomic.Int64) (meta.ProbeResult, error) {
	record, hit, err := s.store.CachedProbe(ctx, b.id, c.path, fp)
	if err != nil || hit {
		return record, err
	}
	hadFailure, retryPending, err := s.store.ProbeRetryPending(ctx, b.id, c.path, fp, time.Now())
	if err != nil || retryPending {
		return record, err
	}
	f, err := root.Open(c.path)
	if err != nil {
		return record, errEntry
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, c.info) ||
		info.Size() != fp.Size || info.ModTime().UnixNano() != fp.MTime {
		return record, errEntry
	}
	probed.Add(1)
	fresh, err := s.prober.Probe(ctx, f)
	if ctx.Err() != nil {
		return meta.ProbeResult{}, ctx.Err()
	}
	attemptFailed := err != nil || fresh.Media == nil
	if attemptFailed {
		failed.Add(1)
	} else {
		record = fresh
		// An empty result records that the stream was checked for display fields.
		if record.Media.Video != nil && record.VideoDisplay == nil {
			record.VideoDisplay = &meta.VideoDisplay{}
		}
	}
	if attemptFailed || hadFailure {
		return record, s.store.RecordProbeAttempt(ctx, b.id, c.path, fp, time.Now(), attemptFailed)
	}
	return record, nil
}
