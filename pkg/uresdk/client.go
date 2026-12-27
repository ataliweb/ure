package uresdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/saga"
)

// Client is the native Go SDK for Universal Recovery Engine (URE).
// It operates either directly in-process (embedded local engine) or remotely over HTTP REST v1.
type Client struct {
	local      *engine.Engine
	baseURL    string
	token      string
	httpClient *http.Client
}

// InitLocal initializes a new URE workspace and returns an embedded local SDK Client.
func InitLocal(ctx context.Context, opts engine.InitOptions) (*Client, error) {
	eng, err := engine.Init(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Client{local: eng}, nil
}

// OpenLocal opens an existing local URE workspace in-process.
func OpenLocal(ctx context.Context, storageDir string) (*Client, error) {
	eng, err := engine.Open(ctx, storageDir)
	if err != nil {
		return nil, err
	}
	return &Client{local: eng}, nil
}

// NewHTTPClient creates a remote SDK Client targeting `ure serve`. Checkpoints and recoveries may take
// long, so there is no fixed timeout: bound calls with their context.
func NewHTTPClient(baseURL, token string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      token,
		httpClient: &http.Client{},
	}
}

func (c *Client) Close() error {
	if c.local != nil {
		return c.local.Close()
	}
	return nil
}

func (c *Client) Status(ctx context.Context) (*engine.StatusReport, error) {
	if c.local != nil {
		return c.local.Status(ctx)
	}
	var out engine.StatusReport
	if err := c.doJSON(ctx, http.MethodGet, "/v1/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RegisterResource(ctx context.Context, r meta.Resource) (*meta.Resource, error) {
	if c.local != nil {
		return c.local.AddResource(ctx, r, "", "sdk")
	}
	var out meta.Resource
	if err := c.doJSON(ctx, http.MethodPost, "/v1/resources", r, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UnregisterResource(ctx context.Context, id string) error {
	if c.local != nil {
		return c.local.RemoveResource(ctx, id, "", "sdk")
	}
	return c.doJSON(ctx, http.MethodDelete, "/v1/resources/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListResources(ctx context.Context) ([]meta.Resource, error) {
	if c.local != nil {
		return c.local.ListResourcesRedacted(ctx)
	}
	var out []meta.Resource
	if err := c.doJSON(ctx, http.MethodGet, "/v1/resources", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type CheckpointRequest struct {
	Label       string            `json:"label,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	ParentID    string            `json:"parent_id,omitempty"`
	SignKeyPath string            `json:"sign_key_path,omitempty"`
	WormHours   int               `json:"worm_hours,omitempty"`
	ResourceIDs []string          `json:"resource_ids,omitempty"`
}

func (c *Client) CreateCheckpoint(ctx context.Context, req CheckpointRequest) (*meta.CheckpointRecord, error) {
	if c.local != nil {
		rec, _, err := c.local.CreateCheckpoint(ctx, checkpoint.CreateOptions{
			Label:       req.Label,
			Tags:        req.Tags,
			ParentID:    req.ParentID,
			SignKeyPath: req.SignKeyPath,
			WormHours:   req.WormHours,
			ResourceIDs: req.ResourceIDs,
			Actor:       "sdk",
		})
		return rec, err
	}
	var out meta.CheckpointRecord
	if err := c.doJSON(ctx, http.MethodPost, "/v1/checkpoints", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCheckpoint removes a checkpoint. WORM-locked checkpoints and those still in use are refused.
func (c *Client) DeleteCheckpoint(ctx context.Context, id string) error {
	if c.local != nil {
		return c.local.DeleteCheckpoint(ctx, id, "", "sdk")
	}
	return c.doJSON(ctx, http.MethodDelete, "/v1/checkpoints/"+url.PathEscape(id), nil, nil)
}

// PruneCheckpoints applies the retention policy. With dryRun it only reports what would be deleted.
func (c *Client) PruneCheckpoints(ctx context.Context, dryRun bool) (*checkpoint.PruneReport, error) {
	if c.local != nil {
		return c.local.Prune(ctx, dryRun, "", "sdk")
	}
	var out checkpoint.PruneReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/checkpoints/prune", map[string]bool{"dry_run": dryRun}, &out)
	return &out, err
}

// GC deletes chunks that no checkpoint references. With dryRun it only reports them.
func (c *Client) GC(ctx context.Context, dryRun bool) (*checkpoint.GCReport, error) {
	if c.local != nil {
		return c.local.GC(ctx, dryRun, "", "sdk")
	}
	var out checkpoint.GCReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/gc", map[string]bool{"dry_run": dryRun}, &out)
	return &out, err
}

// Doctor reports interrupted recoveries and, with heal, reconciles them. Check Healthy in the report:
// an unhealthy workspace is not an error.
func (c *Client) Doctor(ctx context.Context, heal bool) (*recovery.DoctorReport, error) {
	if c.local != nil {
		return c.local.Doctor(ctx, heal, "", "sdk")
	}
	var out recovery.DoctorReport
	if err := c.doJSON(ctx, http.MethodPost, "/v1/doctor", map[string]bool{"heal": heal}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// History lists recovery operations, newest first.
func (c *Client) History(ctx context.Context, limit int) ([]meta.OperationRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if c.local != nil {
		return c.local.Store.ListOperations(ctx, limit)
	}
	var out []meta.OperationRecord
	err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/history?limit=%d", limit), nil, &out)
	return out, err
}

func (c *Client) GetPolicy(ctx context.Context) (*meta.Policy, error) {
	if c.local != nil {
		return c.local.Policy.Get(ctx)
	}
	var out meta.Policy
	if err := c.doJSON(ctx, http.MethodGet, "/v1/policy", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetPolicy replaces the whole policy; start from GetPolicy to change single fields.
func (c *Client) SetPolicy(ctx context.Context, p meta.Policy) error {
	if c.local != nil {
		return c.local.SetPolicy(ctx, p, "", "sdk")
	}
	return c.doJSON(ctx, http.MethodPut, "/v1/policy", p, nil)
}

// ListAudit lists audit entries, newest first.
func (c *Client) ListAudit(ctx context.Context, limit int) ([]meta.AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	if c.local != nil {
		return c.local.Audit.List(ctx, limit)
	}
	var out []meta.AuditEntry
	err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/audit?limit=%d", limit), nil, &out)
	return out, err
}

func (c *Client) ListCheckpoints(ctx context.Context) ([]meta.CheckpointRecord, error) {
	if c.local != nil {
		return c.local.Checkpoints.List(ctx)
	}
	var out []meta.CheckpointRecord
	if err := c.doJSON(ctx, http.MethodGet, "/v1/checkpoints", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) InspectCheckpoint(ctx context.Context, id string) (*checkpoint.InspectResult, error) {
	if c.local != nil {
		return c.local.Checkpoints.Inspect(ctx, id)
	}
	var out checkpoint.InspectResult
	if err := c.doJSON(ctx, http.MethodGet, "/v1/checkpoints/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Diff(ctx context.Context, baseID, targetID string) (*checkpoint.DiffReport, error) {
	if targetID == "" {
		targetID = "working"
	}
	if c.local != nil {
		return c.local.Checkpoints.Diff(ctx, baseID, targetID)
	}
	var out checkpoint.DiffReport
	if err := c.doJSON(ctx, http.MethodGet, "/v1/checkpoints/"+url.PathEscape(baseID)+"/diff/"+url.PathEscape(targetID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Verify(ctx context.Context, id, pubKeyPath string) (*checkpoint.VerifyReport, error) {
	if c.local != nil {
		return c.local.VerifyCheckpoint(ctx, id, pubKeyPath)
	}
	var out checkpoint.VerifyReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/checkpoints/"+url.PathEscape(id)+"/verify", map[string]string{"pub_key_path": pubKeyPath}, &out)
	return &out, err
}

func (c *Client) PlanRecovery(ctx context.Context, checkpointID string) (*recovery.PlanReport, error) {
	if c.local != nil {
		return c.local.Recovery.Plan(ctx, checkpointID)
	}
	var out recovery.PlanReport
	if err := c.doJSON(ctx, http.MethodPost, "/v1/recovery/plan", map[string]string{"checkpoint_id": checkpointID}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type RecoverRequest struct {
	CheckpointID string         `json:"checkpoint_id"`
	Approve      bool           `json:"approve,omitempty"`
	SkipSafety   bool           `json:"skip_safety,omitempty"`
	HealthChecks []health.Probe `json:"health_checks,omitempty"`
	PubKeyPath   string         `json:"pub_key_path,omitempty"`
}

func (c *Client) Recover(ctx context.Context, req RecoverRequest) (*recovery.ExecuteReport, error) {
	if c.local != nil {
		return c.local.ExecuteRecovery(ctx, recovery.ExecuteOptions{
			CheckpointID: req.CheckpointID,
			Approve:      req.Approve,
			SkipSafety:   req.SkipSafety,
			HealthProbes: req.HealthChecks,
			PubKeyPath:   req.PubKeyPath,
			Actor:        "sdk",
		})
	}
	var out recovery.ExecuteReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/recovery/execute", req, &out)
	return &out, err
}

type RehearseRequest struct {
	CheckpointID string         `json:"checkpoint_id"`
	KeepSandbox  bool           `json:"keep_sandbox,omitempty"`
	HealthChecks []health.Probe `json:"health_checks,omitempty"`
	PubKeyPath   string         `json:"pub_key_path,omitempty"`
}

func (c *Client) Rehearse(ctx context.Context, req RehearseRequest) (*recovery.RehearseReport, error) {
	if c.local != nil {
		return c.local.Recovery.Rehearse(ctx, recovery.RehearseOptions{
			CheckpointID: req.CheckpointID,
			KeepSandbox:  req.KeepSandbox,
			HealthProbes: req.HealthChecks,
			PubKeyPath:   req.PubKeyPath,
		})
	}
	var out recovery.RehearseReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/recovery/rehearsal", req, &out)
	return &out, err
}

func (c *Client) BeginTransaction(ctx context.Context, label, idempotencyKey string) (*meta.TransactionRecord, error) {
	if c.local != nil {
		var tx *meta.TransactionRecord
		err := c.local.WithWriteLock(func() error {
			var terr error
			tx, terr = c.local.Saga.Begin(ctx, label, idempotencyKey, "", "sdk")
			return terr
		})
		return tx, err
	}
	var out meta.TransactionRecord
	if err := c.doJSON(ctx, http.MethodPost, "/v1/transactions", map[string]string{
		"label":           label,
		"idempotency_key": idempotencyKey,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) AddCompensation(ctx context.Context, txID, name, kind, target, method, payload string) (*meta.CompensationRecord, error) {
	if c.local != nil {
		return c.local.AddCompensation(ctx, txID, name, kind, target, method, payload, "", "sdk")
	}
	var out meta.CompensationRecord
	if err := c.doJSON(ctx, http.MethodPost, "/v1/transactions/"+url.PathEscape(txID)+"/compensations", map[string]string{
		"name":    name,
		"kind":    kind,
		"target":  target,
		"method":  method,
		"payload": payload,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CommitTransaction(ctx context.Context, txID string) (*meta.TransactionRecord, error) {
	if c.local != nil {
		return c.local.CommitTransaction(ctx, txID, "", "sdk")
	}
	var out meta.TransactionRecord
	if err := c.doJSON(ctx, http.MethodPost, "/v1/transactions/"+url.PathEscape(txID)+"/commit", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AbortTransaction runs the compensations in reverse order and restores the baseline. The result is also
// returned with an error, and then tells which compensations have run.
func (c *Client) AbortTransaction(ctx context.Context, txID string, approve bool) (*saga.AbortResult, error) {
	if c.local != nil {
		var res *saga.AbortResult
		err := c.local.WithWriteLock(func() error {
			var aerr error
			res, aerr = c.local.Saga.Abort(ctx, txID, approve, "", "sdk")
			return aerr
		})
		return res, err
	}
	var out saga.AbortResult
	err := c.doJSON(ctx, http.MethodPost, "/v1/transactions/"+url.PathEscape(txID)+"/abort", map[string]bool{"approve": approve}, &out)
	return &out, err
}

func (c *Client) ListTransactions(ctx context.Context) ([]meta.TransactionRecord, error) {
	if c.local != nil {
		return c.local.Saga.List(ctx)
	}
	var out []meta.TransactionRecord
	if err := c.doJSON(ctx, http.MethodGet, "/v1/transactions", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) VerifyAudit(ctx context.Context) (*audit.VerifyResult, error) {
	if c.local != nil {
		return c.local.Audit.VerifyChain(ctx)
	}
	var out audit.VerifyResult
	err := c.doJSON(ctx, http.MethodGet, "/v1/audit/verify", nil, &out)
	return &out, err
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const maxResponse = 1 << 30
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(raw) > maxResponse {
		return uerr.IO(fmt.Sprintf("URE HTTP %s %s: response exceeds %d bytes", method, path, maxResponse), nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpError(method, path, resp.StatusCode, raw, out)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// httpError turns an error response into the *Error a local call would have returned. Reports that come
// with an error, such as a rolled back recovery, are decoded into out.
func httpError(method, path string, status int, raw []byte, out any) error {
	var body struct {
		Report json.RawMessage `json:"report"`
		Error  json.RawMessage `json:"error"`
		Desc   string          `json:"failure_desc"`
	}
	var detail struct {
		Code     string `json:"code"`
		Message  string `json:"message"`
		ExitCode int    `json:"exit_code"`
	}
	_ = json.Unmarshal(raw, &body)
	_ = json.Unmarshal(body.Error, &detail)
	if out != nil {
		report := raw
		if len(body.Report) > 0 {
			report = body.Report
		}
		_ = json.Unmarshal(report, out)
	}
	if detail.Message == "" {
		detail.Message = body.Desc
	}
	if detail.Message == "" {
		detail.Message = strings.TrimSpace(string(raw))
		if len(detail.Message) > 500 {
			detail.Message = detail.Message[:500]
		}
	}
	if detail.Code == "" {
		detail.Code, detail.ExitCode = uerr.CodeInternal, uerr.ExitGeneral
		if status == http.StatusUnprocessableEntity {
			detail.Code, detail.ExitCode = uerr.CodeIntegrity, uerr.ExitIntegrity
		}
	}
	if detail.ExitCode == 0 {
		detail.ExitCode = uerr.ExitGeneral
	}
	return uerr.New(detail.Code, detail.ExitCode, fmt.Sprintf("%s (HTTP %d from %s %s)", detail.Message, status, method, path))
}
