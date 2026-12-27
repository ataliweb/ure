# Example: Docker Compose Sidecar Deployment

This walkthrough deploys an application container alongside a URE loopback sidecar that shares one persistent volume with it.

## `docker-compose.yml`

```yaml
services:
  ure-sidecar:
    image: ure:0.1.0
    restart: unless-stopped
    environment:
      URE_STORAGE: /data/.ure
      URE_API_TOKEN: "${URE_API_TOKEN:?Set URE_API_TOKEN in environment or .env}"
      URE_PASSPHRASE: "${URE_PASSPHRASE:?Set URE_PASSPHRASE in environment or .env}"
    command:
      - serve
      - --init
      - --addr
      - 127.0.0.1:8420
      - --token-env
      - URE_API_TOKEN
    volumes:
      - shared_state:/data # writable for UID 10001 only at this path
    network_mode: "service:app" # Shares loopback cleanly with app only!
    depends_on:
      - app

  app:
    image: my-app:1.0.0
    user: "10001:10001" # same user as the sidecar, so both can write to the volume
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:8080"
    volumes:
      - shared_state:/data

volumes:
  shared_state:
    name: shared_state
    external: true # created by the bootstrap step below
```

> **Why `network_mode: "service:app"` works well**: `ure serve` stays bound exclusively to `127.0.0.1:8420` inside the shared pod/network namespace—never exposed to external bridge networks or host interfaces!

## Bootstrap & Smoke Test

```bash
export URE_API_TOKEN="$(openssl rand -hex 32)"
export URE_PASSPHRASE="replace-with-vault-passphrase"

# Create the volume and the encrypted workspace once. The ure image must be the first to use the
# volume: Docker takes its ownership from the image's /data directory.
docker run --rm -v shared_state:/data -e URE_PASSPHRASE ure:0.1.0 init \
  --hash sha256 \
  --cipher aes-256-gcm \
  --compression zstd

docker compose up -d

# Check unauthenticated healthz from inside app namespace
docker compose exec app wget -qO- http://127.0.0.1:8420/v1/healthz
```

Expected response: `{"ok":true}`.

## Register, Checkpoint & Rehearse

```bash
curl -fsS -X POST http://127.0.0.1:8420/v1/resources \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"id":"app-config","kind":"directory","path":"/data/config"}'
```

*(Run `curl` from inside the shared network namespace via `docker compose exec` since port `8420` is intentionally loopback-only.)*

## Related Documents

- [Docker Installation](../02-getting-started/docker-installation.md)
- [Docker Integration](../06-integrations/docker.md)
