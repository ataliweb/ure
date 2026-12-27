package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/saga"
)

// Server serves the authenticated URE HTTP REST v1 API.
type Server struct {
	eng     *engine.Engine
	token   string
	limiter *tokenBucketLimiter
	mux     *http.ServeMux
	httpSrv *http.Server
}

type Options struct {
	Addr       string
	Token      string
	TLSCert    string
	TLSKey     string
	RatePerSec float64
	RateBurst  int
}

// New constructs a Server configured with constant-time Bearer auth and token-bucket rate limiting.
func New(eng *engine.Engine, opts Options) *Server {
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:8420"
	}
	if opts.RatePerSec <= 0 {
		opts.RatePerSec = 50
	}
	if opts.RateBurst <= 0 {
		opts.RateBurst = 100
	}
	s := &Server{
		eng:     eng,
		token:   opts.Token,
		limiter: newTokenBucketLimiter(opts.RatePerSec, opts.RateBurst),
		mux:     http.NewServeMux(),
	}
	s.registerRoutes()
	s.httpSrv = &http.Server{
		Addr:              opts.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      time.Hour, // large checkpoints and recoveries answer only when finished
		IdleTimeout:       60 * time.Second,
	}
	return s
}

func (s *Server) Handler() http.Handler {
	return s.middleware(s.mux)
}

func (s *Server) ListenAndServe(certFile, keyFile string) error {
	if (certFile == "") != (keyFile == "") {
		return uerr.InvalidInput("TLS needs both a certificate and a key; refusing to fall back to plain HTTP")
	}
	if certFile != "" {
		return s.httpSrv.ListenAndServeTLS(certFile, keyFile)
	}
	return s.httpSrv.ListenAndServe()
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.eng.Metrics.HTTPRequests.Add(1)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")

		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			rh, _ := crypto.RandomHex(6)
			corrID = "http-" + rh
		}
		w.Header().Set("X-Correlation-ID", corrID)

		// Unauthenticated liveness probe only.
		if r.Method == http.MethodGet && r.URL.Path == "/v1/healthz" {
			next.ServeHTTP(w, r)
			return
		}

		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		if !s.limiter.Allow(ip) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error": map[string]any{"code": "ERR_RATE_LIMITED", "message": "rate limit exceeded"},
			})
			return
		}

		authHdr := r.Header.Get("Authorization")
		if !strings.HasPrefix(authHdr, "Bearer ") {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"code": "ERR_UNAUTHORIZED", "message": "missing or invalid Authorization Bearer header"},
			})
			return
		}
		presented := strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
		if !crypto.EqualToken(presented, s.token) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"code": "ERR_UNAUTHORIZED", "message": "invalid bearer token"},
			})
			return
		}

		ctx := context.WithValue(r.Context(), corrIDKey{}, corrID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type corrIDKey struct{}

func corrFrom(r *http.Request) string {
	if v, ok := r.Context().Value(corrIDKey{}).(string); ok {
		return v
	}
	return ""
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /v1/healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /v1/status", s.handleStatus)
	s.mux.HandleFunc("GET /v1/metrics", s.handleMetrics)

	s.mux.HandleFunc("GET /v1/resources", s.handleListResources)
	s.mux.HandleFunc("POST /v1/resources", s.handleAddResource)
	s.mux.HandleFunc("DELETE /v1/resources/{id}", s.handleDeleteResource)

	s.mux.HandleFunc("GET /v1/checkpoints", s.handleListCheckpoints)
	s.mux.HandleFunc("POST /v1/checkpoints", s.handleCreateCheckpoint)
	s.mux.HandleFunc("GET /v1/checkpoints/{id}", s.handleGetCheckpoint)
	s.mux.HandleFunc("DELETE /v1/checkpoints/{id}", s.handleDeleteCheckpoint)
	s.mux.HandleFunc("POST /v1/checkpoints/{id}/verify", s.handleVerifyCheckpoint)
	s.mux.HandleFunc("GET /v1/checkpoints/{id}/diff/{target}", s.handleDiffCheckpoint)

	s.mux.HandleFunc("POST /v1/checkpoints/prune", s.handlePrune)

	s.mux.HandleFunc("POST /v1/gc", s.handleGC)
	s.mux.HandleFunc("POST /v1/doctor", s.handleDoctor)
	s.mux.HandleFunc("GET /v1/history", s.handleHistory)

	s.mux.HandleFunc("POST /v1/recovery/plan", s.handleRecoveryPlan)
	s.mux.HandleFunc("POST /v1/recovery/execute", s.handleRecoveryExecute)
	s.mux.HandleFunc("POST /v1/recovery/rehearsal", s.handleRecoveryRehearsal)

	s.mux.HandleFunc("GET /v1/transactions", s.handleListTransactions)
	s.mux.HandleFunc("POST /v1/transactions", s.handleBeginTransaction)
	s.mux.HandleFunc("POST /v1/transactions/{id}/compensations", s.handleAddCompensation)
	s.mux.HandleFunc("POST /v1/transactions/{id}/commit", s.handleCommitTransaction)
	s.mux.HandleFunc("POST /v1/transactions/{id}/abort", s.handleAbortTransaction)

	s.mux.HandleFunc("GET /v1/policy", s.handleGetPolicy)
	s.mux.HandleFunc("PUT /v1/policy", s.handleSetPolicy)

	s.mux.HandleFunc("GET /v1/audit", s.handleListAudit)
	s.mux.HandleFunc("GET /v1/audit/verify", s.handleVerifyAudit)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.eng.Status(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, s.eng.PrometheusMetrics(r.Context()))
}

func (s *Server) handleListResources(w http.ResponseWriter, r *http.Request) {
	list, err := s.eng.ListResourcesRedacted(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleAddResource(w http.ResponseWriter, r *http.Request) {
	var req meta.Resource
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	created, err := s.eng.AddResource(r.Context(), req, corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, engine.RedactResource(*created))
}

func (s *Server) handleDeleteResource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.eng.RemoveResource(r.Context(), id, corrFrom(r), "http"); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleListCheckpoints(w http.ResponseWriter, r *http.Request) {
	list, err := s.eng.Checkpoints.List(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateCheckpoint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label       string            `json:"label"`
		Tags        map[string]string `json:"tags"`
		ParentID    string            `json:"parent_id"`
		SignKeyPath string            `json:"sign_key_path"`
		WormHours   int               `json:"worm_hours"`
		ResourceIDs []string          `json:"resource_ids"`
	}
	if err := decodeJSONOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rec, _, err := s.eng.CreateCheckpoint(r.Context(), checkpoint.CreateOptions{
		Label:         req.Label,
		Tags:          req.Tags,
		ParentID:      req.ParentID,
		SignKeyPath:   req.SignKeyPath,
		WormHours:     req.WormHours,
		ResourceIDs:   req.ResourceIDs,
		CorrelationID: corrFrom(r),
		Actor:         "http",
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleGetCheckpoint(w http.ResponseWriter, r *http.Request) {
	res, err := s.eng.Checkpoints.Inspect(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteCheckpoint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.eng.DeleteCheckpoint(r.Context(), id, corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleVerifyCheckpoint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PubKeyPath string `json:"pub_key_path"`
	}
	if err := decodeJSONOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.VerifyCheckpoint(r.Context(), r.PathValue("id"), req.PubKeyPath)
	if err != nil {
		if rep != nil {
			writeJSON(w, httpStatusFor(err), uerr.WithReport(rep, err))
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleDiffCheckpoint(w http.ResponseWriter, r *http.Request) {
	rep, err := s.eng.Checkpoints.Diff(r.Context(), r.PathValue("id"), r.PathValue("target"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleGC(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeJSONOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.GC(r.Context(), req.DryRun, corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handlePrune(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeJSONOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.Prune(r.Context(), req.DryRun, corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Heal bool `json:"heal"`
	}
	if err := decodeJSONOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.Doctor(r.Context(), req.Heal, corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			limit = n
		}
	}
	ops, err := s.eng.Store.ListOperations(r.Context(), limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ops)
}

func (s *Server) handleRecoveryPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CheckpointID string `json:"checkpoint_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.Recovery.Plan(r.Context(), req.CheckpointID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleRecoveryExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CheckpointID string         `json:"checkpoint_id"`
		Approve      bool           `json:"approve"`
		SkipSafety   bool           `json:"skip_safety"`
		HealthChecks []health.Probe `json:"health_checks"`
		PubKeyPath   string         `json:"pub_key_path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.ExecuteRecovery(r.Context(), recovery.ExecuteOptions{
		CheckpointID:  req.CheckpointID,
		Approve:       req.Approve,
		SkipSafety:    req.SkipSafety,
		HealthProbes:  req.HealthChecks,
		PubKeyPath:    req.PubKeyPath,
		CorrelationID: corrFrom(r),
		Actor:         "http",
	})
	if err != nil {
		if rep != nil {
			writeJSON(w, httpStatusFor(err), map[string]any{
				"report": rep,
				"error":  map[string]any{"code": uerr.CodeFor(err), "message": err.Error(), "exit_code": uerr.ExitCodeFor(err)},
			})
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleRecoveryRehearsal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CheckpointID string         `json:"checkpoint_id"`
		KeepSandbox  bool           `json:"keep_sandbox"`
		HealthChecks []health.Probe `json:"health_checks"`
		PubKeyPath   string         `json:"pub_key_path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	rep, err := s.eng.Recovery.Rehearse(r.Context(), recovery.RehearseOptions{
		CheckpointID: req.CheckpointID,
		KeepSandbox:  req.KeepSandbox,
		HealthProbes: req.HealthChecks,
		PubKeyPath:   req.PubKeyPath,
	})
	if err != nil {
		if rep != nil {
			writeJSON(w, httpStatusFor(err), uerr.WithReport(rep, err))
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleListTransactions(w http.ResponseWriter, r *http.Request) {
	list, err := s.eng.Saga.List(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleBeginTransaction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label          string `json:"label"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	var tx *meta.TransactionRecord
	err := s.eng.WithWriteLock(func() error {
		var terr error
		tx, terr = s.eng.Saga.Begin(r.Context(), req.Label, req.IdempotencyKey, corrFrom(r), "http")
		return terr
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tx)
}

func (s *Server) handleAddCompensation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		Target  string `json:"target"`
		Method  string `json:"method"`
		Payload string `json:"payload"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.eng.AddCompensation(r.Context(), r.PathValue("id"), req.Name, req.Kind, req.Target, req.Method, req.Payload, corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleCommitTransaction(w http.ResponseWriter, r *http.Request) {
	tx, err := s.eng.CommitTransaction(r.Context(), r.PathValue("id"), corrFrom(r), "http")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tx)
}

func (s *Server) handleAbortTransaction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Approve bool `json:"approve"`
	}
	if err := decodeJSONOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	var res *saga.AbortResult
	err := s.eng.WithWriteLock(func() error {
		var aerr error
		res, aerr = s.eng.Saga.Abort(r.Context(), r.PathValue("id"), req.Approve, corrFrom(r), "http")
		return aerr
	})
	if err != nil && res != nil {
		writeJSON(w, httpStatusFor(err), uerr.WithReport(res, err))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := s.eng.Policy.Get(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleSetPolicy(w http.ResponseWriter, r *http.Request) {
	// Start from the current policy: a field the client leaves out must not silently switch off a control.
	p, err := s.eng.Policy.Get(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := decodeJSON(r, p); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.eng.SetPolicy(r.Context(), *p, corrFrom(r), "http"); err != nil {
		writeErr(w, err)
		return
	}
	updated, _ := s.eng.Policy.Get(r.Context())
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			limit = n
		}
	}
	entries, err := s.eng.Audit.List(r.Context(), limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleVerifyAudit(w http.ResponseWriter, r *http.Request) {
	res, err := s.eng.Audit.VerifyChainFrom(r.Context(), r.URL.Query().Get("expect_head"))
	if err != nil {
		if res != nil {
			writeJSON(w, http.StatusUnprocessableEntity, res)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024))
	dec.DisallowUnknownFields() // a misspelled dry_run must not turn a preview into the real thing
	if err := dec.Decode(dst); err != nil {
		return uerr.InvalidInputf("invalid JSON body: %v", err)
	}
	return nil
}

func decodeJSONOptional(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024))
	dec.DisallowUnknownFields() // a misspelled dry_run must not turn a preview into the real thing
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return uerr.InvalidInputf("invalid JSON body: %v", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	writeJSON(w, httpStatusFor(err), map[string]any{
		"error": map[string]any{
			"code":      uerr.CodeFor(err),
			"message":   err.Error(),
			"exit_code": uerr.ExitCodeFor(err),
		},
	})
}

func httpStatusFor(err error) int {
	switch uerr.ExitCodeFor(err) {
	case uerr.ExitInvalidInput:
		return http.StatusBadRequest
	case uerr.ExitNotFound:
		return http.StatusNotFound
	case uerr.ExitIntegrity:
		return http.StatusUnprocessableEntity
	case uerr.ExitPolicy:
		return http.StatusForbidden
	case uerr.ExitHealthCheckFail:
		return http.StatusBadGateway
	case uerr.ExitLocked:
		return http.StatusLocked
	default:
		return http.StatusInternalServerError
	}
}

type bucket struct {
	tokens float64
	last   time.Time
}

type tokenBucketLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*bucket
}

func newTokenBucketLimiter(rate float64, burst int) *tokenBucketLimiter {
	return &tokenBucketLimiter{
		rate:    rate,
		burst:   float64(burst),
		buckets: make(map[string]*bucket),
	}
}

func (l *tokenBucketLimiter) Allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= 4096 {
			// Buckets idle long enough to be full again carry no information.
			for k, old := range l.buckets {
				if now.Sub(old.last).Seconds()*l.rate >= l.burst {
					delete(l.buckets, k)
				}
			}
		}
		l.buckets[key] = &bucket{tokens: l.burst - 1, last: now}
		return true
	}
	elapsed := now.Sub(b.last).Seconds()
	b.last = now
	b.tokens += elapsed * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}

var _ = fmt.Sprintf
