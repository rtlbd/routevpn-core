package devices

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Where a device connects from (ADR-0049): every successful
// POST /api/v1/vpn/connect updates the device's last address and, when the
// request carried a location (not through a node), its last country, city
// and rounded point, and adds a device_connections row. The rows and the
// device's last address and location are removed after
// RETENTION_DEVICE_CONNECTIONS_DAYS (internal/retention) and when the
// account is deleted (AccountDeleted). The point is never returned.

// Connect is one successful connect to record.
type Connect struct {
	DeviceID uuid.UUID
	UserID   uuid.UUID
	// Origin is the request's origin (internal/origin).
	Origin origin.Origin
	// RequestedRegion is the normalised region asked for; "" for Auto.
	RequestedRegion string
	// Scope is the answer's scope (provisioning.ScopeSession or
	// ScopeFleet).
	Scope string
	// NodeID is the node that answered.
	NodeID uuid.UUID
}

// RecordConnect records c in tx. The caller holds the device row's lock
// (vpn.Service.ConnectScope), so the device's last values and the history
// stay in step.
func RecordConnect(ctx context.Context, tx pgx.Tx, c Connect) error {
	o := c.Origin
	located := o.HasLocation()
	var lat, lon *float64
	if la, lo, ok := o.RoundedPoint(); ok {
		lat, lon = &la, &lo
	}
	if _, err := tx.Exec(ctx, `
		UPDATE devices SET last_ip = $2::inet, last_via_node = $3,
		       last_country     = CASE WHEN $4 THEN $5 ELSE last_country END,
		       last_city        = CASE WHEN $4 THEN $6 ELSE last_city END,
		       last_lat         = CASE WHEN $4 THEN $7::numeric(4,1) ELSE last_lat END,
		       last_lon         = CASE WHEN $4 THEN $8::numeric(4,1) ELSE last_lon END,
		       last_location_at = CASE WHEN $4 THEN now() ELSE last_location_at END
		WHERE id = $1`,
		c.DeviceID, o.IPArg(), o.ViaNode, located, o.CountryArg(), o.CityArg(), lat, lon); err != nil {
		return fmt.Errorf("devices: record last connect: %w", err)
	}
	var node *uuid.UUID
	if c.NodeID != uuid.Nil {
		node = &c.NodeID
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO device_connections (device_id, user_id, client_ip, via_node, country, city, requested_region, scope,
		                                node_id, region_code)
		VALUES ($1, $2, $3::inet, $4, $5, $6, $7, $8, $9, (SELECT NULLIF(region_code, '') FROM vpn_nodes WHERE id = $9))`,
		c.DeviceID, c.UserID, o.IPArg(), o.ViaNode, o.CountryArg(), o.CityArg(), nullable(c.RequestedRegion), c.Scope,
		node); err != nil {
		return fmt.Errorf("devices: record connect: %w", err)
	}
	return nil
}

// Connection is one recorded connect.
type Connection struct {
	ID              int64
	ConnectedAt     time.Time
	ClientIP        *string
	ViaNode         bool
	Country         *string
	City            *string
	RequestedRegion *string
	RegionCode      *string
	Scope           string
	// NodeID and NodeName: the node that answered (staff only; nil once
	// it is deleted).
	NodeID   *uuid.UUID
	NodeName *string
}

// ConnectionPage selects a page of a device's connects, newest first.
type ConnectionPage struct {
	// BeforeID is the cursor: only rows with id < BeforeID (0: from the
	// newest).
	BeforeID int64
	// Limit is the page size, 1-100.
	Limit int
}

// ErrInvalidPage reports a page outside the allowed bounds.
var ErrInvalidPage = errors.New("devices: invalid page")

// Connections returns a page of the caller's own device's connects and the
// cursor of the next page (0: none). Another user's device is ErrNotFound.
func (s *Service) Connections(ctx context.Context, p *authctx.Principal, deviceID uuid.UUID, page ConnectionPage) ([]Connection, int64, error) {
	var owned bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1 AND user_id = $2)`, deviceID, p.UserID).
		Scan(&owned); err != nil {
		return nil, 0, fmt.Errorf("devices: connections: %w", err)
	}
	if !owned {
		return nil, 0, ErrNotFound
	}
	return listConnections(ctx, s.pool, deviceID, page)
}

// AdminConnections returns a page of a device's connects, with the node
// that answered (devices:read). The device of an account more privileged
// than the actor is not found (ErrNotFound); the actor's own is shown.
func (s *Service) AdminConnections(ctx context.Context, actor *authctx.Principal, deviceID uuid.UUID, page ConnectionPage) ([]Connection, int64, error) {
	if !actor.Has(PermRead) {
		return nil, 0, ErrForbidden
	}
	var owner uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT user_id FROM devices WHERE id = $1`, deviceID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, fmt.Errorf("devices: connections: %w", err)
	}
	// A more privileged owner's history is not found, like an unknown
	// device: the hierarchy of users.Service.CheckRead.
	sees, err := s.seesWhereabouts(ctx, actor, owner)
	if err != nil {
		return nil, 0, err
	}
	if !sees {
		return nil, 0, ErrNotFound
	}
	return listConnections(ctx, s.pool, deviceID, page)
}

func listConnections(ctx context.Context, db database.DBTX, deviceID uuid.UUID, page ConnectionPage) ([]Connection, int64, error) {
	if page.Limit < 1 || page.Limit > 100 || page.BeforeID < 0 {
		return nil, 0, ErrInvalidPage
	}
	rows, err := db.Query(ctx, `
		SELECT c.id, c.connected_at, host(c.client_ip), c.via_node, c.country, c.city, c.requested_region, c.region_code, c.scope,
		       c.node_id, n.name
		FROM device_connections c LEFT JOIN vpn_nodes n ON n.id = c.node_id
		WHERE c.device_id = $1 AND ($2::bigint = 0 OR c.id < $2::bigint)
		ORDER BY c.id DESC LIMIT $3`, deviceID, page.BeforeID, page.Limit+1)
	if err != nil {
		return nil, 0, fmt.Errorf("devices: list connections: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Connection, error) {
		var c Connection
		err := r.Scan(&c.ID, &c.ConnectedAt, &c.ClientIP, &c.ViaNode, &c.Country, &c.City, &c.RequestedRegion, &c.RegionCode,
			&c.Scope, &c.NodeID, &c.NodeName)
		return c, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("devices: list connections: %w", err)
	}
	var next int64
	if len(list) > page.Limit {
		list = list[:page.Limit]
		next = list[len(list)-1].ID
	}
	return list, next, nil
}
