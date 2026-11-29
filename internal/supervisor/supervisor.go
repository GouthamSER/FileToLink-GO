// Package supervisor implements graceful restarts (auto / manual / error-triggered).
package supervisor

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// restartErrors are network-ish errors that trigger an automatic restart.
var restartErrors = []string{
	"upstream connect error", "connection reset", "connection aborted", "server disconnected",
	"server closed the connection", "network is unreachable", "socket error", "read timeout",
	"write timeout", "timeout error",
}

const cooldown = 5 * time.Minute

// Supervisor triggers a clean process exit; the platform restarts the container.
type Supervisor struct {
	Active   func() int64      // live streams
	Notify   func(text string) // post to LOG_CHANNEL
	Shutdown func()            // cancels the root context
	mu       sync.Mutex
	last     time.Time
}

// OnError restarts the bot if the error looks like a fatal network problem.
func (s *Supervisor) OnError(err error, ctx string) {
	t := strings.ToLower(err.Error())
	for _, e := range restartErrors {
		if strings.Contains(t, e) {
			slog.Error("[AUTO-RESTART]", "ctx", ctx, "err", err)
			s.restart(ctx)
			return
		}
	}
}

func (s *Supervisor) restart(reason string) {
	if n := s.Active(); n > 0 {
		slog.Warn("restart skipped (active streams)", "streams", n)
		return
	}
	s.mu.Lock()
	if time.Since(s.last) < cooldown && !s.last.IsZero() {
		s.mu.Unlock()
		slog.Warn("restart skipped (cooldown active)")
		return
	}
	s.last = time.Now()
	s.mu.Unlock()

	now := time.Now().In(IST()).Format("02-01-2006 | 03:04:05 PM")
	s.Notify(fmt.Sprintf("🚨 <b>Critical Network Error</b>\n\n🧩 Reason: <code>%s</code>\n⏰ Time: <code>%s</code>\n🔄 Action: <code>Auto Restart</code>", reason, now))
	time.Sleep(2 * time.Second)
	s.Shutdown()
}

// IST returns Asia/Kolkata (falls back to a fixed +05:30 zone).
func IST() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}
