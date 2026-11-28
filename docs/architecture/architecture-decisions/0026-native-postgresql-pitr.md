# ADR-0026: Point-in-time recovery with PostgreSQL's own tools

- **Status:** Accepted
- **Date:** 2026-11-28

## Context

Phase 7 left the recovery point at up to 24 hours: the only backups were
daily logical dumps (`scripts/backup.sh`). The target is an RPO of at most
5 minutes ([high-availability.md](../high-availability.md)). That needs
continuous WAL archiving, physical base backups and a restore to any point
in time.

The first choice was pgBackRest with a POSIX repository. It could not be
installed in the build environment: the Alpine and Debian package mirrors
and GitHub release downloads were refused by the network proxy. PostgreSQL
17+ ships what is needed itself:

- WAL archiving (`archive_command`);
- incremental base backups (`pg_basebackup --incremental`, using WAL
  summaries);
- `pg_combinebackup`, `pg_verifybackup` and `pg_archivecleanup`.

## Decision

1. **WAL archiving on the compose PostgreSQL**:
   - `archive_mode=on` (`POSTGRES_ARCHIVE_MODE`) and `archive_timeout`
     (`POSTGRES_ARCHIVE_TIMEOUT`, default 300 s);
   - `archive_command` is `configs/postgres/archive-wal.sh`. It compresses
     with zstd, writes atomically (temporary file, test, fsync, rename), and
     never overwrites a different file. An identical file counts as
     success.
   - The archive is the `pgarchive` volume (`/archive/wal`).
2. **Base backups**: `scripts/pitr-backup.sh full|incremental`.
   - Plain-format `pg_basebackup -X stream` into `/archive/base/<id>`.
   - Incrementals take the newest complete backup as parent
     (`summarize_wal=on`).
   - Each backup is checked with `pg_verifybackup`. A sibling `<id>.json`
     records kind, parent, times, start LSN and size.
   - A backup appears under its final name only when complete: it is
     reserved as `<id>.partial` and renamed with `mv -T`.
3. **Restore**: `scripts/pitr-restore.sh --target-time T | --latest`.
   - It picks the newest chain that finished at least 2 s before the target.
   - It stops the services, archives the newest WAL if PostgreSQL still
     runs, and moves the data directory aside (`pre_pitr_<ts>`).
   - It rebuilds the cluster with `pg_combinebackup`, then replays the
     archive (`restore-wal.sh`) to the target and promotes.
   - Afterwards it resets the recovery settings, runs migrate, starts the
     stack and verifies the audit chain.
4. **Pruning**: `scripts/pitr-prune.sh --keep-full N` removes chains older
   than the N-th newest full backup and their WAL (`pg_archivecleanup`).
5. **Catalogue and alerts**:
   - Every backup (logical ones too) is recorded in `backup_runs`
     (migration 00022). The application role cannot write that table.
   - The worker's `backup_status` task exports `pg_stat_archiver` and the
     newest backup per kind as metrics.
   - The `routevpn-recovery` alert group fires on archive failures, a
     stale archive and a stale backup. It has promtool unit tests.

## Consequences

- **RPO ≤ `archive_timeout` (5 min by default)**, if the archive volume
  survives. In a single-host deployment it does not survive the loss of the
  host: copy `/archive` off the host continuously. That is not automated,
  and listed in [known-limitations.md](../../roadmap/known-limitations.md).
- **Drilled** on the compose stack:
  - a full and incremental chain restored to a time between two writes;
  - bad targets refused with the stack left running;
  - archive failures detected and alerted;
  - pruning;
  - a restore inside the HA topology (Phase 8 report).
- **A restore creates a new timeline**, so take a new full backup
  afterwards. Revocations made after the target time must be re-applied, as
  for logical restores.
- `summarize_wal=on` also makes a promotion wait for the WAL summarizer.
  `scripts/ha-failover.sh` handles that ([ADR-0027](0027-ha-compose-topology.md)).
- No encryption at rest and no off-site copy are provided by these scripts.
  pgBackRest or WAL-G would add both (and parallelism). Moving to one of
  them later only changes the scripts, not the application.

## Alternatives considered

- **pgBackRest** (the first choice): not installable here (see Context).
  It remains the better tool for large clusters and object storage.
- **WAL-G**: the same installation problem, and object storage only.
- **More frequent logical dumps**: cost grows with the database size, and
  the RPO cannot approach minutes.
