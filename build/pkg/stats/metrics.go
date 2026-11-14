package stats

import (
	"strings"

	"github.com/prometheus/client_golang/prometheus"
)

// promCollector is a live Collector: every Collect re-reads the engine's
// Counters() snapshot, so the exposed gauges always reflect this replica's
// current decision totals (per-replica by design, spec §15.2) without the
// collector holding any registration-time copy of the data.
type promCollector struct{ e *Engine }

// Describe sends the metric's descriptor. The registry keys descriptors by
// fqName plus label names, so the descriptor emitted here (via GaugeVec) and
// the fully-qualified descriptor built in Collect are the same metric.
func (p promCollector) Describe(ch chan<- *prometheus.Desc) {
	prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "kubetrust_admission_total"},
		[]string{"kind", "decision"}).Describe(ch)
}

// Collect emits one gauge per "Kind/decision" counter key.
func (p promCollector) Collect(ch chan<- prometheus.Metric) {
	for k, v := range p.e.Counters() {
		kind, decision, _ := strings.Cut(k, "/")
		g := prometheus.MustNewConstMetric(
			prometheus.NewDesc("kubetrust_admission_total",
				"Admission decisions recorded by this replica.",
				[]string{"kind", "decision"}, nil),
			prometheus.GaugeValue, float64(v), kind, decision)
		ch <- g
	}
}

// NewPromCollector returns a Collector exposing this replica's decision
// counters as kubetrust_admission_total{kind, decision} (per-replica gauge).
func (e *Engine) NewPromCollector() prometheus.Collector { return promCollector{e: e} }
