// Package sysinfo is what the Core knows about itself (ADR-0044): the
// server it runs on, every Core process, the database, Valkey, the Agent
// versions of the nodes and the build, for the dashboard's System page.
//
// Three writers keep the tables of migration 00045 current, so the page
// works without Prometheus:
//
//   - every API, worker and node gateway process runs Heartbeat, which
//     upserts its core_processes row every 30 seconds;
//   - the worker's system_sample task (Sampler) reads the host once a minute
//     from /proc, uname, os-release and statfs, and writes core_host and
//     one core_host_samples row (pruned by data_retention);
//   - nothing else: Service only reads, as the application role.
//
// Design: docs/modules/monitoring.md (System page) and ADR-0044.
package sysinfo

import (
	"errors"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// PermRead allows the System page (seeded by migration 00045).
const PermRead authctx.Permission = "system:read"

// Components are the Core processes that report themselves.
const (
	ComponentAPI    = "api"
	ComponentWorker = "worker"
	ComponentNodeGW = "nodegw"
)

const (
	// HeartbeatInterval is how often a process reports itself.
	HeartbeatInterval = 30 * time.Second
	// StaleAfter marks a process that missed several reports.
	StaleAfter = 3 * time.Minute
	// ProcessWindow is how long a process that stopped reporting is still
	// shown.
	ProcessWindow = 24 * time.Hour
	// ProcessRetention is how long the sampler keeps the row of a process
	// that stopped reporting.
	ProcessRetention = 7 * 24 * time.Hour
	// SampleInterval is the pause between the worker's host samples.
	SampleInterval = time.Minute
	// cpuWindow is the time between the two reads of /proc/stat.
	cpuWindow = time.Second
)

var (
	// ErrForbidden: the caller lacks system:read.
	ErrForbidden = errors.New("sysinfo: forbidden")
	// ErrInvalidRange: the metrics range is not one of MetricsRanges.
	ErrInvalidRange = errors.New("sysinfo: invalid metrics range")
)
