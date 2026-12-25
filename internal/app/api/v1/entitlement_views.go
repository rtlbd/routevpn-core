package v1

import (
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

type priceView struct {
	Currency    string `json:"currency"`
	AmountMinor int64  `json:"amount_minor"`
}

func priceViews(ps []plans.Price) []priceView {
	out := make([]priceView, len(ps))
	for i, p := range ps {
		out[i] = priceView{Currency: p.Currency, AmountMinor: p.AmountMinor}
	}
	return out
}

func regions(r []string) []string {
	if r == nil {
		return []string{}
	}
	return r
}

// catalogueView is a plan as shown to customers.
type catalogueView struct {
	ID                  uuid.UUID   `json:"id"`
	Code                string      `json:"code"`
	Name                string      `json:"name"`
	Description         string      `json:"description"`
	DurationDays        int         `json:"duration_days"`
	DeviceLimit         int         `json:"device_limit"`
	BandwidthLimitBytes *int64      `json:"bandwidth_limit_bytes"`
	Tier                string      `json:"tier"`
	AllowedRegions      []string    `json:"allowed_regions"`
	Prices              []priceView `json:"prices"`
}

func newCatalogueView(p *plans.Plan) catalogueView {
	return catalogueView{ID: p.ID, Code: p.Code, Name: p.Name, Description: p.Description, DurationDays: p.DurationDays,
		DeviceLimit: p.DeviceLimit, BandwidthLimitBytes: p.BandwidthLimitBytes, Tier: p.Tier,
		AllowedRegions: regions(p.AllowedRegions), Prices: priceViews(p.Prices)}
}

type resellerPriceView struct {
	Currency       string `json:"currency"`
	WholesaleMinor int64  `json:"wholesale_minor"`
	RetailMinor    *int64 `json:"retail_minor"`
}

func resellerPriceViews(ps []plans.ResellerPrice) []resellerPriceView {
	out := make([]resellerPriceView, len(ps))
	for i, p := range ps {
		out[i] = resellerPriceView{Currency: p.Currency, WholesaleMinor: p.WholesaleMinor, RetailMinor: p.RetailMinor}
	}
	return out
}

// planView is a plan as shown to administrators.
type planView struct {
	catalogueView
	// ResellerPrices are the defaults every reseller pays (00027).
	ResellerPrices []resellerPriceView `json:"reseller_prices"`
	Status         plans.Status        `json:"status"`
	Public         bool                `json:"public"`
	SortOrder      int                 `json:"sort_order"`
	ArchivedAt     *time.Time          `json:"archived_at"`
	CreatedAt      time.Time           `json:"created_at"`
	UpdatedAt      time.Time           `json:"updated_at"`
}

func newPlanView(p *plans.Plan) planView {
	return planView{catalogueView: newCatalogueView(p), ResellerPrices: resellerPriceViews(p.ResellerPrices), Status: p.Status, Public: p.Public, SortOrder: p.SortOrder,
		ArchivedAt: utcPtr(p.ArchivedAt), CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC()}
}

type planRefView struct {
	ID   uuid.UUID `json:"id"`
	Code string    `json:"code"`
	Name string    `json:"name"`
}

// subscriptionView is a subscription as shown to its owner. Internal fields
// (who granted it, the suspension reason) are only in the admin view.
type subscriptionView struct {
	ID                  uuid.UUID            `json:"id"`
	Status              subscriptions.Status `json:"status"`
	Plan                planRefView          `json:"plan"`
	DurationDays        int                  `json:"duration_days"`
	DeviceLimit         int                  `json:"device_limit"`
	BandwidthLimitBytes *int64               `json:"bandwidth_limit_bytes"`
	Tier                string               `json:"tier"`
	AllowedRegions      []string             `json:"allowed_regions"`
	StartsAt            time.Time            `json:"starts_at"`
	EndsAt              time.Time            `json:"ends_at"`
	CancelAtPeriodEnd   bool                 `json:"cancel_at_period_end"`
	SuspendedAt         *time.Time           `json:"suspended_at"`
	EndedAt             *time.Time           `json:"ended_at"`
	EndReason           *string              `json:"end_reason"`
	CreatedAt           time.Time            `json:"created_at"`
}

func newSubscriptionView(s *subscriptions.Subscription) subscriptionView {
	return subscriptionView{ID: s.ID, Status: s.Status, Plan: planRefView{ID: s.PlanID, Code: s.PlanCode, Name: s.PlanName},
		DurationDays: s.DurationDays, DeviceLimit: s.DeviceLimit, BandwidthLimitBytes: s.BandwidthLimitBytes, Tier: s.Tier,
		AllowedRegions: regions(s.AllowedRegions), StartsAt: s.StartsAt.UTC(), EndsAt: s.EndsAt.UTC(),
		CancelAtPeriodEnd: s.CancelAtPeriodEnd, SuspendedAt: utcPtr(s.SuspendedAt), EndedAt: utcPtr(s.EndedAt),
		EndReason: s.EndReason, CreatedAt: s.CreatedAt.UTC()}
}

// currentSubscriptionView adds device usage to the owner's current
// subscription.
type currentSubscriptionView struct {
	subscriptionView
	DevicesUsed int `json:"devices_used"`
}

type adminSubscriptionView struct {
	subscriptionView
	UserID        uuid.UUID  `json:"user_id"`
	Source        string     `json:"source"`
	SuspendReason *string    `json:"suspend_reason"`
	GrantedBy     *uuid.UUID `json:"granted_by"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func newAdminSubscriptionView(s *subscriptions.Subscription) adminSubscriptionView {
	return adminSubscriptionView{subscriptionView: newSubscriptionView(s), UserID: s.UserID, Source: s.Source,
		SuspendReason: s.SuspendReason, GrantedBy: s.GrantedBy, UpdatedAt: s.UpdatedAt.UTC()}
}

type historyView struct {
	ID           int64                 `json:"id"`
	Event        string                `json:"event"`
	FromStatus   *subscriptions.Status `json:"from_status"`
	ToStatus     subscriptions.Status  `json:"to_status"`
	EndsAtBefore *time.Time            `json:"ends_at_before"`
	EndsAtAfter  time.Time             `json:"ends_at_after"`
	ActorType    string                `json:"actor_type"`
	ActorID      *uuid.UUID            `json:"actor_id"`
	Reason       *string               `json:"reason"`
	OccurredAt   time.Time             `json:"occurred_at"`
}

func newHistoryViews(h []subscriptions.HistoryEntry) []historyView {
	out := make([]historyView, len(h))
	for i, e := range h {
		out[i] = historyView{ID: e.ID, Event: e.Event, FromStatus: e.FromStatus, ToStatus: e.ToStatus,
			EndsAtBefore: utcPtr(e.EndsAtBefore), EndsAtAfter: e.EndsAtAfter.UTC(), ActorType: e.ActorType,
			ActorID: e.ActorID, Reason: e.Reason, OccurredAt: e.OccurredAt.UTC()}
	}
	return out
}

// deviceView is a device as shown to its owner.
type deviceView struct {
	ID           uuid.UUID        `json:"id"`
	Name         string           `json:"name"`
	Platform     devices.Platform `json:"platform"`
	AppVersion   *string          `json:"app_version"`
	Status       devices.Status   `json:"status"`
	PublicKey    *string          `json:"public_key"`
	KeyID        *uuid.UUID       `json:"key_id"`
	KeyCreatedAt *time.Time       `json:"key_created_at"`
	// PrivateKeyStored: the Core holds the key's private key, so the
	// complete configuration can be shown again (ADR-0034).
	PrivateKeyStored bool       `json:"private_key_stored"`
	LastSeenAt       *time.Time `json:"last_seen_at"`
	// The last connect's address and location, as reported by Cloudflare
	// (ADR-0049). The last point is never shown.
	LastIP         *string    `json:"last_ip"`
	LastViaNode    *bool      `json:"last_via_node"`
	LastCountry    *string    `json:"last_country"`
	LastCity       *string    `json:"last_city"`
	LastLocationAt *time.Time `json:"last_location_at"`
	// Where the latest VPN connection came from, as its node reported it
	// (ADR-0058).
	VPNIP         *string    `json:"vpn_ip"`
	VPNCountry    *string    `json:"vpn_country"`
	VPNSeenAt     *time.Time `json:"vpn_seen_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
	RevokedReason *string    `json:"revoked_reason"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func newDeviceView(d *devices.Device) deviceView {
	var pk *string
	if d.PublicKey != nil {
		s := devices.EncodePublicKey(d.PublicKey)
		pk = &s
	}
	return deviceView{ID: d.ID, Name: d.Name, Platform: d.Platform, AppVersion: d.AppVersion, Status: d.Status,
		PublicKey: pk, KeyID: d.KeyID, KeyCreatedAt: utcPtr(d.KeyCreatedAt), PrivateKeyStored: d.PrivateKeyStored,
		LastSeenAt: utcPtr(d.LastSeenAt), LastIP: d.LastIP, LastViaNode: d.LastViaNode, LastCountry: d.LastCountry,
		LastCity: d.LastCity, LastLocationAt: utcPtr(d.LastLocationAt),
		VPNIP: d.VPNIP, VPNCountry: d.VPNCountry, VPNSeenAt: utcPtr(d.VPNSeenAt),
		RevokedAt: utcPtr(d.RevokedAt), RevokedReason: d.RevokedReason, CreatedAt: d.CreatedAt.UTC(), UpdatedAt: d.UpdatedAt.UTC()}
}

// deviceConfigView is a device's complete configuration file. It contains
// the device's private key: never log it.
type deviceConfigView struct {
	DeviceID     uuid.UUID `json:"device_id"`
	ConnectionID uuid.UUID `json:"connection_id"`
	Text         string    `json:"text"`
}

type adminDeviceView struct {
	deviceView
	UserID    uuid.UUID  `json:"user_id"`
	RevokedBy *uuid.UUID `json:"revoked_by"`
}

func newAdminDeviceView(d *devices.Device) adminDeviceView {
	return adminDeviceView{deviceView: newDeviceView(d), UserID: d.UserID, RevokedBy: d.RevokedBy}
}

// deviceConnectionView is one of the owner's device's connects
// (ADR-0049).
type deviceConnectionView struct {
	ID              int64     `json:"id"`
	ConnectedAt     time.Time `json:"connected_at"`
	ClientIP        *string   `json:"client_ip"`
	ViaNode         bool      `json:"via_node"`
	Country         *string   `json:"country"`
	City            *string   `json:"city"`
	RequestedRegion *string   `json:"requested_region"`
	RegionCode      *string   `json:"region_code"`
	Scope           string    `json:"scope"`
}

func newDeviceConnectionView(c devices.Connection) deviceConnectionView {
	return deviceConnectionView{ID: c.ID, ConnectedAt: c.ConnectedAt.UTC(), ClientIP: c.ClientIP, ViaNode: c.ViaNode,
		Country: c.Country, City: c.City, RequestedRegion: c.RequestedRegion, RegionCode: c.RegionCode, Scope: c.Scope}
}

// adminDeviceConnectionView adds the node that answered, for staff.
type adminDeviceConnectionView struct {
	deviceConnectionView
	NodeID   *uuid.UUID `json:"node_id"`
	NodeName *string    `json:"node_name"`
}
