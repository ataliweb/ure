package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/version"
)

// Server implements a line-delimited JSON-RPC 2.0 MCP server over stdio.
type Server struct {
	eng           *engine.Engine
	allowApproval bool
}

func NewServer(eng *engine.Engine) *Server {
	return &Server{eng: eng}
}

// AllowApproval lets tool calls satisfy require_approval and skip the safety checkpoint. It is off by
// default because the caller is the very agent that approval is meant to hold back; only the operator
// who starts the server can turn it on.
func (s *Server) AllowApproval() { s.allowApproval = true }

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Serve runs the JSON-RPC 2.0 loop reading from in and writing line-delimited responses to out.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}
		if req.JSONRPC != "2.0" {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      orNull(req.ID),
				Error:   &rpcError{Code: -32600, Message: "jsonrpc must be '2.0'"},
			})
			continue
		}

		// Notifications have no ID and receive no response.
		if req.Method == "notifications/initialized" || len(req.ID) == 0 {
			continue
		}

		resp := s.dispatch(ctx, req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) dispatch(ctx context.Context, req rpcRequest) rpcResponse {
	id := orNull(req.ID)
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{
					"name":    "ure",
					"version": version.Version,
				},
			},
		}

	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{}}

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  map[string]any{"tools": listTools()},
		}

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Error:   &rpcError{Code: -32602, Message: "invalid params: " + err.Error()},
			}
		}
		result, err := s.callTool(ctx, params.Name, params.Arguments)
		if err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      id,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
				},
			}
		}
		raw, _ := json.MarshalIndent(result, "", "  ")
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(raw)}},
			},
		}

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) callTool(ctx context.Context, name string, args map[string]any) (any, error) {
	str := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	boolVal := func(k string) bool {
		if v, ok := args[k].(bool); ok {
			return v
		}
		return false
	}
	intVal := func(k string) int {
		if v, ok := args[k].(float64); ok {
			return int(v)
		}
		return 0
	}

	switch name {
	case "ure_status":
		return s.eng.Status(ctx)

	case "ure_resource_list":
		return s.eng.ListResourcesRedacted(ctx)

	case "ure_resource_add":
		var excludes []string
		if rawExcl, ok := args["excludes"].([]any); ok {
			for _, item := range rawExcl {
				if es, ok := item.(string); ok {
					excludes = append(excludes, es)
				}
			}
		}
		if !s.allowApproval {
			// Pointing an existing ID elsewhere, or excluding files from it, would quietly end their protection.
			if _, err := s.eng.Store.GetResource(ctx, str("id")); err == nil {
				return nil, uerr.Policy("resource " + str("id") + " already exists; changing it needs a human decision: run 'ure resource add' yourself, or start the server with 'ure mcp serve --allow-approve'")
			} else if !uerr.IsCode(err, uerr.CodeNotFound) {
				return nil, err
			}
		}
		added, err := s.eng.AddResource(ctx, meta.Resource{
			ID:       str("id"),
			Kind:     str("kind"),
			Path:     str("path"),
			Excludes: excludes,
			DSN:      str("dsn"),
		}, "", "mcp")
		if err != nil {
			return nil, err
		}
		return engine.RedactResource(*added), nil

	case "ure_checkpoint_create":
		tags := map[string]string{}
		if rawTags, ok := args["tags"].(map[string]any); ok {
			for k, v := range rawTags {
				if vs, ok := v.(string); ok {
					tags[k] = vs
				}
			}
		}
		rec, _, err := s.eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{
			Label:     str("label"),
			Tags:      tags,
			ParentID:  str("parent_id"),
			WormHours: intVal("worm_hours"),
			Actor:     "mcp",
		})
		return rec, err

	case "ure_checkpoint_list":
		return s.eng.Checkpoints.List(ctx)

	case "ure_checkpoint_diff":
		target := str("target_id")
		if target == "" {
			target = "working"
		}
		return s.eng.Checkpoints.Diff(ctx, str("base_id"), target)

	case "ure_checkpoint_verify":
		return s.eng.VerifyCheckpoint(ctx, str("checkpoint_id"), str("pub_key_path"))

	case "ure_recovery_plan":
		return s.eng.Recovery.Plan(ctx, str("checkpoint_id"))

	case "ure_recovery_rehearsal":
		return s.eng.Recovery.Rehearse(ctx, recovery.RehearseOptions{
			CheckpointID: str("checkpoint_id"),
			KeepSandbox:  boolVal("keep_sandbox"),
		})

	case "ure_recovery_execute":
		if !s.allowApproval && (boolVal("approve") || boolVal("skip_safety")) {
			return nil, uerr.Policy("approve and skip_safety need a human decision: run 'ure recovery execute' yourself, or start the server with 'ure mcp serve --allow-approve'")
		}
		return s.eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
			CheckpointID: str("checkpoint_id"),
			Approve:      boolVal("approve"),
			SkipSafety:   boolVal("skip_safety"),
			Actor:        "mcp",
		})

	case "ure_audit_verify":
		return s.eng.Audit.VerifyChain(ctx)

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func listTools() []toolDef {
	return []toolDef{
		{
			Name:        "ure_status",
			Description: "Inspect URE workspace status, backends, counts, and health.",
			InputSchema: objSchema(nil, nil),
		},
		{
			Name:        "ure_resource_list",
			Description: "List all explicitly registered protected resources.",
			InputSchema: objSchema(nil, nil),
		},
		{
			Name:        "ure_resource_add",
			Description: "Register a file, directory, sqlite, postgres, or custom resource.",
			InputSchema: objSchema(map[string]any{
				"id":       map[string]any{"type": "string", "description": "Unique resource ID"},
				"kind":     map[string]any{"type": "string", "enum": []string{"file", "directory", "sqlite", "postgres", "custom"}},
				"path":     map[string]any{"type": "string", "description": "Filesystem path"},
				"excludes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"dsn":      map[string]any{"type": "string", "description": "Database DSN for postgres"},
			}, []string{"id", "kind"}),
		},
		{
			Name:        "ure_checkpoint_create",
			Description: "Capture a deduplicated, Merkle-verified checkpoint of registered resources.",
			InputSchema: objSchema(map[string]any{
				"label":      map[string]any{"type": "string"},
				"parent_id":  map[string]any{"type": "string"},
				"worm_hours": map[string]any{"type": "integer"},
				"tags":       map[string]any{"type": "object"},
			}, nil),
		},
		{
			Name:        "ure_checkpoint_list",
			Description: "List all stored checkpoints ordered newest first.",
			InputSchema: objSchema(nil, nil),
		},
		{
			Name:        "ure_checkpoint_diff",
			Description: "Compute structural diff, Shannon entropy delta, and blast-radius score.",
			InputSchema: objSchema(map[string]any{
				"base_id":   map[string]any{"type": "string"},
				"target_id": map[string]any{"type": "string", "description": "Checkpoint ID or 'working'"},
			}, []string{"base_id"}),
		},
		{
			Name:        "ure_checkpoint_verify",
			Description: "Verify Merkle root, optional Ed25519 signature, and every CAS chunk.",
			InputSchema: objSchema(map[string]any{
				"checkpoint_id": map[string]any{"type": "string"},
				"pub_key_path":  map[string]any{"type": "string"},
			}, []string{"checkpoint_id"}),
		},
		{
			Name:        "ure_recovery_plan",
			Description: "Preview non-destructively what restoring a checkpoint would change.",
			InputSchema: objSchema(map[string]any{
				"checkpoint_id": map[string]any{"type": "string"},
			}, []string{"checkpoint_id"}),
		},
		{
			Name:        "ure_recovery_rehearsal",
			Description: "Run an isolated sandbox recovery rehearsal and measure empirical RTO.",
			InputSchema: objSchema(map[string]any{
				"checkpoint_id": map[string]any{"type": "string"},
				"keep_sandbox":  map[string]any{"type": "boolean"},
			}, []string{"checkpoint_id"}),
		},
		{
			Name:        "ure_recovery_execute",
			Description: "Execute crash-safe two-phase WAIJ recovery with automatic safety checkpoint.",
			InputSchema: objSchema(map[string]any{
				"checkpoint_id": map[string]any{"type": "string"},
				"approve":       map[string]any{"type": "boolean", "description": "Refused unless the operator started the server with --allow-approve"},
				"skip_safety":   map[string]any{"type": "boolean", "description": "Refused unless the operator started the server with --allow-approve"},
			}, []string{"checkpoint_id"}),
		},
		{
			Name:        "ure_audit_verify",
			Description: "Cryptographically verify the hash-chained tamper-evident audit ledger.",
			InputSchema: objSchema(nil, nil),
		},
	}
}

func objSchema(props map[string]any, required []string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func orNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("null")
	}
	return raw
}
