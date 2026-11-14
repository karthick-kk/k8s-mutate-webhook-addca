package stats

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
)

func TestPromCollectorReflectsCounters(t *testing.T) {
	e := NewEngine(10)
	e.Record(Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	e.Record(Event{Kind: "Job", Namespace: "prod", Decision: "excluded"})
	c := e.NewPromCollector()

	// CollectAndCount returns just an int in client_golang v1.21.1.
	count := testutil.CollectAndCount(c)
	assert.Positive(t, count)
	// Gauge values match counters (HELP/TYPE text must match the collector).
	assert.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(`
# HELP kubetrust_admission_total Admission decisions recorded by this replica.
# TYPE kubetrust_admission_total gauge
kubetrust_admission_total{decision="injected",kind="Pod"} 1
kubetrust_admission_total{decision="excluded",kind="Job"} 1
`)))
}
