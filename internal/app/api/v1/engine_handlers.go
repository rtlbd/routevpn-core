package v1

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/nodes"
)

// Core-managed VPN engine settings (ADR-0035). The service checks
// nodes:read and nodes:write as well as the route table.

type vpnSettingsView struct {
	Params     []engineParamView `json:"params"`
	Generation int64             `json:"generation"`
	UpdatedAt  time.Time         `json:"updated_at"`
	UpdatedBy  *uuid.UUID        `json:"updated_by"`
}

type vpnEngineStatusView struct {
	NodeID            uuid.UUID         `json:"node_id"`
	NodeName          string            `json:"node_name"`
	EngineID          string            `json:"engine_id"`
	State             engines.State     `json:"state"`
	Managed           bool              `json:"managed"`
	Connected         bool              `json:"connected"`
	KeySource         *string           `json:"key_source"`
	AppliedGeneration int64             `json:"applied_generation"`
	AppliedAt         *time.Time        `json:"applied_at"`
	SyncAttempts      int               `json:"sync_attempts"`
	LastAttemptAt     *time.Time        `json:"last_attempt_at"`
	LastError         *string           `json:"last_error"`
	LivePeers         int               `json:"live_peers"`
	Params            []engineParamView `json:"params"`
}

type vpnSettingsOverviewView struct {
	Settings *vpnSettingsView      `json:"settings"`
	Engines  []vpnEngineStatusView `json:"engines"`
}

type vpnSettingsImpactView struct {
	Params          []engineParamView `json:"params"`
	Unchanged       bool              `json:"unchanged"`
	AffectedEngines int               `json:"affected_engines"`
	AffectedPeers   int               `json:"affected_peers"`
	AffectedUsers   int               `json:"affected_users"`
}

func paramViews(ps []nodes.EngineParam) []engineParamView {
	out := make([]engineParamView, 0, len(ps))
	for _, p := range ps {
		out = append(out, engineParamView{p.Key, p.Value})
	}
	return out
}

func paramInput(in []engineParamView) []nodes.EngineParam {
	out := make([]nodes.EngineParam, 0, len(in))
	for _, p := range in {
		out = append(out, nodes.EngineParam{Key: p.Key, Value: p.Value})
	}
	return out
}

func newVPNSettingsOverviewView(o *engines.Overview) vpnSettingsOverviewView {
	v := vpnSettingsOverviewView{Engines: make([]vpnEngineStatusView, 0, len(o.Engines))}
	if st := o.Settings; st != nil {
		v.Settings = &vpnSettingsView{Params: paramViews(st.Params), Generation: st.Generation, UpdatedAt: st.UpdatedAt, UpdatedBy: st.UpdatedBy}
	}
	for _, e := range o.Engines {
		ev := vpnEngineStatusView{NodeID: e.NodeID, NodeName: e.NodeName, EngineID: e.EngineID, State: e.State,
			Managed: e.Capable, Connected: e.Connected, AppliedGeneration: e.AppliedGeneration, AppliedAt: e.AppliedAt,
			SyncAttempts: e.SyncAttempts, LastAttemptAt: e.LastAttemptAt, LastError: e.LastError, LivePeers: e.LivePeers,
			Params: paramViews(e.ReportedParams)}
		if e.KeySource != "" {
			ks := e.KeySource
			ev.KeySource = &ks
		}
		v.Engines = append(v.Engines, ev)
	}
	return v
}

// maxSettingsParams bounds the request list (the spec's maxItems).
const maxSettingsParams = 32

func (h *handlers) adminGetVPNSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	o, err := h.Engines.Overview(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newVPNSettingsOverviewView(o))
}

func (h *handlers) adminPreviewVPNSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Params []engineParamView `json:"params"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := checkParamList(req.Params); err != nil {
		return err
	}
	imp, err := h.Engines.Preview(r.Context(), p, paramInput(req.Params))
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, vpnSettingsImpactView{Params: paramViews(imp.Params), Unchanged: imp.Unchanged,
		AffectedEngines: imp.Engines, AffectedPeers: imp.Peers, AffectedUsers: imp.Users})
}

func (h *handlers) adminSaveVPNSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Params               []engineParamView `json:"params"`
		BaseGeneration       *int64            `json:"base_generation"`
		ConfirmAffectedPeers *int              `json:"confirm_affected_peers"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := checkParamList(req.Params); err != nil {
		return err
	}
	switch {
	case req.BaseGeneration == nil || *req.BaseGeneration < 0:
		return validation("base_generation", "is required: the generation you edited, 0 when there are no settings yet")
	case req.ConfirmAffectedPeers == nil || *req.ConfirmAffectedPeers < 0:
		return validation("confirm_affected_peers", "is required: the affected_peers count from the preview")
	}
	o, err := h.Engines.Save(r.Context(), p, engines.SaveRequest{Params: paramInput(req.Params),
		BaseGeneration: *req.BaseGeneration, ConfirmAffectedPeers: *req.ConfirmAffectedPeers})
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newVPNSettingsOverviewView(o))
}

func checkParamList(ps []engineParamView) error {
	switch {
	case len(ps) == 0:
		return validation("params", "is required")
	case len(ps) > maxSettingsParams:
		return validation("params", "has too many entries")
	}
	return nil
}
