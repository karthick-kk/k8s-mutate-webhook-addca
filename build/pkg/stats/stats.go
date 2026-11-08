// Package stats holds in-process admission statistics: monotonic counters and
// a bounded ring of recent events. Data is per-replica by design (spec §15.2).
package stats

import (
	"sort"
	"sync"
	"time"
)

type Event struct {
	Seq        uint64    `json:"seq"`
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Namespace  string    `json:"namespace"`
	Decision   string    `json:"decision"` // injected | excluded | noop | error
	Reason     string    `json:"reason,omitempty"`
	Engine     string    `json:"engine"` // "webhook"
	DurationMS int64     `json:"durationMs"`
}

// Engine is safe for concurrent use.
type Engine struct {
	mu       sync.Mutex
	counters map[string]uint64
	events   []Event // ring buffer
	head     int     // next write position
	size     int
	nextSeq  uint64
}

func NewEngine(history int) *Engine {
	if history < 1 {
		history = 1
	}
	return &Engine{
		counters: make(map[string]uint64),
		events:   make([]Event, history),
		size:     history,
	}
}

// Record stores an event and bumps counters. It assigns Seq, Time (if zero)
// and Engine (if empty).
func (e *Engine) Record(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.nextSeq++
	ev.Seq = e.nextSeq
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Engine == "" {
		ev.Engine = "webhook"
	}
	e.counters[key(ev)]++
	e.events[e.head] = ev
	e.head = (e.head + 1) % e.size
}

func key(ev Event) string { return ev.Kind + "/" + ev.Decision }

// Counters returns a snapshot keyed "Kind/decision".
func (e *Engine) Counters() map[string]uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]uint64, len(e.counters))
	for k, v := range e.counters {
		out[k] = v
	}
	return out
}

// Recent returns up to n events with Seq > sinceSeq in ascending
// (oldest-first) order — a gap-free cursor-paging contract for SSE replay.
// For a latest-window view (last N events), call Recent(max(0, Total()-n), n).
func (e *Engine) Recent(sinceSeq uint64, n int) []Event {
	if n <= 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// Collect live (non-zero-Seq) events in ring order, then sort by Seq.
	live := make([]Event, 0, e.size)
	for i := 0; i < e.size; i++ {
		if ev := e.events[i]; ev.Seq > sinceSeq {
			live = append(live, ev)
		}
	}
	sort.Slice(live, func(i, j int) bool { return live[i].Seq < live[j].Seq })
	if len(live) > n {
		live = live[:n]
	}
	return live
}

// Total returns the number of events ever recorded (cursor high-water mark).
func (e *Engine) Total() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.nextSeq
}
