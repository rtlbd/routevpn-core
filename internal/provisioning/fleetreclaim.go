package provisioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/ipam"
)

// Fleet address reclaim (ADR-0048 decision 30, owner decision D2).
//
// A device's fleet address is reclaimed after ipam.FleetReclaimAfter (30
// days) without a handshake on any node, counted from its allocation for
// a device that never had one. The vpn_fleet_address_reclaim task (hourly)
// does it in steps, each in its own short transaction per device, so that
// no installation is re-created in between and an address is never
// released while a node may still accept it:
//
//  1. mark: ipam.RequestFleetReclaim sets reclaim_requested_at (only while
//     the device is still idle) and, in the same transaction, the device's
//     live installations are revoked with reason idle (priority 0). The
//     fleet reconciler installs nothing for a marked device.
//  2. release, on a later run: a device used again since (a handshake) is
//     unmarked (ipam.CancelFleetReclaim) and installed again by the
//     reconciler; otherwise, once none of its installations is live
//     (revoking included), ipam.ReclaimFleetAddresses releases the address
//     into the 24 h quarantine. A profile request or a connect before that
//     unmarks it too (ipam.AllocateFleet).
//  3. revoked devices: ipam.ReleaseFleetAddresses releases the address of a
//     revoked device once its installations are gone.
//
// Each step handles at most fleetReclaimBatch devices per run.

// fleetReclaimBatch bounds the devices of each reclaim step per run.
const fleetReclaimBatch = 1000

// FleetReclaim is what one reclaim run did.
type FleetReclaim struct {
	Marked, Released, Cancelled, RevokedDevices int
	// Revoked counts the installations revoked (reason idle).
	Revoked int64
}

// ReclaimFleetAddresses runs the three reclaim steps once.
func ReclaimFleetAddresses(ctx context.Context, pool *pgxpool.Pool, idle time.Duration) (FleetReclaim, error) {
	var out FleetReclaim
	var errs []error
	idleIDs, err := ipam.IdleFleetAddresses(ctx, pool, idle, fleetReclaimBatch)
	if err != nil {
		return out, err
	}
	for _, id := range idleIDs {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			marked, err := ipam.RequestFleetReclaim(ctx, tx, id, idle)
			if err != nil || !marked {
				return err
			}
			out.Marked++
			n, err := revokeDeviceFleet(ctx, tx, id, RevokeIdle)
			out.Revoked += n
			return err
		})
		errs = append(errs, err)
	}
	marked, err := ipam.ReclaimingFleetAddresses(ctx, pool, fleetReclaimBatch)
	if err != nil {
		return out, errors.Join(append(errs, err)...)
	}
	for _, id := range marked {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			cancelled, err := ipam.CancelFleetReclaim(ctx, tx, id, idle)
			if err != nil {
				return err
			}
			if cancelled {
				out.Cancelled++
				return nil
			}
			n, err := ipam.ReclaimFleetAddresses(ctx, tx, id, idle)
			if errors.Is(err, ipam.ErrFleetAddressInUse) {
				return nil // still being removed: a later run
			}
			out.Released += min(n, 1)
			return err
		})
		errs = append(errs, err)
	}
	revoked, err := ipam.RevokedDeviceFleetAddresses(ctx, pool, fleetReclaimBatch)
	if err != nil {
		return out, errors.Join(append(errs, err)...)
	}
	for _, id := range revoked {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			n, err := ipam.ReleaseFleetAddresses(ctx, tx, id)
			if errors.Is(err, ipam.ErrFleetAddressInUse) || errors.Is(err, ipam.ErrDeviceNotRevoked) {
				return nil
			}
			out.RevokedDevices += min(n, 1)
			return err
		})
		errs = append(errs, err)
	}
	return out, errors.Join(errs...)
}

// revokeDeviceFleet revokes every provisioning or active fleet
// installation of the device with reason, in tx.
func revokeDeviceFleet(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, reason string) (int64, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM vpn_peers WHERE device_id = $1 AND scope = 'fleet' AND status IN ('provisioning', 'active')
		ORDER BY id`, deviceID)
	if err != nil {
		return 0, fmt.Errorf("provisioning: read fleet installations: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("provisioning: read fleet installations: %w", err)
	}
	return revokeFleetRows(ctx, tx, ids, repeat(reason, len(ids)))
}

// reclaimAddresses is one vpn_fleet_address_reclaim run.
func (p *Provisioner) reclaimAddresses(ctx context.Context) error {
	out, err := ReclaimFleetAddresses(ctx, p.pool, ipam.FleetReclaimAfter)
	p.fleet.reclaimed.WithLabelValues("marked").Add(float64(out.Marked))
	p.fleet.reclaimed.WithLabelValues("released").Add(float64(out.Released))
	p.fleet.reclaimed.WithLabelValues("cancelled").Add(float64(out.Cancelled))
	p.fleet.reclaimed.WithLabelValues("revoked_device").Add(float64(out.RevokedDevices))
	p.fleet.changes.WithLabelValues("revoked").Add(float64(out.Revoked))
	if out.Marked+out.Released+out.Cancelled+out.RevokedDevices > 0 {
		p.log.InfoContext(ctx, "fleet addresses reclaimed", slog.Int("marked", out.Marked), slog.Int("released", out.Released),
			slog.Int("cancelled", out.Cancelled), slog.Int("revoked_devices", out.RevokedDevices), slog.Int64("installations_revoked", out.Revoked))
	}
	return err
}
