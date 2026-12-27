# 04 — CLI Rehberi (`ure`)

[← Mimari ve Protokol](03-mimari-ve-protokol.md) | [SDK Rehberi →](05-sdk-rehberi.md)

`ure` komut satırı arayüzü, **URE v1** motorunun tüm yeteneklerini tek bir statik ikili dosya üzerinden hem insanlar için okunabilir formatta hem de CI/CD ve betik otomasyonu için makinece ayrıştırılabilir `--json` formatında sunar.

---

## 1. Global Bayraklar

Aşağıdaki bayraklar komut satırının **herhangi bir yerinde** kabul edilir:

| Bayrak | Kısa | Varsayılan | Açıklama |
|---|---|---|---|
| `--storage <dir>` | — | `./.ure` (veya `URE_STORAGE`) | Çalışma alanı depolama dizini |
| `--json` | — | `false` | Tüm çıktıları `stdout` üzerine yapılandırılmış JSON olarak yazar |
| `--quiet` | `-q` | `false` | Bilgilendirme çıktılarını bastırır |
| `--verbose` | `-v` | `false` | Ayrıntılı teşhis ve işlem günlüklerini etkinleştirir |

---

## 2. Standart Çıkış Kodları (`0..7`)

Otomasyon betikleri metin ayrıştırmak yerine doğrudan çıkış koduna güvenmelidir:

| Kod | Sabit | Anlamı | Tipik Neden |
|---|---|---|---|
| `0` | `OK` | Başarılı | Komut hatasız tamamlandı |
| `1` | `ERR_INTERNAL` / `ERR_IO` | Genel işlem veya G/Ç hatası | Disk dolu, izin hatası, beklenmeyen hata |
| `2` | `ERR_INVALID_INPUT` / `ERR_CONFIG` | Geçersiz kullanım veya yapılandırma | Eksik zorunlu bayrak, bozuk `config.json` |
| `3` | `ERR_NOT_FOUND` | Kayıt bulunamadı | Geçersiz kaynak, checkpoint veya transaction ID |
| `4` | `ERR_INTEGRITY` / `ERR_SIGNATURE` / `ERR_CRYPTO` | Kriptografik doğrulama hatası | Bozuk CAS bloğu (bit-rot), geçersiz Ed25519 imza, yanlış parola |
| `5` | `ERR_POLICY` / `ERR_APPROVAL_REQUIRED` / `ERR_WORM_LOCKED` | Politika veya kilit ihlali | `--approve` eksik, WORM süresi dolmadı, entropi/silme sınırı aşıldı |
| `6` | `ERR_HEALTH_CHECK_FAILED` | Sağlık kontrolü düştü | Kurtarma sonrası yoklama başarısız oldu ve **otomatik geri alma uygulandı** |
| `7` | `ERR_LOCKED` | Eşzamanlılık kilit çakışması | Başka bir `ure` süreci `.ure/workspace.lock` kilidini tutuyor |

---

## 3. Tam Komut Referansı

### 3.1 Başlatma, Durum ve Anahtar Yönetimi

```text
ure init [--storage <dir>] [--hash sha256|blake2b-256] [--cipher none|aes-256-gcm|xchacha20-poly1305] [--compression zstd|none] [--retain-count <int>]
ure status
ure keygen [--out-dir <dir>]
ure version
```

Örnekler:

```bash
# BLAKE2b-256 + XChaCha20-Poly1305 + Zstd ile yüksek hızlı şifreli depo
export URE_PASSPHRASE="uretim-icin-yuksek-entropili-parola"
ure init --storage ./.ure --hash blake2b-256 --cipher xchacha20-poly1305 --compression zstd --retain-count 30

# Çalışma alanı özet durumu (JSON)
ure status --json

# Ed25519 imza anahtar çifti üretme
ure keygen --out-dir ./.ure/keys
```

### 3.2 Kaynak Yönetimi (`resource`)

```text
ure resource add --id <id> --kind <file|directory|sqlite|postgres|custom> --path <path> [--exclude <glob>...] [--dsn <dsn>]
ure resource remove <id>
ure resource list
```

Örnekler:

```bash
# Yapılandırma dizinini hariç tutma kurallarıyla kaydet
ure resource add --id web-cfg --kind directory --path ./config --exclude "*.log" --exclude "cache/**"

# Tek bir kritik dosyayı kaydet
ure resource add --id nginx-conf --kind file --path /etc/nginx/nginx.conf

# SQLite veritabanını kaydet
ure resource add --id orders-db --kind sqlite --path ./data/orders.db

# PostgreSQL veritabanını DSN ile kaydet
ure resource add --id core-pg --kind postgres --path ./db-meta --dsn "$URE_PG_DSN"

# Kaynak listeleme ve kaldırma
ure resource list --json
ure resource remove web-cfg
```

> [!WARNING]
> DSN bağlantı dizeleri parola içerdiğinden asla komut satırına doğrudan yazmayın; kabuk geçmişine sızmaması için ortam değişkeni (`$URE_PG_DSN`) kullanın. URE, günlük ve denetim dışa aktarımlarında DSN parolalarını otomatik maskeler.

### 3.3 Checkpoint Yaşam Döngüsü ve Çöp Toplama

```text
ure checkpoint create [--label <label>] [--resource <id>...] [--tag <k=v>...] [--parent <id>] [--sign-key <path>] [--worm-hours <int>]
ure checkpoint list
ure checkpoint inspect <id>
ure checkpoint diff <base-id> [target-id|working]
ure checkpoint verify <id> [--pub-key <path>]
ure checkpoint tag <id> <k=v>...
ure checkpoint delete <id> [--yes]
ure checkpoint prune [--dry-run] [--yes]
ure gc [--dry-run]
ure history [--limit <n>]
```

Örnekler:

```bash
# Parent zincirli, etiketli, imzalı ve 72 saat WORM kilitli checkpoint
ure checkpoint create \
  --label "surum-2.4-oncesi" \
  --tag env=prod \
  --tag release=2.4.0 \
  --parent chk-20261227T002500Z-a1b2c3d4 \
  --sign-key ./.ure/keys/ed25519.key \
  --worm-hours 72

# Canlı çalışma alanı ile son checkpoint farkı
ure checkpoint diff chk-20261227T002500Z-a1b2c3d4 working --json

# İmza ve tüm blok özetlerinin doğrulanması
ure checkpoint verify chk-20261227T002500Z-a1b2c3d4 --pub-key ./.ure/keys/ed25519.pub

# Sonradan etiket ekleme
ure checkpoint tag chk-20261227T002500Z-a1b2c3d4 verified=true approved_by=sre

# Saklama politikasını uygula (hiçbir şey kendiliğinden silinmez)
ure checkpoint prune --dry-run
ure checkpoint prune --yes

# Çöp toplama önizlemesi ve uygulaması
ure gc --dry-run
ure gc

# İşlem geçmişi (son 25 kayıt)
ure history --limit 25
```

### 3.4 Kurtarma ve İzole Kurtarma Provası (`recovery`)

```text
ure recovery plan <id>
ure recovery execute <id> [--approve] [--skip-safety] [--pub-key <path>] [--health-http <url>] [--health-tcp <host:port>] [--health-sqlite <path>]
ure recovery rehearsal <id> [--keep-sandbox] [--pub-key <path>] [--health-http <url>] [--health-sqlite <path>]
```

Örnekler:

```bash
# 1. Değişiklik planını ve politika durumunu önizle
ure recovery plan chk-20261227T002500Z-a1b2c3d4 --json

# 2. Canlı sisteme dokunmadan izole prova ve RTO ölçümü yap
ure recovery rehearsal chk-20261227T002500Z-a1b2c3d4 --health-sqlite ./data/orders.db --json

# Hata ayıklamak için prova kum havuzunu silmeden koru
ure recovery rehearsal chk-20261227T002500Z-a1b2c3d4 --keep-sandbox

# 3. Sağlık yoklamalı ve otomatik geri almalı iki aşamalı kurtarma
ure recovery execute chk-20261227T002500Z-a1b2c3d4 \
  --approve \
  --health-http http://127.0.0.1:8080/healthz \
  --health-tcp 127.0.0.1:5432 \
  --health-sqlite ./data/orders.db
```

> [!CAUTION]
> `--skip-safety` bayrağı kurtarma öncesi güvenlik kontrol noktası almayı atlar. Yalnızca acil disk alanı yetersizliğinde ve mevcut durumun kaybı bilinçli olarak kabul edildiğinde kullanın.

### 3.5 Dağıtık Saga ve Telafi İşlemleri (`tx`)

```text
ure tx begin --label <label> [--idempotency-key <key>]
ure tx compensate <tx-id> --name <step> --kind <http|file_delete|sql> --target <url_or_path> [--method POST] [--payload <json>]
ure tx commit <tx-id>
ure tx abort <tx-id> [--approve]
ure tx list
```

Örnek:

```bash
TX_ID=$(ure tx begin --label "siparis-guncelleme" --idempotency-key "req-9812-$(date +%s)" --json | jq -r '.id')

ure tx compensate "$TX_ID" \
  --name "bildirimi-iptal-et" \
  --kind http \
  --target "http://127.0.0.1:9000/internal/compensate" \
  --method POST \
  --payload '{"order_id":"9812"}'

ure tx compensate "$TX_ID" \
  --name "gecici-artefakti-sil" \
  --kind file_delete \
  --target "./tmp/order-9812.lock"

# Her şey başarılıysa:
ure tx commit "$TX_ID"
# Hata olduysa (ters sırada telafi + baseline kurtarma):
# ure tx abort "$TX_ID" --approve
```

> [!IMPORTANT]
> Her denemede **yeni** bir `--idempotency-key` kullanın. İşlem açıkken aynı anahtar aynı işlemi döndürür; tamamlanmış, iptal edilmiş veya başarısız bir işlemin anahtarı reddedilir (`exit 2`).

### 3.6 Politika ve Fidye Yazılımı Koruması (`policy`)

```text
ure policy show
ure policy set [--require-approval=true|false] [--max-recoveries-per-hour <n>] [--retain-count <n>] [--retain-max-age-hours <n>] [--require-signed=true|false] [--max-entropy-delta <float>] [--immutable-glob <glob>... | --clear-immutable-globs]
```

Örnek:

```bash
ure policy set \
  --require-approval=true \
  --max-recoveries-per-hour 5 \
  --retain-count 30 \
  --retain-max-age-hours 720 \
  --require-signed=true \
  --max-entropy-delta 1.5 \
  --immutable-glob "secrets/**" \
  --immutable-glob "*.key"

ure policy show --json
```

`--immutable-glob` ile eşleşen bir dosyayı değiştirecek kurtarma, `--approve` verilmedikçe reddedilir (`exit 5`).

### 3.7 Yapay Zeka Ajan Koruması (`agent guard`)

```text
ure agent guard --label <label> [--deny-glob <glob>...] [--max-deleted <n>] [--max-entropy-delta <float>] [--auto-revert=true|false] -- <cmd> [args...]
```

Örnek:

```bash
ure agent guard \
  --label "otonom-refaktor-42" \
  --deny-glob ".env*" \
  --deny-glob "secrets/**" \
  --max-deleted 5 \
  --max-entropy-delta 1.2 \
  --auto-revert=true \
  -- python scripts/agent_task.py
```

Ayrıntılı analiz için [06 — Yapay Zeka Ajan Koruması ve MCP](06-yapay-zeka-ajan-korumasi-mcp.md) belgesini okuyun.

### 3.8 Denetim Defteri ve Teşhis (`audit`, `doctor`)

```text
ure audit list [--limit <n>]
ure audit verify [--expect-head <hash>]
ure audit export [--out <file>]
ure doctor [--heal]
```

`ure audit verify` sondan silinen kayıtları tek başına fark edemez. Son kaydın hash değerini başka bir yerde saklayın ve `--expect-head <hash>` ile doğrulayın. `ure doctor`, çalışma alanı sağlıksızsa `exit 1` ile çıkar.

`ure doctor --heal` şu durumları denetler ve güvenli şekilde onarır:
- Kesilmiş veya yarım kalmış **WAIJ** günlükleri (`.ure/journal/*.json`)
- Geri alması tamamlanamamış (`QUARANTINED`) işlemler: yeniden dener
- Artık `.ure/staging/<op_id>/` klasörleri

Okunamayan bir günlüğün staging klasörüne dokunmaz, çünkü değiştirilen dosyaların tek kopyası orada olabilir. Çözülemeyen bir şey kalırsa `1` koduyla çıkar.

### 3.9 Sunucu ve MCP Modları (`serve`, `mcp serve`)

```text
ure serve [--init] [--addr 127.0.0.1:8420] [--token-env URE_API_TOKEN] [--tls-cert <path> --tls-key <path>]
ure mcp serve [--allow-approve]
```

- `ure serve`: `URE_API_TOKEN` verilmezse `<storage>/api.token` dosyasına otomatik olarak `0600` izinli 256-bit rastgele hex Bearer token üretir. `GET /v1/healthz` dışındaki tüm uç noktalarda `Authorization: Bearer <token>` zorunludur.
- `--init`: Çalışma alanı yoksa oluşturur (Docker imajının varsayılanı). `URE_PASSPHRASE` veya ana anahtar tanımlıysa `aes-256-gcm` ile şifreli, değilse şifresiz açar.
- `ure mcp serve`: Stdio üzerinden JSON-RPC 2.0 konuşarak yapay zeka ajanlarına 11 güvenli kurtarma aracı sunar. Ajan kendi kurtarmasını onaylayamaz; buna yalnızca `--allow-approve` ile izin verirsiniz.

---

## 4. Yapılandırma ve Ortam Değişkenleri

Öncelik sırası: **CLI bayrakları > Ortam değişkenleri (`URE_*`) > `<storage>/config.json` > Varsayılanlar**.

| Değişken | Kullanım |
|---|---|
| `URE_STORAGE` | Varsayılan `./.ure` yerine kullanılacak depolama dizini |
| `URE_PASSPHRASE` | `aes-256-gcm` veya `xchacha20-poly1305` zarf şifreleme için Argon2id parolası |
| `URE_MASTER_KEY_FILE` | Parola yerine KEK: 64 hex karakter içeren dosyanın yolu (`openssl rand -hex 32`) |
| `URE_MASTER_KEY` | KEK'in kendisi (64 hex karakter); dosyaya göre önceliklidir |
| `URE_POSTGRES_DSN` | Meta veriyi `metadata.db` yerine PostgreSQL'de tutar |
| `URE_S3_ENDPOINT`, `URE_S3_BUCKET`, `URE_S3_REGION`, `URE_S3_PREFIX`, `URE_S3_ACCESS_KEY_ID`, `URE_S3_SECRET_ACCESS_KEY`, `URE_S3_OBJECT_LOCK_MODE` | CAS bloklarını S3 uyumlu kovada tutar |
| `URE_API_TOKEN` | `ure serve` HTTP API için sabit zamanlı doğrulanan Bearer belirteci |

---

## 5. CI/CD Otomasyon Örneği (Bash + `jq`)

```bash
#!/usr/bin/env bash
set -euo pipefail

# Dağıtım öncesi kontrol noktası al
CP_ID=$(ure --storage ./.ure --json checkpoint create \
  --label "ci-${CI_COMMIT_SHORT_SHA:-manual}" \
  --tag ci=true | jq -r '.id')

echo "Checkpoint hazır: ${CP_ID}"

# Bütünlük kontrolü (çıkış kodu 4 ise boru hattını durdur)
ure --storage ./.ure checkpoint verify "${CP_ID}"

# Dağıtımı dene; başarısız olursa otomatik geri dön
if ! ./deploy.sh; then
  echo "Dağıtım başarısız! ${CP_ID} noktasına dönülüyor..."
  set +e
  ure --storage ./.ure recovery execute "${CP_ID}" \
    --approve \
    --health-http http://127.0.0.1:8080/healthz
  RC=$?
  set -e
  if [ "${RC}" -eq 6 ]; then
    echo "UYARI: Sağlık kontrolü düştü ve otomatik geri alma uygulandı!" >&2
  fi
  exit "${RC}"
fi
```

---

## Sıradaki Adım

Python, TypeScript/Node.js, PHP 8.1+ ve Go uygulamalarınızdan URE'yi doğrudan çağırmak için [05 — SDK Rehberi](05-sdk-rehberi.md) belgesine geçin.
