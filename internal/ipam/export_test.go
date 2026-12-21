package ipam

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// AllocateFleetLimited is AllocateFleet with the usable offsets narrowed
// to 2..limit+1, so that tests can exhaust the fleet pool cheaply.
func AllocateFleetLimited(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, family int, limit int64) (*DeviceAddress, error) {
	return allocateFleet(ctx, tx, deviceID, family, limit, 0)
}
