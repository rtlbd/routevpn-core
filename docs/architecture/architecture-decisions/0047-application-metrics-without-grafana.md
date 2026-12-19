# ADR-0047: The System page shows the application's metrics from Prometheus, and Grafana is optional

- **Status:** Accepted
- **Date:** 2026-12-19
- **Amends:** [ADR-0044](0044-system-page.md)

## Context

The `observability` profile ran Prometheus, Alertmanager and Grafana.
Prometheus evaluates the alert rules and Alertmanager delivers them; both
are needed. Grafana only draws charts, and on the product owner's host
(1 GiB of memory) it was the largest container: 129 MiB of the 345 MiB the
whole stack used (`docker stats`, 2026-12-19). The operators work from
their phones in the dashboard and do not open Grafana, which is reached
only through an SSH tunnel.

The System page (ADR-0044) shows the server and the processes from the
Core's own samples, but not how the application behaves: request rate,
errors and latency, the job queue, Agent connections and commands, VPN
sessions and traffic, sign-ins, rate limits, payments and notifications.
Those figures exist only as Prometheus metrics. ADR-0044 decided not to
query Prometheus *for that page* because Prometheus is optional; this ADR
keeps that page working without it and adds a section that needs it.

The product owner asked (2026-12-19) for these figures in the admin
dashboard so that Grafana can be left off, and approved a mockup.

## Decision

- **Grafana gets a profile of its own, `grafana`, off by default.** The
  `observability` profile is Prometheus and Alertmanager.
  `COMPOSE_PROFILES=observability,grafana` starts all three; the
  dashboards and provisioning in `configs/grafana/` stay. `make up` and the
  CI deploy remove Grafana's container when the `grafana` profile is not
  selected (a container of a profile that is no longer selected would
  otherwise keep running); its volume, and so its data, stays.
- **The API reads Prometheus**: `GET /api/v1/admin/system/app-metrics`
  `?range=1h|24h|7d` (steps of 1, 5 and 30 minutes; Prometheus keeps
  `PROMETHEUS_RETENTION`, default 15 days). Permission `system:read`, like
  the rest of the page; the admin area needs two-factor authentication.
- **A fixed set of queries.** The API runs PromQL it holds itself, over
  metrics the Core already exports; a caller cannot send a query or a
  label value, so the endpoint does not open Prometheus to the dashboard.
  Gauges every replica reports from the same database value are taken with
  `max` before `sum`, so the figures hold with the HA overlay.
- **Where Prometheus is:** `PROMETHEUS_URL` (API only), set by Compose to
  `http://prometheus:9090` on the `backend` network. Empty: the section
  says it is not configured. Prometheus that does not answer within a few
  seconds: the section says it is not running, and the rest of the page is
  unchanged. Both answers are 200 with every figure `null`.
- **Dashboard:** an "Application" section on the System page (its own tab
  on phones): eight figures, then API, jobs, nodes and Agents, and
  sign-ins and payments charts.

## Consequences

- About 130 MiB less memory on a host that does not select `grafana`, and
  one image fewer to pull.
- Hosts that want Grafana add `grafana` to `COMPOSE_PROFILES` (in
  `/etc/routevpn/deploy.conf` on CI-deployed hosts, otherwise in the env
  file). `GRAFANA_ADMIN_PASSWORD` stays required in the env file, because
  Compose interpolates every service whatever its profile.
- The API now opens connections to Prometheus. Every container on
  `backend` could already read Prometheus's API (threat model T18); a
  compromised Prometheus can make the section show false figures, but
  receives no credential and nothing it can act on. Prometheus's answer is
  bounded in time and size and never logged.
- The section is empty where Prometheus does not run. The server and
  process figures of ADR-0044 still come from the Core itself.
- Anyone who wants a chart not on the page still has Grafana, or
  Prometheus's own UI through an SSH tunnel.

## Alternatives considered

- **Stop Grafana by hand.** Saves the memory until the next `make up` or
  deploy starts it again.
- **Lower Grafana's memory** (fewer plugins, a smaller cache). Saves a
  part; the process stays.
- **Pass PromQL from the dashboard through the API.** Flexible, but turns
  the API into a query proxy for Prometheus, whose metrics name every
  route and node; the fixed queries give the figures the operators need.
- **Count the figures from the database instead.** Request rates,
  latencies and rate-limit decisions are not in the database, and counting
  the rest on every page load would load the database.
