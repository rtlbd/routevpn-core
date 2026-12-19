package v1

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
)

// Backups and restores managed from the dashboard (ADR-0042). The service
// checks backups:read, backups:manage and backups:restore as well as the
// route table. Nothing here runs a command: operations are queued for the
// backup runner on the database host.

type backupDestinationView struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	Provider    string     `json:"provider"`
	Endpoint    string     `json:"endpoint"`
	Bucket      string     `json:"bucket"`
	Prefix      string     `json:"prefix"`
	Region      string     `json:"region"`
	AccessKeyID string     `json:"access_key_id"`
	Enabled     bool       `json:"enabled"`
	Version     int        `json:"version"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastCopyAt  *time.Time `json:"last_copy_at"`
	LastWALAt   *time.Time `json:"last_wal_copy_at"`
}

func newBackupDestinationView(d *backups.Destination) backupDestinationView {
	return backupDestinationView{ID: d.ID, Name: d.Name, Provider: d.Provider, Endpoint: d.Endpoint, Bucket: d.Bucket,
		Prefix: d.Prefix, Region: d.Region, AccessKeyID: d.AccessKeyID, Enabled: d.Enabled, Version: d.Version,
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, LastCopyAt: d.LastCopy, LastWALAt: d.LastWALCopy}
}

type backupSettingsView struct {
	LogicalKeepDays   int        `json:"logical_keep_days"`
	PITRKeepFull      int        `json:"pitr_keep_full"`
	FullWeekday       int        `json:"full_weekday"`
	PITRTime          string     `json:"pitr_time"`
	PruneTime         string     `json:"prune_time"`
	LogicalTime       string     `json:"logical_time"`
	OffsiteTime       string     `json:"offsite_time"`
	OffsiteWALMinutes int        `json:"offsite_wal_minutes"`
	Version           int        `json:"version"`
	UpdatedAt         time.Time  `json:"updated_at"`
	UpdatedBy         *uuid.UUID `json:"updated_by"`
}

func newBackupSettingsView(s *backups.Settings) backupSettingsView {
	return backupSettingsView{LogicalKeepDays: s.LogicalKeepDays, PITRKeepFull: s.PITRKeepFull, FullWeekday: s.FullWeekday,
		PITRTime: s.PITRTime, PruneTime: s.PruneTime, LogicalTime: s.LogicalTime, OffsiteTime: s.OffsiteTime,
		OffsiteWALMinutes: s.OffsiteWALMinutes, Version: s.Version, UpdatedAt: s.UpdatedAt, UpdatedBy: s.UpdatedBy}
}

type backupParamsView struct {
	DestinationID *uuid.UUID `json:"destination_id,omitempty"`
	Source        string     `json:"source,omitempty"`
	Dump          string     `json:"dump,omitempty"`
	Target        string     `json:"target,omitempty"`
	TargetTime    *time.Time `json:"target_time,omitempty"`
	PreBackup     bool       `json:"pre_backup,omitempty"`
}

type backupOperationView struct {
	ID               uuid.UUID        `json:"id"`
	Kind             string           `json:"kind"`
	Params           backupParamsView `json:"params"`
	Status           string           `json:"status"`
	Step             *string          `json:"step"`
	LogTail          *string          `json:"log_tail"`
	Result           json.RawMessage  `json:"result"`
	Error            *string          `json:"error"`
	Reason           *string          `json:"reason"`
	RequestedBy      *uuid.UUID       `json:"requested_by"`
	RequestedByEmail *string          `json:"requested_by_email"`
	CreatedAt        time.Time        `json:"created_at"`
	StartedAt        *time.Time       `json:"started_at"`
	FinishedAt       *time.Time       `json:"finished_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

func newBackupOperationView(o *backups.Operation) backupOperationView {
	v := backupOperationView{ID: o.ID, Kind: o.Kind, Status: o.Status, Step: o.Step, LogTail: o.LogTail, Result: o.Result,
		Error: o.Error, Reason: o.Reason, RequestedBy: o.RequestedBy, RequestedByEmail: o.RequestedByEmail,
		CreatedAt: o.CreatedAt, StartedAt: o.StartedAt, FinishedAt: o.FinishedAt, UpdatedAt: o.UpdatedAt,
		Params: backupParamsView{DestinationID: o.Params.DestinationID, Source: o.Params.Source, Dump: o.Params.Dump,
			Target: o.Params.Target, TargetTime: o.Params.TargetTime, PreBackup: o.Params.PreBackup}}
	if len(v.Result) == 0 {
		v.Result = json.RawMessage("null")
	}
	return v
}

func newBackupOperationViews(list []backups.Operation) []backupOperationView {
	out := make([]backupOperationView, 0, len(list))
	for i := range list {
		out = append(out, newBackupOperationView(&list[i]))
	}
	return out
}

type backupRunnerView struct {
	Online          bool              `json:"online"`
	HeartbeatAt     time.Time         `json:"heartbeat_at"`
	StartedAt       time.Time         `json:"started_at"`
	Hostname        string            `json:"hostname"`
	Version         string            `json:"version"`
	AgeRecipient    *string           `json:"age_recipient"`
	SettingsVersion *int              `json:"settings_version"`
	SettingsError   *string           `json:"settings_error"`
	Inventory       backups.Inventory `json:"inventory"`
}

type backupArchiveView struct {
	Archiving     bool                  `json:"archiving"`
	LastArchiveAt *time.Time            `json:"last_archive_at"`
	LastFailureAt *time.Time            `json:"last_failure_at"`
	Failures      int64                 `json:"failures"`
	LastBackupAt  map[string]*time.Time `json:"last_backup_at"`
}

type backupOverviewView struct {
	Database     string                  `json:"database"`
	Archive      backupArchiveView       `json:"archive"`
	Runner       *backupRunnerView       `json:"runner"`
	Settings     backupSettingsView      `json:"settings"`
	Destinations []backupDestinationView `json:"destinations"`
	Active       *backupOperationView    `json:"active"`
	Recent       []backupOperationView   `json:"recent"`
	LastVerified *backupOperationView    `json:"last_verified"`
}

// fieldError is a validation error of one request field.
func fieldError(field, reason string) error {
	return httpx.ErrValidation(httpx.FieldError{Field: field, Reason: reason})
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func newBackupOverviewView(o *backups.Overview) backupOverviewView {
	v := backupOverviewView{Database: o.Database, Settings: newBackupSettingsView(&o.Settings),
		Destinations: make([]backupDestinationView, 0, len(o.Destinations)), Recent: newBackupOperationViews(o.Recent),
		Archive: backupArchiveView{Archiving: o.Archive.Archiving, LastArchiveAt: optionalTime(o.Archive.LastArchive),
			LastFailureAt: optionalTime(o.Archive.LastFailure), Failures: o.Archive.Failures,
			LastBackupAt: make(map[string]*time.Time, len(backups.Kinds))}}
	for _, k := range backups.Kinds {
		v.Archive.LastBackupAt[k] = optionalTime(o.Archive.LastBackup[k])
	}
	for i := range o.Destinations {
		v.Destinations = append(v.Destinations, newBackupDestinationView(&o.Destinations[i]))
	}
	if r := o.Runner; r != nil {
		v.Runner = &backupRunnerView{Online: r.Online, HeartbeatAt: r.HeartbeatAt, StartedAt: r.StartedAt, Hostname: r.Hostname,
			Version: r.Version, AgeRecipient: r.AgeRecipient, SettingsVersion: r.SettingsVersion, SettingsError: r.SettingsError,
			Inventory: r.Inventory}
	}
	if o.Active != nil {
		a := newBackupOperationView(o.Active)
		v.Active = &a
	}
	if o.LastVerified != nil {
		lv := newBackupOperationView(o.LastVerified)
		v.LastVerified = &lv
	}
	return v
}

func (h *handlers) adminBackupOverview(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	o, err := h.Backups.Overview(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBackupOverviewView(o))
}

func (h *handlers) adminListBackupOperations(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	before, limit := beforeID(r, &fc), listLimit(r, backups.MaxListed, &fc)
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.Backups.ListOperations(r.Context(), p, before, limit)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBackupOperationViews(list))
}

func (h *handlers) adminGetBackupOperation(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "operationID", "operation ID")
	if err != nil {
		return err
	}
	o, err := h.Backups.GetOperation(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBackupOperationView(o))
}

func (h *handlers) adminStartBackupOperation(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Kind          string     `json:"kind"`
		DestinationID *uuid.UUID `json:"destination_id"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	o, err := h.Backups.StartOperation(r.Context(), p, req.Kind, req.DestinationID)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, newBackupOperationView(o))
}

func (h *handlers) adminCancelBackupOperation(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "operationID", "operation ID")
	if err != nil {
		return err
	}
	o, err := h.Backups.CancelOperation(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBackupOperationView(o))
}

func (h *handlers) adminStartRestore(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Method          string     `json:"method"`
		Source          string     `json:"source"`
		DestinationID   *uuid.UUID `json:"destination_id"`
		Dump            string     `json:"dump"`
		Target          string     `json:"target"`
		TargetTime      *time.Time `json:"target_time"`
		Reason          string     `json:"reason"`
		ConfirmDatabase string     `json:"confirm_database"`
		Password        string     `json:"password"`
		Code            string     `json:"code"`
		AgeIdentity     string     `json:"age_identity"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("password", req.Password, maxPasswordBytes)
	fc.required("code", req.Code, maxCodeLength)
	fc.required("confirm_database", req.ConfirmDatabase, 63)
	if err := fc.err(); err != nil {
		return err
	}
	o, err := h.Backups.StartRestore(r.Context(), p, backups.RestoreRequest{Method: req.Method, Source: req.Source,
		DestinationID: req.DestinationID, Dump: req.Dump, Target: req.Target, TargetTime: req.TargetTime, Reason: req.Reason,
		ConfirmDatabase: req.ConfirmDatabase, Password: req.Password, Code: req.Code, AgeIdentity: req.AgeIdentity})
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, newBackupOperationView(o))
}

func (h *handlers) adminStartVerify(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Source        string     `json:"source"`
		DestinationID *uuid.UUID `json:"destination_id"`
		Dump          string     `json:"dump"`
		Password      string     `json:"password"`
		Code          string     `json:"code"`
		AgeIdentity   string     `json:"age_identity"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("password", req.Password, maxPasswordBytes)
	fc.required("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	o, err := h.Backups.StartVerify(r.Context(), p, backups.VerifyRequest{Source: req.Source, DestinationID: req.DestinationID,
		Dump: req.Dump, Password: req.Password, Code: req.Code, AgeIdentity: req.AgeIdentity})
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, newBackupOperationView(o))
}

type backupDestinationRequest struct {
	Name            string  `json:"name"`
	Provider        string  `json:"provider"`
	Endpoint        string  `json:"endpoint"`
	Bucket          string  `json:"bucket"`
	Prefix          string  `json:"prefix"`
	Region          string  `json:"region"`
	AccessKeyID     string  `json:"access_key_id"`
	SecretAccessKey *string `json:"secret_access_key"`
	Enabled         *bool   `json:"enabled"`
	BaseVersion     *int    `json:"base_version"`
}

func (req *backupDestinationRequest) input() backups.DestinationInput {
	enabled := req.Enabled == nil || *req.Enabled
	return backups.DestinationInput{Name: req.Name, Provider: req.Provider, Endpoint: req.Endpoint, Bucket: req.Bucket,
		Prefix: req.Prefix, Region: req.Region, AccessKeyID: req.AccessKeyID, SecretAccessKey: req.SecretAccessKey, Enabled: enabled}
}

func (h *handlers) adminCreateBackupDestination(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req backupDestinationRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.BaseVersion != nil {
		return fieldError("base_version", "not used when creating")
	}
	d, err := h.Backups.CreateDestination(r.Context(), p, req.input())
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newBackupDestinationView(d))
}

func (h *handlers) adminUpdateBackupDestination(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "destinationID", "destination ID")
	if err != nil {
		return err
	}
	var req backupDestinationRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.BaseVersion == nil {
		return fieldError("base_version", "required")
	}
	d, err := h.Backups.UpdateDestination(r.Context(), p, id, *req.BaseVersion, req.input())
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBackupDestinationView(d))
}

func (h *handlers) adminDeleteBackupDestination(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "destinationID", "destination ID")
	if err != nil {
		return err
	}
	if err := h.Backups.DeleteDestination(r.Context(), p, id); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) adminSaveBackupSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		LogicalKeepDays   int    `json:"logical_keep_days"`
		PITRKeepFull      int    `json:"pitr_keep_full"`
		FullWeekday       int    `json:"full_weekday"`
		PITRTime          string `json:"pitr_time"`
		PruneTime         string `json:"prune_time"`
		LogicalTime       string `json:"logical_time"`
		OffsiteTime       string `json:"offsite_time"`
		OffsiteWALMinutes int    `json:"offsite_wal_minutes"`
		BaseVersion       *int   `json:"base_version"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.BaseVersion == nil {
		return fieldError("base_version", "required")
	}
	s, err := h.Backups.SaveSettings(r.Context(), p, *req.BaseVersion, backups.Settings{LogicalKeepDays: req.LogicalKeepDays,
		PITRKeepFull: req.PITRKeepFull, FullWeekday: req.FullWeekday, PITRTime: req.PITRTime, PruneTime: req.PruneTime,
		LogicalTime: req.LogicalTime, OffsiteTime: req.OffsiteTime, OffsiteWALMinutes: req.OffsiteWALMinutes})
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newBackupSettingsView(s))
}
