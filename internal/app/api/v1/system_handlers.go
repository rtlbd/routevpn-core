package v1

import (
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/rtlbd/routevpn-core/internal/sysinfo"
)

// The System page (ADR-0044): the Core server, its processes, database,
// Valkey and versions. Read only; the service checks system:read as well
// as the route table.

type systemBuildView struct {
	Version   string     `json:"version"`
	Commit    string     `json:"commit"`
	BuildTime *time.Time `json:"build_time"`
	GoVersion string     `json:"go_version"`
}

type systemHostView struct {
	SampledAt        time.Time `json:"sampled_at"`
	OSName           *string   `json:"os_name"`
	Kernel           string    `json:"kernel"`
	Architecture     string    `json:"architecture"`
	CPUModel         *string   `json:"cpu_model"`
	CPUCores         int       `json:"cpu_cores"`
	BootedAt         time.Time `json:"booted_at"`
	CPUPercent       float64   `json:"cpu_percent"`
	Load1m           float64   `json:"load_1m"`
	Load5m           float64   `json:"load_5m"`
	Load15m          float64   `json:"load_15m"`
	MemoryUsedBytes  int64     `json:"memory_used_bytes"`
	MemoryTotalBytes int64     `json:"memory_total_bytes"`
	SwapUsedBytes    int64     `json:"swap_used_bytes"`
	SwapTotalBytes   int64     `json:"swap_total_bytes"`
	DiskUsedBytes    *int64    `json:"disk_used_bytes"`
	DiskTotalBytes   *int64    `json:"disk_total_bytes"`
}

type systemProcessView struct {
	Component      string    `json:"component"`
	Instance       string    `json:"instance"`
	Version        string    `json:"version"`
	Commit         string    `json:"commit"`
	StartedAt      time.Time `json:"started_at"`
	LastSeenAt     time.Time `json:"last_seen_at"`
	Stale          bool      `json:"stale"`
	MemoryRSSBytes *int64    `json:"memory_rss_bytes"`
	Goroutines     int       `json:"goroutines"`
}

type systemTableView struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

type systemDatabaseView struct {
	Version        string            `json:"version"`
	SizeBytes      int64             `json:"size_bytes"`
	Connections    int               `json:"connections"`
	MaxConnections int               `json:"max_connections"`
	SchemaCurrent  int64             `json:"schema_current"`
	SchemaLatest   int64             `json:"schema_latest"`
	LargestTables  []systemTableView `json:"largest_tables"`
}

type systemValkeyView struct {
	Version          string `json:"version"`
	UsedMemoryBytes  int64  `json:"used_memory_bytes"`
	MaxMemoryBytes   *int64 `json:"max_memory_bytes"`
	Keys             int64  `json:"keys"`
	ConnectedClients int    `json:"connected_clients"`
}

type systemAgentView struct {
	Version *string `json:"version"`
	Nodes   int     `json:"nodes"`
}

type systemOverviewView struct {
	CheckedAt time.Time           `json:"checked_at"`
	Build     systemBuildView     `json:"build"`
	Host      *systemHostView     `json:"host"`
	Processes []systemProcessView `json:"processes"`
	Database  systemDatabaseView  `json:"database"`
	Valkey    *systemValkeyView   `json:"valkey"`
	Agents    []systemAgentView   `json:"agents"`
}

// systemMetricsView is the Core server's samples averaged over time
// buckets.
type systemMetricsView struct {
	Range       string                   `json:"range"`
	StepSeconds int                      `json:"step_seconds"`
	From        time.Time                `json:"from"`
	To          time.Time                `json:"to"`
	Points      []systemMetricsPointView `json:"points"`
}

type systemMetricsPointView struct {
	At               time.Time `json:"at"`
	Samples          int       `json:"samples"`
	CPUPercent       float64   `json:"cpu_percent"`
	MemoryUsedBytes  int64     `json:"memory_used_bytes"`
	MemoryTotalBytes int64     `json:"memory_total_bytes"`
	Load1m           float64   `json:"load_1m"`
	DiskUsedBytes    *int64    `json:"disk_used_bytes"`
	DiskTotalBytes   *int64    `json:"disk_total_bytes"`
}

// round2 keeps two decimals: the samples are stored as real, whose
// float64 form carries noise (0.52 reads 0.5199999809265137).
func round2(v float64) float64 { return math.Round(v*100) / 100 }

func newSystemOverviewView(o *sysinfo.Overview) systemOverviewView {
	v := systemOverviewView{
		CheckedAt: o.CheckedAt.UTC(),
		Build: systemBuildView{Version: o.Build.Version, Commit: o.Build.Commit, BuildTime: utcPtr(o.Build.BuildTime),
			GoVersion: o.Build.GoVersion},
		Processes: make([]systemProcessView, len(o.Processes)),
		Database: systemDatabaseView{Version: o.Database.Version, SizeBytes: o.Database.SizeBytes,
			Connections: o.Database.Connections, MaxConnections: o.Database.MaxConnections,
			SchemaCurrent: o.Database.SchemaCurrent, SchemaLatest: o.Database.SchemaLatest,
			LargestTables: make([]systemTableView, len(o.Database.LargestTables))},
		Agents: make([]systemAgentView, len(o.Agents)),
	}
	if h := o.Host; h != nil {
		v.Host = &systemHostView{SampledAt: h.SampledAt.UTC(), OSName: h.OSName, Kernel: h.Kernel, Architecture: h.Architecture,
			CPUModel: h.CPUModel, CPUCores: h.CPUCores, BootedAt: h.BootedAt.UTC(), CPUPercent: round2(h.CPUPercent),
			Load1m: round2(h.Load1), Load5m: round2(h.Load5), Load15m: round2(h.Load15),
			MemoryUsedBytes: h.MemoryUsed, MemoryTotalBytes: h.MemoryTotal, SwapUsedBytes: h.SwapUsed, SwapTotalBytes: h.SwapTotal,
			DiskUsedBytes: h.DiskUsed, DiskTotalBytes: h.DiskTotal}
	}
	for i, p := range o.Processes {
		v.Processes[i] = systemProcessView{Component: p.Component, Instance: p.Instance, Version: p.Version, Commit: p.Commit,
			StartedAt: p.StartedAt.UTC(), LastSeenAt: p.LastSeenAt.UTC(), Stale: p.Stale, MemoryRSSBytes: p.RSSBytes,
			Goroutines: p.Goroutines}
	}
	for i, t := range o.Database.LargestTables {
		v.Database.LargestTables[i] = systemTableView{Name: t.Name, Bytes: t.Bytes}
	}
	if k := o.Valkey; k != nil {
		v.Valkey = &systemValkeyView{Version: k.Version, UsedMemoryBytes: k.UsedMemoryBytes, MaxMemoryBytes: k.MaxMemoryBytes,
			Keys: k.Keys, ConnectedClients: k.ConnectedClients}
	}
	for i, a := range o.Agents {
		v.Agents[i] = systemAgentView{Version: a.Version, Nodes: a.Nodes}
	}
	return v
}

func (h *handlers) adminSystem(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	o, err := h.System.Overview(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newSystemOverviewView(o))
}

func (h *handlers) adminSystemMetrics(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "24h"
	}
	m, err := h.System.Metrics(r.Context(), p, rng)
	if err != nil {
		return err
	}
	out := systemMetricsView{Range: m.Range.Name, StepSeconds: int(m.Range.Step.Seconds()), From: m.From.UTC(), To: m.To.UTC(),
		Points: make([]systemMetricsPointView, len(m.Points))}
	for i, pt := range m.Points {
		out.Points[i] = systemMetricsPointView{At: pt.At.UTC(), Samples: pt.Samples, CPUPercent: round2(pt.CPUPercent),
			MemoryUsedBytes: pt.MemoryUsedBytes, MemoryTotalBytes: pt.MemoryTotalBytes, Load1m: round2(pt.Load1),
			DiskUsedBytes: pt.DiskUsedBytes, DiskTotalBytes: pt.DiskTotalBytes}
	}
	return writeData(w, r, http.StatusOK, out)
}

// systemAppMetricsView is the application's own metrics from Prometheus
// (AppMetrics in the contract). Figures are rounded by the service.
type systemAppMetricsView struct {
	Prometheus  string                      `json:"prometheus"`
	Range       string                      `json:"range"`
	StepSeconds int                         `json:"step_seconds"`
	From        time.Time                   `json:"from"`
	To          time.Time                   `json:"to"`
	Current     systemAppMetricsCurrentView `json:"current"`
	Points      []systemAppMetricsPointView `json:"points"`
}

//nolint:misspell // "signins" is the contract's spelling
type systemAppMetricsCurrentView struct {
	RequestsPerMinute    *float64 `json:"requests_per_minute"`
	ServerErrorRatio     *float64 `json:"server_error_ratio"`
	LatencyP95Seconds    *float64 `json:"latency_p95_seconds"`
	JobsWaiting          *int64   `json:"jobs_waiting"`
	OldestWaitingSeconds *float64 `json:"oldest_waiting_seconds"`
	AgentsConnected      *int64   `json:"agents_connected"`
	Nodes                *int64   `json:"nodes"`
	SessionsOpen         *int64   `json:"sessions_open"`
	SigninsFailed24h     *int64   `json:"signins_failed_24h"`
	PaymentsFailed24h    *int64   `json:"payments_failed_24h"`
}

//nolint:misspell // "signins" is the contract's spelling
type systemAppMetricsPointView struct {
	At                         time.Time `json:"at"`
	RequestsPerMinute          *float64  `json:"requests_per_minute"`
	ServerErrorsPerMinute      *float64  `json:"server_errors_per_minute"`
	LatencyP95Seconds          *float64  `json:"latency_p95_seconds"`
	LatencyP50Seconds          *float64  `json:"latency_p50_seconds"`
	JobsWaiting                *float64  `json:"jobs_waiting"`
	JobsRunning                *float64  `json:"jobs_running"`
	JobsFailedPerHour          *float64  `json:"jobs_failed_per_hour"`
	OldestWaitingSeconds       *float64  `json:"oldest_waiting_seconds"`
	AgentsConnected            *float64  `json:"agents_connected"`
	AgentCommandsFailedPerHour *float64  `json:"agent_commands_failed_per_hour"`
	SessionsOpen               *float64  `json:"sessions_open"`
	TrafficRxBytesPerSecond    *float64  `json:"traffic_rx_bytes_per_second"`
	TrafficTxBytesPerSecond    *float64  `json:"traffic_tx_bytes_per_second"`
	SigninsSucceededPerHour    *float64  `json:"signins_succeeded_per_hour"`
	SigninsFailedPerHour       *float64  `json:"signins_failed_per_hour"`
	RateLimitedPerMinute       *float64  `json:"rate_limited_per_minute"`
	PaymentsSucceededPerHour   *float64  `json:"payments_succeeded_per_hour"`
	PaymentsFailedPerHour      *float64  `json:"payments_failed_per_hour"`
	NotificationsFailedPerHour *float64  `json:"notifications_failed_per_hour"`
}

func newSystemAppMetricsView(m *sysinfo.AppMetrics) systemAppMetricsView {
	c := m.Current
	v := systemAppMetricsView{Prometheus: string(m.Prometheus), Range: m.Range.Name, StepSeconds: int(m.Range.Step.Seconds()),
		From: m.From.UTC(), To: m.To.UTC(),
		Current: systemAppMetricsCurrentView{RequestsPerMinute: c.RequestsPerMinute, ServerErrorRatio: c.ServerErrorRatio,
			LatencyP95Seconds: c.LatencyP95Seconds, JobsWaiting: c.JobsWaiting, OldestWaitingSeconds: c.OldestWaitingSeconds,
			AgentsConnected: c.AgentsConnected, Nodes: c.Nodes, SessionsOpen: c.SessionsOpen, SigninsFailed24h: c.SigninsFailed24h,
			PaymentsFailed24h: c.PaymentsFailed24h},
		Points: make([]systemAppMetricsPointView, len(m.Points))}
	for i, p := range m.Points {
		v.Points[i] = systemAppMetricsPointView{At: p.At.UTC(), RequestsPerMinute: p.RequestsPerMinute,
			ServerErrorsPerMinute: p.ServerErrorsPerMinute, LatencyP95Seconds: p.LatencyP95Seconds, LatencyP50Seconds: p.LatencyP50Seconds,
			JobsWaiting: p.JobsWaiting, JobsRunning: p.JobsRunning, JobsFailedPerHour: p.JobsFailedPerHour,
			OldestWaitingSeconds: p.OldestWaitingSeconds, AgentsConnected: p.AgentsConnected,
			AgentCommandsFailedPerHour: p.AgentCommandsFailedPerHour, SessionsOpen: p.SessionsOpen,
			TrafficRxBytesPerSecond: p.TrafficRxBytesPerSecond, TrafficTxBytesPerSecond: p.TrafficTxBytesPerSecond,
			SigninsSucceededPerHour: p.SigninsSucceededPerHour, SigninsFailedPerHour: p.SigninsFailedPerHour,
			RateLimitedPerMinute: p.RateLimitedPerMinute, PaymentsSucceededPerHour: p.PaymentsSucceededPerHour,
			PaymentsFailedPerHour: p.PaymentsFailedPerHour, NotificationsFailedPerHour: p.NotificationsFailedPerHour}
	}
	return v
}

func (h *handlers) adminSystemAppMetrics(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "24h"
	}
	m, err := h.System.AppMetrics(r.Context(), p, rng)
	if errors.Is(err, sysinfo.ErrInvalidRange) {
		// The shared mapping names 30d, which this endpoint does not offer.
		return validation("range", "must be 1h, 24h or 7d")
	}
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newSystemAppMetricsView(m))
}
