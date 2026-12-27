# Monitoring & Prometheus Metrics

`ure serve` exposes a native Prometheus exposition endpoint at **`GET /v1/metrics`** (authenticated via `Authorization: Bearer <token>`, just like all `/v1/*` endpoints except `GET /v1/healthz`).

## Scraping `GET /v1/metrics`

Example `prometheus.yml` scrape configuration:

```yaml
scrape_configs:
  - job_name: "ure"
    scrape_interval: 30s
    metrics_path: /v1/metrics
    scheme: http
    authorization:
      type: Bearer
      credentials_file: /run/secrets/ure_api_token
    static_configs:
      - targets: ["127.0.0.1:8420"]
```

*(Never commit raw tokens into `prometheus.yml`; always reference `credentials_file`.)*

Verify manually:

```bash
curl -fsS http://127.0.0.1:8420/v1/metrics \
  -H "Authorization: Bearer ${URE_API_TOKEN}" | head -n 40
```

## Key Operational Signals to Monitor & Alert On

| Signal Area | Metric / Probe Source | Alert Condition | Severity |
| --- | --- | --- | --- |
| **Daemon Liveness** | `GET /v1/healthz` | Non-200 or unreachable for `> 1 min` | Critical |
| **Pending / Stuck Journals** | `ure status --json` / `ure doctor` (exits `1` when unhealthy) | Any non-terminal journal older than maintenance window | Critical |
| **Audit Chain Validity** | Periodic `ure audit verify` exit code | Exit code `!= 0` | Critical (security!) |
| **Integrity / Crypto Errors** | Exit code `4` / HTTP `4xx–5xx` error counters | Any occurrence (`> 0`) | Critical |
| **Health-Probe Auto-Rollbacks** | Exit code `6` / recovery failure metrics | Any occurrence (`> 0`) | High |
| **Policy / Entropy Breaches** | Exit code `5` / `ure agent guard` breaches | Spike above baseline | High |
| **Lock Contention** | Exit code `7` (`ERR_LOCKED`) | Sustained retries over `5 min` | Warning |
| **Rehearsal Freshness & RTO** | Scheduled `ure recovery rehearsal --json` | Last passing rehearsal `> 24 h` (or `measured_rto_ms > RTO budget`) | Warning / High |
| **Disk Free Space on `<storage>`** | Host node exporter | Free space `< 20%` or `< 1.2x` largest recovery set | High |

## Recommended Alerting Discipline

1. **Alert on failed verification/rehearsal, not just failed checkpoint creation**: A silently unreadable backup is the most expensive operational failure.
2. **Treat `ure audit verify` failure as a security incident**: Halt automated pruning immediately and inspect the host.
3. **Correlate HTTP metrics with `ure history --json`**: Every recovery event carries an `<op_id>` matching its journal file (`journal/<op_id>.json`) and audit ledger entry.

## Related Documents

- [Logging & Secret Scrubbing](logging.md)
- [Troubleshooting](troubleshooting.md)
- [API Reference](../11-reference/api-reference.md)
