# ADR-0044: A System page for the Core server, its processes and versions

- **Status:** Accepted
- **Date:** 2026-12-18
- **Amended by:** [ADR-0047](0047-application-metrics-without-grafana.md) (an Application section from Prometheus; Grafana optional)

## Context

Operators run the Core from their phones. To know whether the control
plane is healthy they had to open Grafana, which needs the optional
`observability` profile, or read logs on the server. The dashboard showed
each node's CPU, memory and Agent version (`vpn_node_heartbeats`), but
nothing about the Core itself: not even which release was running. A
half-finished deployment (an API on the new release and a worker on the old
one), a migration that did not run, or a stopped node gateway could go
unnoticed.

The product owner asked (2026-12-18) for a page in the admin menu, for
admins and superadmins, with the server (OS, CPU, memory, disk, load),
versions, build and commit information, and charts.

## Decision

- **Permission `system:read`** (migration 00045), granted to `superadmin`
  and `admin`, not to `support`. The page sits in the admin area, so the
  session also needs two-factor authentication (TOTP or a passkey session,
  ADR-0043).
- **The Core samples itself; Prometheus is not needed.** A worker periodic
  task (`system_sample`, every minute, under the advisory lock every
  periodic task takes) reads `/proc` (CPU over one second, memory, swap,
  load, boot time), `uname` and `/proc/cpuinfo`, and writes `core_host` and
  one row a minute to `core_host_samples` (kept `SYSTEM_SAMPLES_DAYS`,
  default 30, pruned by retention). In Docker these files show the host's
  figures.
- **Only two read-only things of the host are mounted into the worker:**
  `/etc/os-release` (for the OS name) and an empty named volume, whose
  filesystem statistics give the free space where Docker keeps the volumes
  (the database and the backups). Nothing else of the host is visible.
- **Every process reports itself.** The API, worker and node gateway
  processes upsert a row in `core_processes` every 30 seconds: version,
  commit, build time, start time, memory, goroutines. A row older than 3
  minutes is shown as not reporting; rows unseen for 7 days are deleted.
- **The database and Valkey are asked when the page is read**:
  PostgreSQL's version, size, connections, schema version (current and the
  newest the build knows) and largest tables; Valkey's `INFO` and key
  count. Nothing about them is stored.
- **API:** `GET /api/v1/admin/system` and
  `GET /api/v1/admin/system/metrics?range=1h|24h|7d|30d` (buckets of 1, 5,
  30 and 120 minutes), shaped like the node metrics.
- **Dashboard:** a "System" page (summary with the problems found, figures,
  charts, server, processes, database, Valkey, Agents) and a small panel on
  the admin overview. Every signed-in user sees the dashboard's version in
  the account menu, and a tab that runs an older dashboard than the one
  served (`/version.json`, written at build) offers to reload.

## Consequences

- An administrator can see at a glance which release runs, whether every
  process is on it and reporting, whether migrations are applied, and how
  loaded the server is, from a phone and without Prometheus.
- Staff with `system:read` learn the server's kernel, OS and versions.
  That is information an attacker could use to pick an exploit, so it is
  only for admins and superadmins behind two-factor authentication, and no
  configuration, address, host name of the database or secret is returned.
- The worker gets two read-only mounts. `/etc/os-release` must exist on
  the host; if it does not, the OS name is shown as unknown.
- One sample a minute is about 43 000 rows in 30 days: negligible.
- The figures are those of **one** server: the topologies supported today
  run everything on one host (ADR-0027). If the Core is ever spread over
  several hosts, `core_host` needs a host key (additive).

## Alternatives considered

- **Query Prometheus from the API.** Prometheus is optional and not
  reachable in every deployment; the page would be empty exactly where
  nobody runs Grafana.
- **Mount the host's root filesystem or `/proc` of the host explicitly.**
  More than needed; the container's `/proc` already shows the host's CPU,
  memory and load, and one empty volume is enough for the disk.
- **Each process samples the host.** Three or more copies of the same
  figures; the advisory-locked worker task samples once a minute whatever
  the number of workers.
