package policy

import (
	"context"
	"fmt"
	"time"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

// Evaluator enforces deterministic workspace safety, approval, rate-limit, signature, and retention policies.
type Evaluator struct {
	store meta.MetadataStore
}

func NewEvaluator(store meta.MetadataStore) *Evaluator {
	return &Evaluator{store: store}
}

func (e *Evaluator) Get(ctx context.Context) (*meta.Policy, error) {
	return e.store.GetPolicy(ctx)
}

func (e *Evaluator) Set(ctx context.Context, p meta.Policy) error {
	if p.MaxRecoveriesPerHr < 0 {
		return uerr.InvalidInput("max_recoveries_per_hour must be >= 0")
	}
	if p.RetainCount < 0 {
		return uerr.InvalidInput("retain_count must be >= 0")
	}
	if p.RetainMaxAgeHours < 0 {
		return uerr.InvalidInput("retain_max_age_hours must be >= 0")
	}
	if p.MaxEntropyDelta < 0 {
		return uerr.InvalidInput("max_entropy_delta must be >= 0")
	}
	return e.store.SetPolicy(ctx, p)
}

// CheckRecovery validates whether a recovery operation against target is allowed under current policy.
func (e *Evaluator) CheckRecovery(ctx context.Context, target *meta.CheckpointRecord, approve bool) error {
	p, err := e.store.GetPolicy(ctx)
	if err != nil {
		return err
	}
	if p.RequireApproval && !approve {
		return uerr.ApprovalRequired("policy requires explicit approval (--approve) for recovery operations")
	}
	if p.RequireSigned && (target == nil || !target.Signed) {
		return uerr.Policy("policy requires signed manifests (checkpoint is unsigned)")
	}
	if p.MaxRecoveriesPerHr > 0 {
		since := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339Nano)
		cnt, err := e.store.CountRecoveriesSince(ctx, since)
		if err != nil {
			return err
		}
		if cnt >= p.MaxRecoveriesPerHr {
			return uerr.Policy(fmt.Sprintf("recovery rate limit exceeded (%d/%d in the last hour)", cnt, p.MaxRecoveriesPerHr))
		}
	}
	return nil
}

// CheckImmutableViolations returns paths from changedPaths that match any policy immutable_globs.
func CheckImmutableViolations(p *meta.Policy, changedPaths []string) []string {
	if p == nil || len(p.ImmutableGlobs) == 0 {
		return nil
	}
	var violations []string
	for _, rel := range changedPaths {
		if resource.MatchAnyGlob(rel, p.ImmutableGlobs) {
			violations = append(violations, rel)
		}
	}
	return violations
}

// IsWORMLocked returns true if wormRetainUntil is a valid future RFC3339 timestamp.
func IsWORMLocked(wormRetainUntil string, now time.Time) bool {
	if wormRetainUntil == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, wormRetainUntil)
	if err != nil {
		t, err = time.Parse(time.RFC3339, wormRetainUntil)
		if err != nil {
			return false
		}
	}
	return now.Before(t)
}
