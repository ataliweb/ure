# Production Deployment Guide

This guide covers reference deployment topologies, disk sizing, service supervision, security hardening, and operational readiness checks for running Universal Recovery Engine (URE) in production.

## Reference Architecture Topologies

### Topology A: Single-Host Supervised Daemon (Recommended for Apps / Appliances)

- Dedicated unprivileged user (`ure`) owns `/var/lib/ure/workspace` (`0700`) and has write permissions strictly to registered target paths.
- `systemd` (Linux), `launchd` (macOS), or Windows Service runs `ure serve --addr 127.0.0.1:8420 --token-env URE_API_TOKEN`.
- Local SDKs talk over loopback HTTP REST v1; operators run CLI/rehearsals against the same `<storage>`.

### Topology B: Container Sidecar (Docker / Kubernetes)

- Shared volume mounts both `/srv/app` and `/srv/app/.ure` on the **same underlying filesystem** to preserve same-device atomic swap.
- App container communicates with `ure serve` using `Authorization: Bearer <token>` injected via Kubernetes Secret / Docker secret.
- Liveness/readiness probes hit `GET /v1/healthz` (returns `{"ok":true}`).

### Topology C: One-Shot CI/CD & Migration Runner

- Zero persistent daemon; pipeline executes `ure checkpoint create`, `verify`, `rehearsal`, and conditional `recovery execute` using `--json` output and exit codes `0..7`.

## Pre-Production Sizing Checklist

1. **Same-Mount Placement**: Confirm `<storage>` and target resources share the same filesystem (`df -P <storage> <target>` on Linux/macOS; same drive letter on Windows).
2. **Staging Headroom**: Maintain free space `>= largest_single_recovery_set_bytes * 1.2` plus retention budget for deduplicated CAS chunks.
3. **File Descriptor Limits**: Set `LimitNOFILE=65536` in `systemd` for workloads with large directory trees.
4. **Inodes**: Even with two-level sharding (`65,536` buckets), monitor inode utilization on `ext4` volumes storing millions of small chunks.
5. **Memory Budget**: Streaming FastCDC uses bounded `O(chunk_size)` buffers; parallel workers and Zstd compressor pools scale moderately with CPU cores.

## Baseline Production Initialization

```bash
export URE_PASSPHRASE="$(cat /run/secrets/ure_passphrase)"
export URE_API_TOKEN="$(cat /run/secrets/ure_api_token)"

ure init \
  --storage /var/lib/ure/workspace \
  --hash sha256 \
  --cipher aes-256-gcm \
  --compression zstd \
  --retain-count 30

ure policy set \
  --storage /var/lib/ure/workspace \
  --require-approval=true \
  --require-signed=true \
  --max-recoveries-per-hour 3 \
  --retain-count 30 \
  --retain-max-age-hours 720 \
  --max-entropy-delta 1.5 \
  --immutable-glob "secrets/**"
```

## Go-Live Readiness Gate

- [ ] `ure version --json` matches verified release SHA-256 checksum.
- [ ] `ure status --json` shows zero incomplete journals and valid config.
- [ ] `ure checkpoint create` + `verify` + `rehearsal` pass with intended `URE_PASSPHRASE` and `ed25519.pub`.
- [ ] `ure audit verify` passes.
- [ ] Off-host encrypted replica target (S3 Object Lock) tested with a clean-room restore.
- [ ] Prometheus scrape configured for `GET /v1/metrics` and alerting wired on failed verifications/health rollbacks.
- [ ] On-call team has rehearsed `ure doctor --heal` and [Disaster Recovery](disaster-recovery.md).
