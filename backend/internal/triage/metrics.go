package triage

import "github.com/prometheus/client_golang/prometheus"

// Metrics counts applied triage actions. Labels are fixed enums.
type Metrics struct {
	actions *prometheus.CounterVec
}

// NewMetrics registers postfach_triage_actions_total{action, result}:
// action is archive, trash, keep or copy; result is applied, stale, failed
// or not_applied.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{actions: prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "postfach_triage_actions_total",
		Help: "Inbox triage actions by action and result.",
	}, []string{"action", "result"})}
	reg.MustRegister(m.actions)
	return m
}

func (m *Metrics) add(action, result string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.actions.WithLabelValues(action, result).Add(float64(n))
}
