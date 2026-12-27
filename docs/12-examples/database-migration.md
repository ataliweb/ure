# Example: Safe SQLite Database Migration

This example demonstrates coupling a **SQLite database** (`--kind sqlite`) with its application **config directory** under one checkpoint so a broken schema migration reverts cleanly with `PRAGMA integrity_check` verification.

## Step 1: Prepare Project & Database

```bash
mkdir -p db-mig-demo/config db-mig-demo/data
echo '{"schema_version":1}' > db-mig-demo/config/schema.json
cd db-mig-demo

python3 - <<'EOF'
import sqlite3
conn = sqlite3.connect("./data/app.db")
conn.execute("CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT NOT NULL)")
conn.execute("INSERT INTO users (email) VALUES ('alice@example.org')")
conn.commit()
conn.close()
EOF
```

## Step 2: Initialize URE & Register Coupled Resources

```bash
ure init --storage ./.ure --hash sha256 --compression zstd
ure keygen --out-dir ./.ure/keys

ure resource add --id app-config --kind directory --path ./config
ure resource add --id app-db --kind sqlite --path ./data/app.db
```

## Step 3: Capture, Sign, Verify & Rehearse Pre-Migration Baseline

```bash
chk_id="$(ure checkpoint create \
  --label "pre-migration-v2" \
  --tag schema=1 \
  --sign-key ./.ure/keys/ed25519.key \
  --worm-hours 48 \
  --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"

ure checkpoint verify "${chk_id}" --pub-key ./.ure/keys/ed25519.pub
ure recovery rehearsal "${chk_id}" --health-sqlite ./data/app.db
```

## Step 4: Simulate a Failed Migration

```bash
python3 - <<'EOF'
import sqlite3
conn = sqlite3.connect("./data/app.db")
conn.execute("DROP TABLE users")
conn.execute("CREATE TABLE users_v2_broken (id INTEGER PRIMARY KEY)")
conn.commit()
conn.close()
EOF
echo '{"schema_version":2}' > ./config/schema.json
```

## Step 5: Roll Back Atomically With Integrity Health Probe

```bash
# Preview changes first
ure recovery plan "${chk_id}"

# Execute crash-safe recovery asserting SQLite PRAGMA integrity_check passes
ure recovery execute "${chk_id}" --approve --health-sqlite ./data/app.db
```

## Step 6: Verify Restored Consistency

```bash
cat ./config/schema.json
python3 - <<'EOF'
import sqlite3
conn = sqlite3.connect("./data/app.db")
print("Tables:", conn.execute("SELECT name FROM sqlite_master WHERE type='table'").fetchall())
print("Users:", conn.execute("SELECT * FROM users").fetchall())
print("Integrity:", conn.execute("PRAGMA integrity_check").fetchall())
conn.close()
EOF
```

Both `config/schema.json` (`schema_version: 1`) and `./data/app.db` (`users` table with `alice@example.org`) are restored coherently!
