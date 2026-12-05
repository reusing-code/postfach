package backup

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Metrics carry outcomes and counts only; no label holds an account name,
// host or address.
type Metrics struct {
	runs     *prometheus.CounterVec
	messages *prometheus.CounterVec
	bytes    prometheus.Counter
	duration prometheus.Histogram
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	f := promauto.With(reg)
	m := &Metrics{
		runs: f.NewCounterVec(prometheus.CounterOpts{
			Name: "postfach_backup_runs_total",
			Help: "Finished backup runs by outcome.",
		}, []string{"outcome"}),
		messages: f.NewCounterVec(prometheus.CounterOpts{
			Name: "postfach_backup_messages_total",
			Help: "Messages handled by backups by result.",
		}, []string{"result"}),
		bytes: f.NewCounter(prometheus.CounterOpts{
			Name: "postfach_backup_bytes_total",
			Help: "Bytes of message bodies downloaded by backups.",
		}),
		duration: f.NewHistogram(prometheus.HistogramOpts{
			Name:    "postfach_backup_run_duration_seconds",
			Help:    "Duration of backup runs.",
			Buckets: []float64{1, 5, 15, 60, 300, 900, 3600, 4 * 3600},
		}),
	}
	for _, o := range []State{StateSucceeded, StatePartial, StateFailed, StateInterrupted} {
		m.runs.WithLabelValues(string(o))
	}
	for _, r := range []string{"stored", "duplicate", "skipped", "failed"} {
		m.messages.WithLabelValues(r)
	}
	return m
}

func (m *Metrics) observe(r *Run) {
	if m == nil {
		return
	}
	m.runs.WithLabelValues(string(r.State)).Inc()
	m.messages.WithLabelValues("stored").Add(float64(r.Stored))
	m.messages.WithLabelValues("duplicate").Add(float64(r.Duplicates))
	m.messages.WithLabelValues("skipped").Add(float64(r.Skipped))
	m.messages.WithLabelValues("failed").Add(float64(r.Failed))
	m.bytes.Add(float64(r.Bytes))
	if r.FinishedAt != nil {
		m.duration.Observe(r.FinishedAt.Sub(r.StartedAt).Seconds())
	}
}
