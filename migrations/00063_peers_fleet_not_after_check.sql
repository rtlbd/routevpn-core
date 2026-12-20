-- Migration 00063: every fleet installation has a not_after (ADR-0048
-- Phase 3, decision 37; security review L3)
--
-- * vpn_peers_fleet_not_after_set: CHECK (scope <> 'fleet' OR not_after IS
--   NOT NULL). A fleet installation is removed by its node at not_after
--   even while the Core is unreachable (the node lease, decision 16); a
--   fleet row without one would stay on the node until a remove reaches
--   it. Every writer sets it (provisioning.insertFleetRows from the
--   subscription's ends_at; renewals only move it), and nothing clears it.
--
-- Added NOT VALID: new writes are checked at once and taking it needs only
-- a brief ACCESS EXCLUSIVE lock without a scan of vpn_peers; 00064
-- validates the existing rows separately with a SHARE UPDATE EXCLUSIVE
-- lock (as 00051/00056 do). The previous release writes not_after on every
-- fleet row and runs against this schema unchanged.

-- +goose Up

ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_fleet_not_after_set CHECK (scope <> 'fleet' OR not_after IS NOT NULL) NOT VALID;

-- +goose Down

ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_fleet_not_after_set;
