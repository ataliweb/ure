# 09 — Kurtarma Provası (*Recovery Rehearsal*) ve Dağıtık Saga İşlemleri

[← Veritabanı ve Depolama Adaptörleri](08-veritabani-ve-depolama-adaptorleri.md) | [Üretim Operasyonları ve Sorun Giderme →](10-uretim-operasyonlari-ve-sorun-giderme.md)

Gerçek bir felaket anında ilk kez denenen yedek, yedek değildir. Benzer şekilde, yalnızca yerel dosyaları geri alabilen bir mekanizma, harici ödeme API'si veya bildirim servisi çağıran dağıtık bir iş akışında tutarlılık sağlayamaz.

Bu belge URE'nin iki kritik güvenilirlik katmanını anlatır:
1. **İzole Kurtarma Provası (*Recovery Rehearsal*)** ve ampirik **RTO / RPO** hesaplaması.
2. **Dağıtık Saga İşlemleri** ve idempotent **Telafi Edici İşlemler (*Compensating Transactions*)**.

---

## 1. İzole Kurtarma Provası (*Recovery Rehearsal*)

Kurtarma provası, canlı verilerinize veya çalışan uygulamanıza **hiç dokunmadan** bir checkpoint'in gerçekten geri yüklenebilir, bütün ve sağlıklı olduğunu kanıtlar.

### Prova Yaşam Döngüsü

```mermaid
flowchart LR
    Start["ure recovery rehearsal ID"] --> Sandbox["Geçici İzole Kum Havuzu Oluştur"]
    Sandbox --> VerifyM["Manifest Şema & Ed25519 İmza Doğrula"]
    VerifyM --> Restore["FastCDC Bloklarını Aç / Deşifre Et / Birleştir"]
    Restore --> CheckHash["Bayt & Merkle Özet Doğrulaması"]
    CheckHash --> Health["İsteğe Bağlı Sağlık Kontrolleri (SQLite / HTTP)"]
    Health --> Metrics["Ampirik RTO & Verim (MB/s) Hesapla"]
    Metrics --> Cert["Prova Raporu / Sertifikası Üret"]
    Cert --> Clean{"--keep-sandbox?"}
    Clean -->|"Hayır (Varsayılan)"| Remove["Kum Havuzunu Güvenle Sil"]
    Clean -->|"Evet"| Keep["İnceleme İçin Koru"]
```

### CLI ile Çalıştırma

```bash
# Temel izole prova (JSON çıktısı)
ure recovery rehearsal chk-20261227T002500Z-a1b2c3d4 --json

# SQLite bütünlük ve HTTP sağlık kontrolüyle prova
ure recovery rehearsal chk-20261227T002500Z-a1b2c3d4 \
  --health-sqlite ./data/orders.db \
  --health-http http://127.0.0.1:8080/healthz

# Başarısızlığı manuel incelemek için kum havuzunu sakla
ure recovery rehearsal chk-20261227T002500Z-a1b2c3d4 --keep-sandbox
```

HTTP REST v1 üzerinden çalıştırmak için:

```bash
curl -s -X POST http://127.0.0.1:8420/v1/recovery/rehearsal \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"checkpoint_id":"chk-20261227T002500Z-a1b2c3d4"}'
```

### RTO ve RPO Nasıl Hesaplanır ve Yorumlanır?

- **RTO (*Recovery Time Objective* — Kurtarma Süresi Hedefi):** Bir arızadan sonra sistemin yeniden sağlıklı hizmet vermeye dönmesi için geçen maksimum kabul edilebilir süre.
  - URE, `rehearsal` sırasında blok okuma + şifre çözme + Zstd açma + yazma + sağlık doğrulaması dahil gerçek duvar saati süresini ölçer.
  - **Gerçekçi kural:** `Tahmini Gerçek RTO = Ölçülen Prova Süresi × Güvenlik Çarpanı (1.5x–2.0x) + Operatör/CI Karar Süresi + Servis Yeniden Başlatma Süresi`.
- **RPO (*Recovery Point Objective* — Kurtarma Noktası Hedefi):** Kabul edilebilir maksimum veri kaybı zaman penceresi.
  - Doğrudan checkpoint alma sıklığınıza bağlıdır: saat başı checkpoint alıyorsanız RPO ≈ 60 dakikadır.

### CI/CD veya Cron ile Düzenli Prova Örneği

```bash
#!/usr/bin/env bash
set -euo pipefail

LATEST_CP=$(ure --json checkpoint list | jq -r '.[0].id')
REPORT=$(ure --json recovery rehearsal "${LATEST_CP}") || true   # sonucu aşağıda raporla
VALID=$(echo "${REPORT}" | jq -r '.passed')
RTO_MS=$(echo "${REPORT}" | jq -r '.measured_rto_ms')

if [ "${VALID}" != "true" ]; then
  echo "KRİTİK: En güncel checkpoint (${LATEST_CP}) provadan geçemedi!" >&2
  exit 4
fi

echo "Başarılı: ${LATEST_CP} doğrulandı (ölçülen prova RTO: ${RTO_MS} ms)"
```

---

## 2. Dağıtık Saga İşlemleri ve Telafi Edici İşlemler (`tx`)

### Neden "Sihirli Geri Alma" Değil, Saga?

Bir sipariş yükseltmesi düşünün:
1. Yerel yapılandırma ve SQLite veritabanı güncellenir (**yerel durum**).
2. Harici bir webhook/bildirim servisine `POST` isteği gönderilir (**dış yan etki**).
3. Geçici bir kilit dosyası oluşturulur (**yerel yardımcı durum**).
4. Adım 4'te kritik bir doğrulama hatası oluşur.

URE, yerel dosyaları ve SQLite'ı atomik olarak başlangıç checkpoint'ine döndürebilir; ancak karşı sunucuya gitmiş bir HTTP isteğini "geri saramaz". Bunun doğru mühendislik çözümü **Saga Deseni** ve **ters sırada çalışan idempotent telafi edici işlemlerdir (*LIFO Compensating Transactions*)**.

```mermaid
sequenceDiagram
    participant App as "Uygulama / Betik"
    participant URE as "URE Saga Koordinatörü"
    participant FS as "Yerel Dosya / DB"
    participant Ext as "Harici Servis API"

    App->>URE: "tx begin (idempotency_key)"
    URE->>FS: "Taban checkpoint al (baseline)"
    App->>URE: "tx compensate #1: http POST /cancel-notify"
    App->>URE: "tx compensate #2: file_delete ./tmp/job.lock"
    App->>Ext: "Harici yan etki yürüt"
    App->>FS: "Yerel durumu değiştir"
    Note over App: "Hata oluştu! tx abort tetiklendi"
    App->>URE: "tx abort --approve"
    URE->>FS: "Telafi #2 (file_delete) — LIFO sırası"
    URE->>Ext: "Telafi #1 (POST /cancel-notify) — LIFO sırası"
    URE->>FS: "Taban checkpoint'e 2-aşamalı WAIJ kurtarma"
    URE-->>App: "İşlem ABORTED, denetim kaydı işlendi"
```

### İdempotency Anahtarı (*Idempotency Key*)

Ağ zaman aşımı veya süreç yeniden başlatması nedeniyle aynı `tx begin` veya telafi isteği birden fazla kez tetiklenebilir. `--idempotency-key` kullanımı sayesinde açık bir işlem için ikinci bir işlem oluşturulmaz. **Her yeni denemede yeni anahtar kullanın:** bitmiş bir işlemin anahtarı reddedilir (`exit 2`).

### CLI ile Tam Saga Örneği

```bash
# 1. İşlemi başlat (otomatik taban checkpoint alınır)
TX_ID=$(ure --json tx begin \
  --label "odeme-yapilandirma-gecisi" \
  --idempotency-key "mig-$(date +%Y%m%d-%H%M%S)" | jq -r '.id')

# 2. Telafi adımlarını kaydet (çalışma sırası kaydedilenin TERSİ olacaktır: LIFO)
ure tx compensate "${TX_ID}" \
  --name "bildirim-iptal" \
  --kind http \
  --target "http://127.0.0.1:9000/internal/notify/cancel" \
  --method POST \
  --payload '{"migration_id":"mig-2026-12-27-01"}'

ure tx compensate "${TX_ID}" \
  --name "gecici-dosya-kaldir" \
  --kind file_delete \
  --target "./tmp/mig.lock"

ure tx compensate "${TX_ID}" \
  --name "flag-tablosu-geri-al" \
  --kind sql \
  --target "sqlite:./data/app.db" \
  --payload "UPDATE flags SET enabled = 0 WHERE name = 'new_checkout'"

# 3. İşlemleri listele
ure tx list

# 4a. Tüm adımlar başarılıysa kapat
# ure tx commit "${TX_ID}"

# 4b. Hata oluştuysa ters sırada telafileri ve taban kurtarmayı tetikle
ure tx abort "${TX_ID}" --approve
```

### Desteklenen Telafi Türleri (`--kind`)

| Tür | `--target` | Davranış |
|---|---|---|
| `http` | Hedef URL | `--method` (varsayılan `POST`) ve `--payload` JSON gövdesiyle yeniden denemeli (backoff) çağrı yapar |
| `file_delete` | Dosya yolu | Verilen dosyayı siler (dosya yoksa başarı sayılır). `.ure` dışındaki her yol kabul edilir; kaynak dizinlerinizin dışındakiler de |
| `sql` | `sqlite:<yol>` veya `postgres://...` | `--payload` içindeki SQL ifadesini çalıştırır; `ATTACH` kapalıdır |

Bir telafi başarısız olursa işlem açık kalır. Hedef düzelince `ure tx abort` komutunu yeniden çalıştırın; başarılı olmuş adımlar tekrarlanmaz.

### İyi Bir Telafi İşlemi Yazmanın 4 Kuralı
1. **İdempotent Olmalı:** İki kez çalıştırıldığında aynı sonuca varmalı (ör. `DELETE` yerine zaten silinmişse `404`/`200` kabul etmek).
2. **Sadece Eklenen/Değiştirilen İzi Tersine Çevirmeli:** Tüm tabloyu veya dizini değil, yalnızca o `idempotency_key` ile yaratılan kaydı geri almalı.
3. **Kısa Zaman Aşımlı Olmalı:** Kilitli veya çökmüş bir dış uç nokta tüm geri alma sürecini sonsuza kadar askıda bırakmamalı.
4. **Denetlenebilir Olmalı:** URE her telafi adımının sonucunu hash-zincirli denetim defterine yazar; başarısız telafiler manuel takip için görünür kalır.

> [!NOTE]
> `v0.1.0` sürümünde Saga koordinatörü tek çalışma alanı düzeyinde çalışır. Birden fazla sunucu arasında Raft/etcd tabanlı dağıtık konsensüs v0.1.0 kapsamı dışındadır.

---

## Sıradaki Adım

URE'yi üretimde çalıştırmak, `ure serve` HTTP REST v1 uç noktalarını ve Prometheus metriklerini bağlamak ve acil durum playbook'unu öğrenmek için [10 — Üretim Operasyonları ve Sorun Giderme](10-uretim-operasyonlari-ve-sorun-giderme.md) belgesine geçin.
