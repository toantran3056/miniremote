package encode

import (
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	OpenH264DLLName = "openh264-2.7.0-win64.dll"
	OpenH264URL     = "https://ciscobinary.openh264.org/openh264-2.7.0-win64.dll.bz2"
	OpenH264SHA256  = "0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288"
)

// VerifyOpenH264DLL returns true if path exists and matches the expected Cisco SHA-256 hash.
func VerifyOpenH264DLL(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), OpenH264SHA256)
}

// OpenH264Status reports whether the Cisco OpenH264 DLL is present and SHA-256 verified.
func OpenH264Status(dirs ...string) (present bool, verified bool, path string) {
	for _, d := range dirs {
		if d == "" {
			continue
		}
		p := filepath.Join(d, OpenH264DLLName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true, VerifyOpenH264DLL(p), p
		}
	}
	if p, err := FindOpenH264DLL(); err == nil && p != "" {
		return true, VerifyOpenH264DLL(p), p
	}
	return false, false, ""
}

// EnsureOpenH264DLL ensures the Cisco OpenH264 Win64 DLL is present in dstDir and SHA-256 verified.
// If missing or corrupted, it downloads the bzip2 archive directly from Cisco and verifies SHA-256.
func EnsureOpenH264DLL(ctx context.Context, dstDir string) (string, error) {
	outPath := filepath.Join(dstDir, OpenH264DLLName)
	if VerifyOpenH264DLL(outPath) {
		return outPath, nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", fmt.Errorf("create dir %s: %w", dstDir, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, OpenH264URL, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download OpenH264 from Cisco: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Cisco OpenH264 HTTP %s", resp.Status)
	}

	tmpPath := outPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return "", fmt.Errorf("create temp DLL: %w", err)
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), bzip2.NewReader(resp.Body))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("decompress OpenH264: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}

	got := strings.ToLower(hex.EncodeToString(h.Sum(nil)))
	if got != OpenH264SHA256 {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("OpenH264 SHA-256 mismatch: got %s, want %s", got, OpenH264SHA256)
	}

	_ = os.Remove(outPath)
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("install OpenH264 DLL: %w", err)
	}
	return outPath, nil
}
