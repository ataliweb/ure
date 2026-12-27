package uresdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/engine"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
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

// NewHTTPClient creates a remote SDK Client targeting `ure serve`.
func NewHTTPClient(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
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
	return c.doJSON(ctx, http.MethodDelete, "/v1/resources/"+id, nil, nil)
}

func (c *Client) ListResources(ctx context.Context) ([]meta.Resource, error) {
	if c.local != nil {
		return c.local.Store.ListResources(ctx)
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
	if err := c.doJSON(ctx, http.MethodGet, "/v1/checkpoints/"+id, nil, &out); err != nil {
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
	if err := c.doJSON(ctx, http.MethodGet, "/v1/checkpoints/"+baseID+"/diff/"+targetID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Verify(ctx context.Context, id, pubKeyPath string) (*checkpoint.VerifyReport, error) {
	if c.local != nil {
		return c.local.VerifyCheckpoint(ctx, id, pubKeyPath)
	}
	var out checkpoint.VerifyReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/checkpoints/"+id+"/verify", map[string]string{"pub_key_path": pubKeyPath}, &out)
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

func (c *Client) Rehearse(ctx context.Context, checkpointID string, keepSandbox bool, probes []health.Probe) (*recovery.RehearseReport, error) {
	if c.local != nil {
		return c.local.Recovery.Rehearse(ctx, recovery.RehearseOptions{
			CheckpointID: checkpointID,
			KeepSandbox:  keepSandbox,
			HealthProbes: probes,
		})
	}
	var out recovery.RehearseReport
	err := c.doJSON(ctx, http.MethodPost, "/v1/recovery/rehearsal", map[string]any{
		"checkpoint_id": checkpointID,
		"keep_sandbox":  keepSandbox,
		"health_checks": probes,
	}, &out)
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
		return c.local.Saga.AddCompensation(ctx, txID, name, kind, target, method, payload)
	}
	var out meta.CompensationRecord
	if err := c.doJSON(ctx, http.MethodPost, "/v1/transactions/"+txID+"/compensations", map[string]string{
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
		return c.local.Saga.Commit(ctx, txID, "", "sdk")
	}
	var out meta.TransactionRecord
	if err := c.doJSON(ctx, http.MethodPost, "/v1/transactions/"+txID+"/commit", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) AbortTransaction(ctx context.Context, txID string, approve bool) error {
	if c.local != nil {
		return c.local.WithWriteLock(func() error {
			_, err := c.local.Saga.Abort(ctx, txID, approve, "", "sdk")
			return err
		})
	}
	return c.doJSON(ctx, http.MethodPost, "/v1/transactions/"+txID+"/abort", map[string]bool{"approve": approve}, nil)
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
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("URE HTTP %s %s returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(respBytes) > 0 {
		return json.Unmarshal(respBytes, out)
	}
	return nil
}
