package config

import (
	"os"
	"path/filepath"
)

// DefaultDataDir returns %ProgramData%\MiniRemote on Windows.
func DefaultDataDir() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "MiniRemote")
}

func ConfigPath(dir string) string   { return filepath.Join(dir, "config.json") }
func IdentityPath(dir string) string { return filepath.Join(dir, "identity.json") }
func IdentityDPAPIPath(dir string) string { return filepath.Join(dir, "identity.dpapi") }
func TrustedPath(dir string) string  { return filepath.Join(dir, "trusted.json") }
func LogsDir(dir string) string      { return filepath.Join(dir, "logs") }
func SessionsLogPath(dir string) string { return filepath.Join(dir, "logs", "sessions.log") }
