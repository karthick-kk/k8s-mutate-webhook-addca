package stats

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordAndCounters(t *testing.T) {
	e := NewEngine(10)
	e.Record(Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	e.Record(Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	e.Record(Event{Kind: "Job", Namespace: "prod", Decision: "excluded", Reason: "Job/nightly-*"})

	c := e.Counters()
	assert.Equal(t, uint64(2), c["Pod/injected"])
	assert.Equal(t, uint64(1), c["Job/excluded"])
	assert.Equal(t, uint64(3), e.Total())
}

func TestRingBufferEviction(t *testing.T) {
	e := NewEngine(3)
	for i := 0; i < 5; i++ {
		e.Record(Event{Kind: "Pod", Decision: "injected"})
	}
	evs := e.Recent(0, 100)
	require.Len(t, evs, 3, "only newest 3 events retained")
	// Seqs are monotonic even after eviction
	assert.Equal(t, []uint64{3, 4, 5}, []uint64{evs[0].Seq, evs[1].Seq, evs[2].Seq})
}

func TestRecentSinceCursor(t *testing.T) {
	e := NewEngine(10)
	for i := 0; i < 4; i++ {
		e.Record(Event{Kind: "Pod", Decision: "injected"})
	}
	evs := e.Recent(2, 100)
	assert.Equal(t, []uint64{3, 4}, []uint64{evs[0].Seq, evs[1].Seq})

	limited := e.Recent(0, 2)
	assert.Len(t, limited, 2)
	assert.Equal(t, uint64(1), limited[0].Seq, "oldest-first ordering")
}

// n <= 0 must return nil/empty without panicking (a negative n would
// otherwise slice bounds-panic when truncating the live events).
func TestRecentClampsNonPositiveN(t *testing.T) {
	e := NewEngine(4)
	e.Record(Event{Kind: "Pod", Decision: "injected"})
	assert.Nil(t, e.Recent(0, 0))
	assert.Nil(t, e.Recent(0, -1))
}

func TestRecordAssignsDefaults(t *testing.T) {
	e := NewEngine(5)
	e.Record(Event{Kind: "Pod", Decision: "injected"})
	ev := e.Recent(0, 1)[0]
	assert.False(t, ev.Time.IsZero())
	assert.Equal(t, "webhook", ev.Engine)
	assert.Equal(t, uint64(1), ev.Seq)
}

func TestConcurrentRecorders(t *testing.T) {
	e := NewEngine(1000)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 250; i++ {
				e.Record(Event{Kind: "Pod", Decision: "injected"})
			}
		}()
	}
	wg.Wait()
	c := e.Counters()
	assert.Equal(t, uint64(2000), c["Pod/injected"])
	assert.Equal(t, uint64(2000), e.Total())
}
