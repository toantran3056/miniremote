package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// MonthUsage records relay traffic for a single calendar month (YYYY-MM).
type MonthUsage struct {
	Month     string `json:"month"`
	BytesSent uint64 `json:"bytesSent"`
	BytesRecv uint64 `json:"bytesRecv"`
	UpdatedAt int64  `json:"updatedAt"`
}

// UsageSnapshot summarizes current month TURN usage against configured budget.
type UsageSnapshot struct {
	Month      string  `json:"month"`
	BytesSent  uint64  `json:"bytesSent"`
	BytesRecv  uint64  `json:"bytesRecv"`
	TotalBytes uint64  `json:"totalBytes"`
	UsedMB     float64 `json:"usedMB"`
	BudgetMB   float64 `json:"budgetMB"`
	Percent    float64 `json:"percent"`
	Warning    bool    `json:"warning"`
	Exceeded   bool    `json:"exceeded"`
}

// UsageTracker persists monthly TURN relay byte usage in usage.json.
type UsageTracker struct {
	mu      sync.Mutex
	path    string
	now     func() time.Time
	current MonthUsage
}

// LoadUsageTracker opens or initializes usage.json in dir.
func LoadUsageTracker(dir string) (*UsageTracker, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ut := &UsageTracker{
		path: UsagePath(dir),
		now:  time.Now,
	}
	month := ut.now().Format("2006-01")
	ut.current = MonthUsage{Month: month}

	raw, err := os.ReadFile(ut.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ut, nil
		}
		return nil, fmt.Errorf("read %s: %w", ut.path, err)
	}
	var loaded MonthUsage
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ut.path, err)
	}
	if loaded.Month == month {
		ut.current = loaded
	}
	return ut, nil
}

// Add increments sent/received relay bytes and persists usage.json.
func (ut *UsageTracker) Add(sentDelta, recvDelta uint64) error {
	if sentDelta == 0 && recvDelta == 0 {
		return nil
	}
	ut.mu.Lock()
	defer ut.mu.Unlock()

	now := ut.now()
	month := now.Format("2006-01")
	if ut.current.Month != month {
		ut.current = MonthUsage{Month: month}
	}
	ut.current.BytesSent += sentDelta
	ut.current.BytesRecv += recvDelta
	ut.current.UpdatedAt = now.Unix()

	out, err := json.MarshalIndent(ut.current, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ut.path, out, 0o600)
}

// Snapshot returns current month usage evaluated against budgetMB and warnAtPercent.
func (ut *UsageTracker) Snapshot(budgetMB, warnAtPercent float64) UsageSnapshot {
	ut.mu.Lock()
	defer ut.mu.Unlock()

	month := ut.now().Format("2006-01")
	if ut.current.Month != month {
		ut.current = MonthUsage{Month: month}
	}

	total := ut.current.BytesSent + ut.current.BytesRecv
	usedMB := float64(total) / (1024.0 * 1024.0)
	pct := 0.0
	if budgetMB > 0 {
		pct = (usedMB / budgetMB) * 100.0
	}
	return UsageSnapshot{
		Month:      ut.current.Month,
		BytesSent:  ut.current.BytesSent,
		BytesRecv:  ut.current.BytesRecv,
		TotalBytes: total,
		UsedMB:     usedMB,
		BudgetMB:   budgetMB,
		Percent:    pct,
		Warning:    budgetMB > 0 && warnAtPercent > 0 && pct >= warnAtPercent,
		Exceeded:   budgetMB > 0 && usedMB >= budgetMB,
	}
}
