package dashboard

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// defaultAuditHistory bounds the in-memory audit ring (per-replica, in-process
// — same durability model as the stats ring, spec §15.2).
const defaultAuditHistory = 1000

// AuditEntry is one recorded dashboard action (spec §11 /api/audit).
type AuditEntry struct {
	Time     time.Time `json:"time"`
	Action   string    `json:"action"`
	Target   string    `json:"target"`
	SourceIP string    `json:"sourceIp"`
}

// Audit is a bounded ring of recent UI-action records. Safe for concurrent
// use: a mutex guards head and the backing slice (same shape as pkg/stats).
type Audit struct {
	mu      sync.Mutex
	entries []AuditEntry // ring buffer
	head    int          // next write position
	size    int
}

// NewAudit builds an audit ring holding the last history entries (minimum 1).
func NewAudit(history int) *Audit {
	if history < 1 {
		history = 1
	}
	return &Audit{
		entries: make([]AuditEntry, history),
		size:    history,
	}
}

// Record stores an entry and logs one JSON line to stderr (log.Printf's
// destination) so the entry lands in container logs as well as the in-memory
// ring.
func (a *Audit) Record(action, target, sourceIP string) {
	entry := AuditEntry{
		Time:     time.Now(),
		Action:   action,
		Target:   target,
		SourceIP: sourceIP,
	}
	a.mu.Lock()
	a.entries[a.head] = entry
	a.head = (a.head + 1) % a.size
	a.mu.Unlock()
	if line, err := json.Marshal(entry); err == nil {
		log.Printf("%s", line)
	}
}

// Recent returns up to n entries, newest first. The ring is written in order
// and (unlike pkg/stats) every Record stamps its own Time, so unwritten slots
// are zero-Time and always sit contiguously "ahead" of head: scanning
// backwards from head-1 yields newest-first without sorting, and the first
// zero-Time marks the boundary of the written region.
func (a *Audit) Recent(n int) []AuditEntry {
	if n <= 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuditEntry, 0, min(n, a.size))
	for i := 1; i <= a.size && len(out) < n; i++ {
		entry := a.entries[(a.head-i+a.size)%a.size]
		if entry.Time.IsZero() {
			break
		}
		out = append(out, entry)
	}
	return out
}

// remoteIP extracts the audit source IP: the first X-Forwarded-For value when
// present (the dashboard sits behind kubectl proxy / an optional ingress),
// else the host part of RemoteAddr.
func remoteIP(r *http.Request) string {
	if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
		return strings.TrimSpace(strings.Split(xf, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
