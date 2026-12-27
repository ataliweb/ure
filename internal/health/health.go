package health

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/universal-recovery-engine/ure/internal/crypto"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

// Probe defines a post-recovery or rehearsal liveness/integrity probe.
type Probe struct {
	Kind      string `json:"kind"` // http, tcp, sqlite, file_hash
	Target    string `json:"target"`
	Expected  string `json:"expected,omitempty"`
	TimeoutMS int    `json:"timeout_ms,omitempty"`
	// ExpectedStatus is the exact status an http probe must answer with; 0 accepts any 2xx.
	ExpectedStatus int `json:"expected_status,omitempty"`
}

// Result records the outcome of executing a single health probe.
type Result struct {
	Probe     Probe  `json:"probe"`
	Healthy   bool   `json:"healthy"`
	LatencyMS int64  `json:"latency_ms"`
	Message   string `json:"message"`
}

// Evaluator executes declarative health probes.
type Evaluator struct {
	DefaultTimeout time.Duration
}

func NewEvaluator() *Evaluator {
	return &Evaluator{DefaultTimeout: 5 * time.Second}
}

func (e *Evaluator) RunAll(ctx context.Context, probes []Probe) ([]Result, bool) {
	results := make([]Result, 0, len(probes))
	allOK := true
	for _, p := range probes {
		r := e.RunOne(ctx, p)
		if !r.Healthy {
			allOK = false
		}
		results = append(results, r)
	}
	return results, allOK
}

func (e *Evaluator) RunOne(ctx context.Context, p Probe) Result {
	timeout := e.DefaultTimeout
	if p.TimeoutMS > 0 {
		timeout = time.Duration(p.TimeoutMS) * time.Millisecond
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	res := Result{Probe: p}

	switch p.Kind {
	case "http":
		req, err := http.NewRequestWithContext(pctx, http.MethodGet, p.Target, nil)
		if err != nil {
			res.Message = "invalid URL: " + err.Error()
			break
		}
		client := &http.Client{Timeout: timeout}
		resp, err := client.Do(req)
		if err != nil {
			res.Message = "http error: " + err.Error()
			break
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		statusOK := resp.StatusCode >= 200 && resp.StatusCode < 300
		want := "200-299"
		if p.ExpectedStatus != 0 {
			statusOK = resp.StatusCode == p.ExpectedStatus
			want = fmt.Sprint(p.ExpectedStatus)
		}
		if statusOK {
			if p.Expected != "" && !strings.Contains(string(body), p.Expected) {
				res.Message = fmt.Sprintf("HTTP %d missing expected substring %q", resp.StatusCode, p.Expected)
			} else {
				res.Healthy = true
				res.Message = fmt.Sprintf("HTTP %d OK", resp.StatusCode)
			}
		} else {
			res.Message = fmt.Sprintf("HTTP status %d (expected %s)", resp.StatusCode, want)
		}

	case "tcp":
		var d net.Dialer
		conn, err := d.DialContext(pctx, "tcp", p.Target)
		if err != nil {
			res.Message = "tcp dial failed: " + err.Error()
			break
		}
		_ = conn.Close()
		res.Healthy = true
		res.Message = "TCP connect OK"

	case "sqlite":
		ok, schemaHash, detail, err := resource.VerifySQLite(pctx, p.Target)
		if err != nil {
			res.Message = "sqlite verify error: " + err.Error()
			break
		}
		if ok {
			res.Healthy = true
			res.Message = "sqlite integrity_check ok (schema " + schemaHash + ")"
		} else {
			res.Message = "sqlite integrity_check failed: " + detail
		}

	case "file_hash":
		f, err := os.Open(p.Target)
		if err != nil {
			res.Message = "read file failed: " + err.Error()
			break
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			res.Message = "not a regular file"
			break
		}
		if p.Expected == "" {
			if info.Size() > 0 {
				res.Healthy = true
				res.Message = fmt.Sprintf("file present (%d bytes)", info.Size())
			} else {
				res.Message = "file is empty"
			}
			break
		}
		expected := strings.ToLower(p.Expected)
		if !strings.Contains(expected, ":") {
			expected = "sha256:" + expected
		}
		algo, want, err := crypto.ParseDigest(expected)
		if err != nil {
			res.Message = err.Error()
			break
		}
		h, err := crypto.NewHasher(algo)
		if err != nil {
			res.Message = err.Error()
			break
		}
		if _, err := io.Copy(h, f); err != nil {
			res.Message = "read file failed: " + err.Error()
		} else if fmt.Sprintf("%x", h.Sum(nil)) != want {
			res.Message = "file digest does not match" // the actual one would let callers fingerprint any file
		} else {
			res.Healthy = true
			res.Message = "file digest verified"
		}

	default:
		res.Message = "unsupported probe kind: " + p.Kind
	}

	res.LatencyMS = time.Since(start).Milliseconds()
	return res
}
