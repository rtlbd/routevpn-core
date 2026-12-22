package scheduler

import (
	"github.com/prometheus/client_golang/prometheus"
)

// metrics are the scheduler's aggregates (ADR-0040 §7). Their labels are
// fixed sets (mode, agreement, move reason): never anything about a
// request or a client.
type metrics struct {
	decisions *prometheus.CounterVec
	shadow    *prometheus.CounterVec
	rttSaved  prometheus.Histogram
	relaxed   prometheus.Counter
	moves     *prometheus.CounterVec
	// The fleet placement on Auto (PlaceFleet).
	fleet         *prometheus.CounterVec
	fleetShadow   *prometheus.CounterVec
	fleetRTTSaved prometheus.Histogram
}

func newMetrics() *metrics {
	return &metrics{
		decisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "decisions_total",
			Help: "Placement decisions (Pick calls), by placement mode.",
		}, []string{"mode"}),
		shadow: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "shadow_total",
			Help: "Shadow mode: auto connects with a known client location, by whether the geo choice is in the region legacy chose.",
		}, []string{"agree"}),
		rttSaved: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "shadow_rtt_saved_ms",
			Help:    "Shadow mode: estimated round trip (ms) the geo choice would save over the legacy choice (0 when it saves none).",
			Buckets: []float64{1, 5, 10, 20, 30, 50, 80, 120, 160, 240, 320},
		}),
		relaxed: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "limits_relaxed_total",
			Help: "Geo placements where the CPU, memory and uplink limits excluded every eligible node and the legacy algorithm placed the peer.",
		}),
		moves: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "moves_total",
			Help: "Connects that moved a device off its live node, by reason (ineligible, limits, probe, distance).",
		}, []string{"reason"}),
		fleet: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "fleet_placements_total",
			Help: "Geo mode: Auto fleet connects by outcome (kept, nearest, moved_limits, moved_probe, moved_distance, " +
				"no_location and relaxed: the installation used last answered as in legacy mode).",
		}, []string{"outcome"}),
		fleetShadow: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "fleet_shadow_total",
			Help: "Shadow mode: Auto fleet connects with a known client location, by whether the geo choice is in the region of the legacy choice.",
		}, []string{"agree"}),
		fleetRTTSaved: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "routevpn", Subsystem: "scheduler", Name: "fleet_shadow_rtt_saved_ms",
			Help:    "Shadow mode: estimated round trip (ms) the geo fleet choice would save over the legacy one (0 when it saves none).",
			Buckets: []float64{1, 5, 10, 20, 30, 50, 80, 120, 160, 240, 320},
		}),
	}
}

// register registers the metrics on reg (nil: none) and creates the
// series a dashboard expects, so they read 0 instead of being absent.
func (m *metrics) register(reg prometheus.Registerer, mode Mode) error {
	m.decisions.WithLabelValues(string(mode))
	m.shadow.WithLabelValues("true")
	m.shadow.WithLabelValues("false")
	for _, reason := range []string{MoveIneligible, MoveLimits, MoveProbe, MoveDistance} {
		m.moves.WithLabelValues(reason)
	}
	for _, o := range fleetOutcomes {
		m.fleet.WithLabelValues(o)
	}
	m.fleetShadow.WithLabelValues("true")
	m.fleetShadow.WithLabelValues("false")
	if reg == nil {
		return nil
	}
	for _, c := range []prometheus.Collector{m.decisions, m.shadow, m.rttSaved, m.relaxed, m.moves,
		m.fleet, m.fleetShadow, m.fleetRTTSaved} {
		if err := reg.Register(c); err != nil {
			return err
		}
	}
	return nil
}
