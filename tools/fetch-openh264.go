//go:build ignore

// Helper invoked by tools/build.ps1 to download Cisco OpenH264 Win64 DLL directly from Cisco,
// decompress bzip2, and verify its SHA-256 hash.
package main

import (
	"compress/bzip2"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	ciscoURL       = "https://ciscobinary.openh264.org/openh264-2.7.0-win64.dll.bz2"
	expectedSHA256 = "0ef5e7f3b38753b15c13afa0418d4d7805fa228e6adfd3e425bbf758cff1c288"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: go run tools/fetch-openh264.go <output-dll-path>")
		os.Exit(1)
	}
	outPath := os.Args[1]

	if st, err := os.Stat(outPath); err == nil && !st.IsDir() {
		if ok, got := verifyFile(outPath); ok {
			fmt.Printf("OpenH264 DLL already present and verified (%s)\n", outPath)
			return
		} else {
			fmt.Printf("Existing OpenH264 DLL hash mismatch (got %s), re-downloading...\n", got)
		}
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Downloading %s ...\n", ciscoURL)
	resp, err := http.Get(ciscoURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "download failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "unexpected HTTP status: %s\n", resp.Status)
		os.Exit(1)
	}

	tmpPath := outPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp file: %v\n", err)
		os.Exit(1)
	}

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), bzip2.NewReader(resp.Body))
	_ = f.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		fmt.Fprintf(os.Stderr, "decompress failed: %v\n", err)
		os.Exit(1)
	}

	gotHash := strings.ToLower(hex.EncodeToString(h.Sum(nil)))
	if gotHash != expectedSHA256 {
		_ = os.Remove(tmpPath)
		fmt.Fprintf(os.Stderr, "SHA-256 MISMATCH!\n  expected: %s\n  got:      %s\n", expectedSHA256, gotHash)
		os.Exit(1)
	}

	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		fmt.Fprintf(os.Stderr, "rename failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("OpenH264 DLL verified (%d bytes, SHA-256 OK): %s\n", n, outPath)
}

func verifyFile(path string) (bool, string) {
	f, err := os.Open(path)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, ""
	}
	got := strings.ToLower(hex.EncodeToString(h.Sum(nil)))
	return got == expectedSHA256, got
}
