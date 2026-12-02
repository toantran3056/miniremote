package updater

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Status describes the current auto-updater state for localui, tray, and CLI.
type Status struct {
	CurrentVersion   string `json:"currentVersion"`
	AutoUpdate       bool   `json:"autoUpdate"`
	State            string `json:"state"` // idle, checking, downloading, pending_idle, applying, up_to_date, error
	LastCheckUnix    int64  `json:"lastCheckUnix,omitempty"`
	AvailableVersion string `json:"availableVersion,omitempty"`
	AvailableNotes   string `json:"availableNotes,omitempty"`
	LastError        string `json:"lastError,omitempty"`
}

// Options configures the Updater.
type Options struct {
	CurrentVersion string
	Repo           string
	PubKeyB64      string
	DataDir        string
	AutoUpdate     bool
	// ManifestBaseURL overrides the GitHub Releases base URL (used in tests).
	// Expected to serve <base>/manifest.json and <base>/manifest.sig.
	ManifestBaseURL string
	// ActiveSessions returns the number of active remote control sessions.
	// Auto-updater NEVER applies an update while ActiveSessions() > 0.
	ActiveSessions func() int
	// ApplyFunc runs the verified Setup executable. Defaults to silent Inno Setup upgrade.
	ApplyFunc  func(setupPath string) error
	HTTPClient *http.Client
	Logger     *slog.Logger
	// OnStatusChange is called whenever Status updates (optional, e.g., to persist lastCheckUnix).
	OnStatusChange func(Status)
}

// Updater manages signed release checks and safe deferred upgrades.
type Updater struct {
	opts Options

	mu              sync.Mutex
	status          Status
	pendingManifest *Manifest
	pendingPath     string
	checking        bool
}

// New creates a new Updater.
func New(opts Options) *Updater {
	if opts.Repo == "" {
		opts.Repo = DefaultRepo
	}
	if opts.PubKeyB64 == "" {
		opts.PubKeyB64 = strings.Join(EffectivePubKeysB64(), ",")
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.ActiveSessions == nil {
		opts.ActiveSessions = func() int { return 0 }
	}
	if opts.ApplyFunc == nil {
		opts.ApplyFunc = defaultApplySetup
	}
	return &Updater{
		opts: opts,
		status: Status{
			CurrentVersion: opts.CurrentVersion,
			AutoUpdate:     opts.AutoUpdate,
			State:          "idle",
		},
	}
}

// Status returns a snapshot of the updater state.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

func (u *Updater) setStatus(fn func(*Status)) {
	u.mu.Lock()
	fn(&u.status)
	snap := u.status
	u.mu.Unlock()
	if u.opts.OnStatusChange != nil {
		u.opts.OnStatusChange(snap)
	}
}

func (u *Updater) manifestBaseURL() string {
	if u.opts.ManifestBaseURL != "" {
		return strings.TrimRight(u.opts.ManifestBaseURL, "/")
	}
	return fmt.Sprintf("https://github.com/%s/releases/latest/download", strings.Trim(u.opts.Repo, "/"))
}

// Check fetches manifest.json and manifest.sig, verifies the Ed25519 signature,
// and checks whether a newer eligible release exists.
func (u *Updater) Check(ctx context.Context) (*Manifest, bool, error) {
	u.mu.Lock()
	if u.checking {
		u.mu.Unlock()
		return nil, false, fmt.Errorf("update check already in progress")
	}
	u.checking = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.checking = false
		u.mu.Unlock()
	}()

	u.setStatus(func(s *Status) {
		s.State = "checking"
		s.LastError = ""
	})

	base := u.manifestBaseURL()
	rawManifest, err := u.httpGetBytes(ctx, base+"/manifest.json", 1<<20)
	if err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastCheckUnix = time.Now().Unix()
			s.LastError = fmt.Sprintf("tải manifest: %v", err)
		})
		return nil, false, err
	}
	rawSig, err := u.httpGetBytes(ctx, base+"/manifest.sig", 4096)
	if err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastCheckUnix = time.Now().Unix()
			s.LastError = fmt.Sprintf("tải chữ ký manifest: %v", err)
		})
		return nil, false, err
	}

	m, err := VerifyManifest(rawManifest, string(rawSig), u.opts.PubKeyB64)
	if err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastCheckUnix = time.Now().Unix()
			s.LastError = fmt.Sprintf("xác thực bản phát hành thất bại: %v", err)
		})
		return nil, false, err
	}

	eligible, err := CheckEligibility(u.opts.CurrentVersion, m)
	if err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastCheckUnix = time.Now().Unix()
			s.LastError = err.Error()
		})
		return nil, false, err
	}

	if !eligible {
		u.setStatus(func(s *Status) {
			s.State = "up_to_date"
			s.LastCheckUnix = time.Now().Unix()
			s.AvailableVersion = ""
			s.AvailableNotes = ""
			s.LastError = ""
		})
		return m, false, nil
	}

	u.setStatus(func(s *Status) {
		s.State = "idle"
		s.LastCheckUnix = time.Now().Unix()
		s.AvailableVersion = m.Version
		s.AvailableNotes = m.Notes
		s.LastError = ""
	})
	return m, true, nil
}

// DownloadAndVerify downloads the installer referenced by m and verifies its size and SHA-256.
func (u *Updater) DownloadAndVerify(ctx context.Context, m *Manifest) (string, error) {
	u.setStatus(func(s *Status) {
		s.State = "downloading"
		s.LastError = ""
	})

	updatesDir := filepath.Join(u.opts.DataDir, "updates")
	if err := os.MkdirAll(updatesDir, 0o700); err != nil {
		return "", fmt.Errorf("create updates dir: %w", err)
	}
	safeVer := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, m.Version)
	dstPath := filepath.Join(updatesDir, fmt.Sprintf("MiniRemote-Setup-%s.exe", safeVer))

	// Reuse already-downloaded file if its SHA-256 matches.
	if err := VerifyFileSHA256(dstPath, m.SHA256); err == nil {
		return dstPath, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "MiniRemote-Host/"+u.opts.CurrentVersion)
	resp, err := u.opts.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download HTTP %s", resp.Status)
	}

	tmpPath := dstPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}
	// Limit read to m.Size + 1 MiB to guard against runaway responses.
	maxRead := m.Size + (1 << 20)
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxRead))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}
	if n != m.Size {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("installer size mismatch: got %d, want %d", n, m.Size)
	}
	if err := VerifyFileSHA256(tmpPath, m.SHA256); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	_ = os.Remove(dstPath)
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return dstPath, nil
}

// CheckAndApply checks for a signed release; if one is available, downloads and verifies it,
// and either applies it immediately (if no remote session is active) or defers it until idle.
func (u *Updater) CheckAndApply(ctx context.Context, applyIfAvailable bool) (applied bool, deferred bool, err error) {
	m, available, err := u.Check(ctx)
	if err != nil || !available {
		return false, false, err
	}
	if !applyIfAvailable {
		return false, false, nil
	}
	return u.DownloadAndApply(ctx, m)
}

// DownloadAndApply downloads & verifies m, then applies if idle or defers if a session is active.
func (u *Updater) DownloadAndApply(ctx context.Context, m *Manifest) (applied bool, deferred bool, err error) {
	setupPath, err := u.DownloadAndVerify(ctx, m)
	if err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastError = fmt.Sprintf("tải bản cập nhật: %v", err)
		})
		return false, false, err
	}

	if u.opts.ActiveSessions() > 0 {
		u.mu.Lock()
		u.pendingManifest = m
		u.pendingPath = setupPath
		u.mu.Unlock()
		u.setStatus(func(s *Status) {
			s.State = "pending_idle"
			s.AvailableVersion = m.Version
			s.AvailableNotes = m.Notes
		})
		u.opts.Logger.Info("update downloaded and verified; deferring until active session ends",
			"version", m.Version, "activeSessions", u.opts.ActiveSessions())
		return false, true, nil
	}

	if err := u.applyVerified(setupPath, m.Version); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// OnSessionEnded should be called when a remote session closes.
// If a verified update was deferred while the session was active and no sessions remain, it applies now.
func (u *Updater) OnSessionEnded() {
	if u.opts.ActiveSessions() > 0 {
		return
	}
	u.mu.Lock()
	m := u.pendingManifest
	path := u.pendingPath
	if m == nil || path == "" {
		u.mu.Unlock()
		return
	}
	u.pendingManifest = nil
	u.pendingPath = ""
	u.mu.Unlock()

	if err := VerifyFileSHA256(path, m.SHA256); err != nil {
		u.opts.Logger.Warn("deferred update failed re-verification", "err", err)
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastError = err.Error()
		})
		return
	}
	go func() {
		// Short grace period so the session close message reaches the controller cleanly.
		time.Sleep(2 * time.Second)
		if u.opts.ActiveSessions() > 0 {
			u.mu.Lock()
			u.pendingManifest = m
			u.pendingPath = path
			u.mu.Unlock()
			return
		}
		if err := u.applyVerified(path, m.Version); err != nil {
			u.opts.Logger.Error("deferred update apply failed", "version", m.Version, "err", err)
		}
	}()
}

// HasPending reports whether a verified update is downloaded and waiting for sessions to end.
func (u *Updater) HasPending() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.pendingManifest != nil && u.pendingPath != ""
}

// ApplyPendingNow installs a deferred, already-verified update immediately, even while a remote
// session is active (the caller is expected to have warned the user that the session will drop).
// Returns false if nothing is pending.
func (u *Updater) ApplyPendingNow() (bool, error) {
	u.mu.Lock()
	m := u.pendingManifest
	path := u.pendingPath
	u.pendingManifest = nil
	u.pendingPath = ""
	u.mu.Unlock()
	if m == nil || path == "" {
		return false, nil
	}
	if err := VerifyFileSHA256(path, m.SHA256); err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastError = err.Error()
		})
		return false, err
	}
	if err := u.applyVerified(path, m.Version); err != nil {
		return false, err
	}
	return true, nil
}

func (u *Updater) applyVerified(setupPath, version string) error {
	u.setStatus(func(s *Status) {
		s.State = "applying"
		s.LastError = ""
	})
	u.opts.Logger.Info("applying verified MiniRemote update", "version", version, "setup", setupPath)
	if err := u.opts.ApplyFunc(setupPath); err != nil {
		u.setStatus(func(s *Status) {
			s.State = "error"
			s.LastError = fmt.Sprintf("chạy trình cập nhật: %v", err)
		})
		return err
	}
	return nil
}

// RunLoop checks for updates shortly after startup and then every 12h + [0..60m] jitter.
// It only downloads/applies automatically when opts.AutoUpdate is true.
func (u *Updater) RunLoop(ctx context.Context) {
	if strings.TrimSpace(u.opts.PubKeyB64) == "" {
		u.opts.Logger.Info("auto-updater disabled: no release public key embedded")
		return
	}
	// Initial delay so startup is never slowed down.
	select {
	case <-ctx.Done():
		return
	case <-time.After(90 * time.Second):
	}

	for {
		_, _, err := u.CheckAndApply(ctx, u.opts.AutoUpdate)
		if err != nil {
			u.opts.Logger.Warn("periodic update check failed", "err", err)
		}
		jitter := randomDuration(60 * time.Minute)
		wait := 12*time.Hour + jitter
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (u *Updater) httpGetBytes(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "MiniRemote-Host/"+u.opts.CurrentVersion)
	resp, err := u.opts.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func randomDuration(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	n := binary.LittleEndian.Uint64(b[:]) % uint64(max)
	return time.Duration(n)
}

func defaultApplySetup(setupPath string) error {
	// Launch Inno Setup silently in upgrade mode as a detached child process.
	// The installer stops the service, upgrades mrhost.exe (with rollback), and restarts the service.
	cmd := exec.Command(setupPath, "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/UPGRADE")
	return cmd.Start()
}
