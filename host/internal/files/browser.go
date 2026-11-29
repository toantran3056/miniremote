//go:build windows

package files

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const driveFixed = 3

var (
	modKernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procGetLogicalDriveStrsW  = modKernel32.NewProc("GetLogicalDriveStringsW")
	procGetDriveTypeW         = modKernel32.NewProc("GetDriveTypeW")
)

type RootEntry struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"` // Unix seconds
}

// DefaultDownloadDir returns %USERPROFILE%\Downloads\MiniRemote.
func DefaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("USERPROFILE")
	}
	return DownloadDirForProfile(home)
}

// DownloadDirForProfile returns <profileDir>\Downloads\MiniRemote.
func DownloadDirForProfile(profileDir string) string {
	return filepath.Join(profileDir, "Downloads", "MiniRemote")
}

// AllowedRoots returns the user's Desktop/Documents/Downloads/Pictures/Videos + fixed local drives.
func AllowedRoots() []RootEntry {
	home, _ := os.UserHomeDir()
	return AllowedRootsForProfile(home)
}

// AllowedRootsForProfile returns Desktop/Documents/Downloads/Pictures/Videos under profileDir + fixed local drives.
func AllowedRootsForProfile(profileDir string) []RootEntry {
	var roots []RootEntry
	if profileDir != "" {
		for _, sub := range []string{"Desktop", "Documents", "Downloads", "Pictures", "Videos"} {
			p := filepath.Join(profileDir, sub)
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				roots = append(roots, RootEntry{Label: sub, Path: p})
			}
		}
	}
	for _, drv := range fixedLocalDrives() {
		roots = append(roots, RootEntry{Label: "Ổ đĩa " + strings.TrimSuffix(drv, `\`), Path: drv})
	}
	return roots
}

func fixedLocalDrives() []string {
	buf := make([]uint16, 256)
	n, _, _ := procGetLogicalDriveStrsW.Call(uintptr(len(buf)-1), uintptr(unsafe.Pointer(&buf[0])))
	if n == 0 || int(n) >= len(buf) {
		return nil
	}
	var out []string
	start := 0
	for i := 0; i < int(n); i++ {
		if buf[i] == 0 {
			if i > start {
				drv := syscall.UTF16ToString(buf[start:i])
				p, _ := syscall.UTF16PtrFromString(drv)
				dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(p)))
				if dt == driveFixed {
					out = append(out, drv)
				}
			}
			start = i + 1
		}
	}
	return out
}

// ValidatePath ensures rawPath is absolute, contains no traversal/null bytes,
// resolves symlinks/junctions, and stays strictly inside one of roots.
func ValidatePath(rawPath string, roots []RootEntry) (string, error) {
	if rawPath == "" || strings.ContainsRune(rawPath, 0) {
		return "", errors.New("invalid empty path")
	}
	// Reject explicit ".." traversal segments before cleaning
	for _, seg := range strings.FieldsFunc(rawPath, func(r rune) bool { return r == '\\' || r == '/' }) {
		if seg == ".." {
			return "", errors.New("path traversal '..' is forbidden")
		}
	}
	cleaned := filepath.Clean(rawPath)
	if !filepath.IsAbs(cleaned) {
		return "", errors.New("path must be absolute")
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", fmt.Errorf("cannot resolve path: %w", err)
	}
	resolvedClean := filepath.Clean(resolved)
	lowResolved := strings.ToLower(resolvedClean)

	for _, r := range roots {
		rootResolved, err := filepath.EvalSymlinks(r.Path)
		if err != nil {
			rootResolved = r.Path
		}
		rootClean := filepath.Clean(rootResolved)
		lowRoot := strings.ToLower(rootClean)
		if lowResolved == lowRoot {
			return resolvedClean, nil
		}
		prefix := lowRoot
		if !strings.HasSuffix(prefix, `\`) {
			prefix += `\`
		}
		if strings.HasPrefix(lowResolved, prefix) {
			return resolvedClean, nil
		}
	}
	return "", errors.New("path is outside allowed directories")
}

// ListDir lists entries in path (or returns allowed roots when path == "").
func ListDir(path string, roots []RootEntry) ([]Entry, error) {
	if strings.TrimSpace(path) == "" {
		out := make([]Entry, 0, len(roots))
		for _, r := range roots {
			out = append(out, Entry{
				Name:  r.Label,
				Path:  r.Path,
				IsDir: true,
			})
		}
		return out, nil
	}

	valid, err := ValidatePath(path, roots)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(valid)
	if err != nil {
		return nil, err
	}

	out := make([]Entry, 0, len(des))
	for _, de := range des {
		full := filepath.Join(valid, de.Name())
		// Skip reparse points/symlinks that escape allowed roots
		if de.Type()&os.ModeSymlink != 0 {
			if _, vErr := ValidatePath(full, roots); vErr != nil {
				continue
			}
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		out = append(out, Entry{
			Name:    de.Name(),
			Path:    full,
			IsDir:   de.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime().Unix(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// SanitizeFilename strips directory components and forbidden Windows filename characters.
func SanitizeFilename(raw string) string {
	base := filepath.Base(strings.ReplaceAll(raw, "\\", "/"))
	base = strings.TrimSpace(base)
	replacer := strings.NewReplacer(
		"<", "_", ">", "_", ":", "_", "\"", "_", "/", "_", "\\", "_", "|", "_", "?", "_", "*", "_",
	)
	base = replacer.Replace(base)
	base = strings.Trim(base, ". ")
	if base == "" || base == "." || base == ".." {
		base = "file"
	}
	return base
}

// UniqueFilename returns a non-colliding filename in dir, appending " (1)", " (2)" if needed.
func UniqueFilename(dir, rawName string) (string, string) {
	clean := SanitizeFilename(rawName)
	ext := filepath.Ext(clean)
	stem := strings.TrimSuffix(clean, ext)

	candidate := clean
	full := filepath.Join(dir, candidate)
	for i := 1; ; i++ {
		_, errFinal := os.Stat(full)
		_, errPart := os.Stat(full + ".part")
		if os.IsNotExist(errFinal) && os.IsNotExist(errPart) {
			return candidate, full
		}
		candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		full = filepath.Join(dir, candidate)
	}
}
