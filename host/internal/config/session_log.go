package config

import (
	"bufio"
	"fmt"
	"os"
	"sync"
	"time"
)

var sessionLogMu sync.Mutex

// AppendSessionLog appends one sanitized audit line to %ProgramData%\MiniRemote\logs\sessions.log.
// NEVER logs clipboard contents, file names, or keystrokes.
func AppendSessionLog(dataDir, line string) error {
	sessionLogMu.Lock()
	defer sessionLogMu.Unlock()

	logsDir := LogsDir(dataDir)
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		return err
	}
	p := SessionsLogPath(dataDir)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s | %s\n", time.Now().Format(time.RFC3339), line)
	return err
}

func LogSessionEvent(dataDir, event, device, connType string, dur time.Duration) {
	if dur > 0 {
		_ = AppendSessionLog(dataDir, fmt.Sprintf("event=%s | device=%q | conn=%q | duration=%ds", event, device, connType, int(dur.Seconds())))
	} else {
		_ = AppendSessionLog(dataDir, fmt.Sprintf("event=%s | device=%q | conn=%q", event, device, connType))
	}
}

func LogInviteEvent(dataDir, inviter, newDevice string) {
	_ = AppendSessionLog(dataDir, fmt.Sprintf("event=invite_paired | invitedBy=%q | newDevice=%q", inviter, newDevice))
}

// ReadRecentSessionLogs returns up to maxLines most recent lines from sessions.log (newest first).
func ReadRecentSessionLogs(dataDir string, maxLines int) []string {
	sessionLogMu.Lock()
	defer sessionLogMu.Unlock()

	if maxLines <= 0 {
		maxLines = 50
	}
	f, err := os.Open(SessionsLogPath(dataDir))
	if err != nil {
		return nil
	}
	defer f.Close()

	var all []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		all = append(all, sc.Text())
	}
	if len(all) > maxLines {
		all = all[len(all)-maxLines:]
	}
	// Reverse so newest is first
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all
}
