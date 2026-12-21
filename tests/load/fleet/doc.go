// Package fleet holds the Phase 3 fleet load test of ADR-0048 (decision
// 41): the real Core code (fleet reconciler, device jobs through the job
// queue, vpn_fleet_health, revocation outbox, the node gateway's revision
// sync with in-process sync Agents) against a real PostgreSQL, at up to
// 65,000 fleet-eligible devices on 20 fleet nodes.
//
// The test is behind the build tag "load" and needs
// ROUTEVPN_TEST_DATABASE_URL (a server where the user may create
// databases; the test creates its own database and drops it at the end):
//
//	go test -tags load -run TestFleetLoad -v -timeout 4h ./tests/load/fleet
//
// See docs/testing/load-testing.md ("Fleet load test") for the settings,
// the full-scale invocation and the recorded results. Never point it at a
// production database server.
package fleet
