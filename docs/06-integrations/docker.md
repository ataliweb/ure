# Docker Integration

URE integrates cleanly with Docker both as a **one-shot CLI container** for CI/CD jobs and as a **loopback sidecar daemon (`ure serve`)** protecting shared application volumes.

## Deployment Topologies

```mermaid
flowchart LR
    subgraph Compose["Docker Compose Stack"]
        APP["App Container (reads/writes /srv/app)"]
        URE["URE Sidecar (ure serve --addr 127.0.0.1:8420)"]
        VOL[("Shared Volume (/srv/app & /srv/app/.ure)")]
    end

    APP --> VOL
    URE --> VOL
    APP -->|"HTTP REST v1 + Bearer Token"| URE
```

1. **Single-Volume Sidecar (Recommended)**: Mount the application state and `<storage>` on the same Docker volume so Phase 2 WAIJ swaps remain same-filesystem atomic renames.
2. **Ephemeral CLI Runner**: Invoke `docker run --rm -v ... ure:0.1.0 ...` in deployment scripts or scheduled cron backups.
3. **Host-Level Protection of Bind Mounts**: Run native `ure` directly on the Docker host targeting bind-mounted volume directories after quiescing containers.

## Operational Best Practices

### 1. Quiesce Stateful Writers During Restore

When restoring SQLite databases or lock-sensitive configs inside a running stack, stop or pause the writing container briefly before executing `ure recovery execute <id> --approve`, then restart and probe `/health`:

```bash
docker compose stop app
ure --storage ./data/.ure recovery execute <checkpoint_id> --approve
docker compose start app
```

### 2. Protect the API Token & Signing Keys

- Inject `URE_API_TOKEN` and `URE_PASSPHRASE` via Docker secrets or runtime environment injection—never bake them into `Dockerfile` `ENV` lines or `docker-compose.yml` checked into Git.
- Store `ed25519.key` outside world-readable shared volumes whenever possible.

### 3. Network Binding Security

- If `app` and `ure` run on an isolated internal Docker bridge network, set `URE_API_TOKEN` to a strong 256-bit random secret and **do not** publish port `8420` to `0.0.0.0` on the host. Use `"127.0.0.1:8420:8420"` if host access is needed, or configure `--tls-cert` and `--tls-key`.

### 4. Container Health Check

Use the sole unauthenticated endpoint `GET /v1/healthz`:

```yaml
healthcheck:
  test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8420/v1/healthz"]
  interval: 15s
  timeout: 3s
  retries: 3
```

## See Also

- [Docker Installation](../02-getting-started/docker-installation.md)
- [Docker Deployment Example](../12-examples/docker-deployment.md)
