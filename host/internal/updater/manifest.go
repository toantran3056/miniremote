package updater

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// DefaultRepo is the public GitHub repository hosting releases.
const DefaultRepo = "toantran3056/miniremote"

//go:embed release_pubkey.txt
var embeddedPubKeyFile string

// ReleasePubKeyB64 can be overridden at build time via:
// -ldflags "-X miniremote/host/internal/updater.ReleasePubKeyB64=<base64>"
var ReleasePubKeyB64 string

// EffectivePubKeyB64 returns the configured Ed25519 release public key (base64).
func EffectivePubKeyB64() string {
	if s := strings.TrimSpace(ReleasePubKeyB64); s != "" {
		return s
	}
	for _, line := range strings.Split(embeddedPubKeyFile, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return line
	}
	return ""
}

// Manifest describes a signed MiniRemote Host release hosted on GitHub Releases.
type Manifest struct {
	Version    string `json:"version"`
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	MinVersion string `json:"minVersion,omitempty"`
	Notes      string `json:"notes,omitempty"`
}

var (
	ErrNoPublicKey      = errors.New("release public key not configured")
	ErrInvalidPublicKey = errors.New("invalid release public key")
	ErrInvalidSignature = errors.New("manifest signature verification failed")
	ErrInvalidManifest  = errors.New("invalid release manifest")
	ErrHashMismatch     = errors.New("downloaded installer sha256 mismatch")
	ErrMinVersionTooLow = errors.New("current version is older than manifest minVersion")
)

// GenerateKeypair creates a new Ed25519 keypair encoded as standard base64.
func GenerateKeypair() (pubB64, privB64 string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv), nil
}

// SignManifest signs the exact raw bytes of manifest.json with a base64 Ed25519 private key.
func SignManifest(rawJSON []byte, privB64 string) (string, error) {
	privBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(privB64))
	if err != nil {
		return "", fmt.Errorf("decode private key: %w", err)
	}
	if len(privBytes) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("invalid private key length: got %d, want %d", len(privBytes), ed25519.PrivateKeySize)
	}
	sig := ed25519.Sign(ed25519.PrivateKey(privBytes), rawJSON)
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyManifest verifies the Ed25519 signature over rawJSON and validates manifest fields.
func VerifyManifest(rawJSON []byte, sigB64 string, pubKeyB64 string) (*Manifest, error) {
	pubKeyB64 = strings.TrimSpace(pubKeyB64)
	if pubKeyB64 == "" {
		return nil, ErrNoPublicKey
	}
	pubBytes, err := base64.StdEncoding.DecodeString(pubKeyB64)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, ErrInvalidPublicKey
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return nil, ErrInvalidSignature
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), rawJSON, sigBytes) {
		return nil, ErrInvalidSignature
	}

	var m Manifest
	if err := json.Unmarshal(rawJSON, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if err := ValidateManifest(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ValidateManifest checks required fields of a parsed manifest.
func ValidateManifest(m *Manifest) error {
	if m == nil {
		return ErrInvalidManifest
	}
	if _, _, _, err := ParseSemver(m.Version); err != nil {
		return fmt.Errorf("%w: bad version %q: %v", ErrInvalidManifest, m.Version, err)
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "https://") {
		return fmt.Errorf("%w: url must use https", ErrInvalidManifest)
	}
	h := strings.ToLower(strings.TrimSpace(m.SHA256))
	if len(h) != 64 {
		return fmt.Errorf("%w: sha256 must be 64 hex chars", ErrInvalidManifest)
	}
	if _, err := hex.DecodeString(h); err != nil {
		return fmt.Errorf("%w: sha256 not valid hex", ErrInvalidManifest)
	}
	m.SHA256 = h
	if m.Size <= 0 {
		return fmt.Errorf("%w: size must be > 0", ErrInvalidManifest)
	}
	if strings.TrimSpace(m.MinVersion) != "" {
		if _, _, _, err := ParseSemver(m.MinVersion); err != nil {
			return fmt.Errorf("%w: bad minVersion %q", ErrInvalidManifest, m.MinVersion)
		}
	}
	return nil
}

// ParseSemver parses "1.2.3" or "v1.2.3" (ignoring any "-prerelease" or "+build" suffix).
func ParseSemver(v string) (major, minor, patch int, err error) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, 0, 0, fmt.Errorf("invalid semver %q", v)
	}
	major, err = strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return 0, 0, 0, fmt.Errorf("invalid major in %q", v)
	}
	minor, err = strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return 0, 0, 0, fmt.Errorf("invalid minor in %q", v)
	}
	if len(parts) == 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil || patch < 0 {
			return 0, 0, 0, fmt.Errorf("invalid patch in %q", v)
		}
	}
	return major, minor, patch, nil
}

// CompareSemver returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareSemver(a, b string) (int, error) {
	aMaj, aMin, aPat, err := ParseSemver(a)
	if err != nil {
		return 0, err
	}
	bMaj, bMin, bPat, err := ParseSemver(b)
	if err != nil {
		return 0, err
	}
	if aMaj != bMaj {
		if aMaj < bMaj {
			return -1, nil
		}
		return 1, nil
	}
	if aMin != bMin {
		if aMin < bMin {
			return -1, nil
		}
		return 1, nil
	}
	if aPat != bPat {
		if aPat < bPat {
			return -1, nil
		}
		return 1, nil
	}
	return 0, nil
}

// IsNewerVersion returns true iff candidate is strictly newer than current.
func IsNewerVersion(current, candidate string) (bool, error) {
	cmp, err := CompareSemver(current, candidate)
	if err != nil {
		return false, err
	}
	return cmp < 0, nil
}

// CheckEligibility verifies whether candidate manifest m is newer than currentVersion
// and satisfies m.MinVersion.
func CheckEligibility(currentVersion string, m *Manifest) (bool, error) {
	newer, err := IsNewerVersion(currentVersion, m.Version)
	if err != nil {
		return false, err
	}
	if !newer {
		return false, nil
	}
	if strings.TrimSpace(m.MinVersion) != "" {
		cmp, err := CompareSemver(currentVersion, m.MinVersion)
		if err != nil {
			return false, err
		}
		if cmp < 0 {
			return false, fmt.Errorf("%w: current=%s, minVersion=%s", ErrMinVersionTooLow, currentVersion, m.MinVersion)
		}
	}
	return true, nil
}

// VerifyFileSHA256 computes the SHA-256 of path and compares it against expectedHex.
func VerifyFileSHA256(path, expectedHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := strings.ToLower(hex.EncodeToString(h.Sum(nil)))
	want := strings.ToLower(strings.TrimSpace(expectedHex))
	if got != want {
		return fmt.Errorf("%w: got %s, want %s", ErrHashMismatch, got, want)
	}
	return nil
}
