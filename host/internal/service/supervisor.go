package service

import (
	"sync"
	"time"
)

const NoSession uint32 = 0xFFFFFFFF

// SessionEvent represents Windows WTS session and power transitions received by the service.
type SessionEvent int

const (
	EvConsoleConnect SessionEvent = iota
	EvConsoleDisconnect
	EvSessionLogon
	EvSessionLogoff
	EvSessionLock
	EvSessionUnlock
	EvPowerResume
)

// SupervisorAction describes the side effects the service runtime should execute.
type SupervisorAction struct {
	StopAgent        bool
	StartAgentSID    uint32 // NoSession if no start needed
	StartTraySID     uint32 // NoSession if no start needed
	StopTray         bool
	RenewNetwork     bool
	NotifySwitching  bool
	DesktopHint      string // optional hint like "Winlogon" on lock
}

// RestartLimiter enforces exponential backoff (0.5s -> 1s -> 2s -> 5s) and a
// sliding-window cap of 12 restarts per minute to prevent infinite crash loops.
type RestartLimiter struct {
	mu         sync.Mutex
	backoffIdx int
	timestamps []time.Time
}

var backoffSteps = []time.Duration{
	500 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
}

const (
	MaxRestartsPerMinute = 12
	HealthyUptimeReset   = 15 * time.Second
)

// RecordExit evaluates whether an exited agent should be restarted, and after what delay.
// If the agent ran for at least HealthyUptimeReset, the backoff ladder resets.
func (r *RestartLimiter) RecordExit(now time.Time, ranFor time.Duration) (allowed bool, delay time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	cutoff := now.Add(-time.Minute)
	kept := r.timestamps[:0]
	for _, ts := range r.timestamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	r.timestamps = kept

	if len(r.timestamps) >= MaxRestartsPerMinute {
		return false, 0
	}

	if ranFor >= HealthyUptimeReset {
		r.backoffIdx = 0
	}
	delay = backoffSteps[r.backoffIdx]
	if r.backoffIdx < len(backoffSteps)-1 {
		r.backoffIdx++
	}
	r.timestamps = append(r.timestamps, now)
	return true, delay
}

// Reset clears backoff and recent restart history (e.g. on console session switch).
func (r *RestartLimiter) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backoffIdx = 0
	r.timestamps = r.timestamps[:0]
}

// AgentSupervisor is a pure state machine tracking the active console session,
// agent lifecycle, user logon/lock state, and tray lifecycle.
type AgentSupervisor struct {
	mu             sync.Mutex
	ActiveSession  uint32
	AgentSession   uint32
	AgentRunning   bool
	LoggedIn       bool
	Locked         bool
	TraySession    uint32
	TrayRunning    bool
	Limiter        RestartLimiter
}

// NewAgentSupervisor creates an AgentSupervisor initialized with the current console session.
func NewAgentSupervisor(initialSession uint32, loggedIn bool) *AgentSupervisor {
	return &AgentSupervisor{
		ActiveSession: initialSession,
		AgentSession:  NoSession,
		TraySession:   NoSession,
		LoggedIn:      loggedIn,
	}
}

// InitialActions returns the startup actions for the initial console session.
func (s *AgentSupervisor) InitialActions() SupervisorAction {
	s.mu.Lock()
	defer s.mu.Unlock()
	act := SupervisorAction{
		StartAgentSID: NoSession,
		StartTraySID:  NoSession,
	}
	if s.ActiveSession != NoSession {
		act.StartAgentSID = s.ActiveSession
		s.AgentSession = s.ActiveSession
		s.AgentRunning = true
		if s.LoggedIn {
			act.StartTraySID = s.ActiveSession
			s.TraySession = s.ActiveSession
			s.TrayRunning = true
		}
	}
	return act
}

// HandleSessionEvent updates supervisor state and returns required side effects.
func (s *AgentSupervisor) HandleSessionEvent(ev SessionEvent, sessionID uint32) SupervisorAction {
	s.mu.Lock()
	defer s.mu.Unlock()

	act := SupervisorAction{
		StartAgentSID: NoSession,
		StartTraySID:  NoSession,
	}

	switch ev {
	case EvConsoleConnect:
		if sessionID == NoSession {
			return act
		}
		if s.ActiveSession != sessionID || !s.AgentRunning {
			if s.AgentRunning {
				act.StopAgent = true
			}
			s.ActiveSession = sessionID
			s.AgentSession = sessionID
			s.AgentRunning = true
			s.Limiter.Reset()
			act.StartAgentSID = sessionID
			act.NotifySwitching = true
		}

	case EvConsoleDisconnect:
		if sessionID == s.ActiveSession {
			if s.AgentRunning {
				act.StopAgent = true
				s.AgentRunning = false
				s.AgentSession = NoSession
			}
			act.NotifySwitching = true
		}

	case EvSessionLogon:
		s.LoggedIn = true
		s.Locked = false
		if sessionID != NoSession {
			s.ActiveSession = sessionID
			if !s.AgentRunning || s.AgentSession != sessionID {
				if s.AgentRunning {
					act.StopAgent = true
				}
				s.AgentSession = sessionID
				s.AgentRunning = true
				act.StartAgentSID = sessionID
			}
			if !s.TrayRunning || s.TraySession != sessionID {
				if s.TrayRunning {
					act.StopTray = true
				}
				s.TraySession = sessionID
				s.TrayRunning = true
				act.StartTraySID = sessionID
			}
		}

	case EvSessionLogoff:
		if sessionID == s.ActiveSession || s.ActiveSession == NoSession {
			s.LoggedIn = false
			s.Locked = false
			if s.TrayRunning {
				act.StopTray = true
				s.TrayRunning = false
				s.TraySession = NoSession
			}
		}

	case EvSessionLock:
		if sessionID == s.ActiveSession {
			s.Locked = true
			act.DesktopHint = "Winlogon"
		}

	case EvSessionUnlock:
		if sessionID == s.ActiveSession {
			s.Locked = false
			act.DesktopHint = "Default"
		}

	case EvPowerResume:
		act.RenewNetwork = true
		if s.ActiveSession != NoSession && !s.AgentRunning {
			s.AgentSession = s.ActiveSession
			s.AgentRunning = true
			s.Limiter.Reset()
			act.StartAgentSID = s.ActiveSession
		}
	}

	return act
}

// HandleAgentExit computes whether the exited agent should be restarted and after what delay.
func (s *AgentSupervisor) HandleAgentExit(sessionID uint32, ranFor time.Duration, now time.Time) (restart bool, delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sessionID != s.AgentSession {
		return false, 0
	}
	s.AgentRunning = false
	if s.ActiveSession == NoSession || s.ActiveSession != sessionID {
		return false, 0
	}
	ok, d := s.Limiter.RecordExit(now, ranFor)
	if !ok {
		return false, 0
	}
	s.AgentRunning = true
	return true, d
}

// IsLoggedIn reports whether an interactive user is currently logged into the active console session.
func (s *AgentSupervisor) IsLoggedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LoggedIn
}

// IsLocked reports whether the active console session is currently locked.
func (s *AgentSupervisor) IsLocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Locked
}
