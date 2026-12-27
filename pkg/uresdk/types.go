package uresdk

import (
	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/saga"
)

// Names for the types in this package's API. The originals live in internal packages, which other
// modules cannot import.
type (
	InitOptions        = engine.InitOptions
	StatusReport       = engine.StatusReport
	Resource           = meta.Resource
	CheckpointRecord   = meta.CheckpointRecord
	TransactionRecord  = meta.TransactionRecord
	CompensationRecord = meta.CompensationRecord
	InspectResult      = checkpoint.InspectResult
	DiffReport         = checkpoint.DiffReport
	VerifyReport       = checkpoint.VerifyReport
	PlanReport         = recovery.PlanReport
	ExecuteReport      = recovery.ExecuteReport
	RehearseReport     = recovery.RehearseReport
	Probe              = health.Probe
	AuditVerifyResult  = audit.VerifyResult
	AuditEntry         = meta.AuditEntry
	Policy             = meta.Policy
	OperationRecord    = meta.OperationRecord
	AbortResult        = saga.AbortResult
	GCReport           = checkpoint.GCReport
	PruneReport        = checkpoint.PruneReport
	DoctorReport       = recovery.DoctorReport
	// Error is what local calls return and what HTTP errors are translated to; use errors.As.
	Error = uerr.Error
)
