# 08 — Veritabanı ve Depolama Adaptörleri

[← Güvenlik ve Kriptografi](07-guvenlik-ve-kriptografi.md) | [Kurtarma Provası ve Saga →](09-kurtarma-provasi-ve-saga.md)

**URE**, korunan kaynakları (`ResourceAdapter`), meta veri indeksini (`MetadataStore`) ve içerik adresli blok deposunu (`ObjectStore`) modüler arayüzler aracılığıyla yönetir. Bu belge dosya sistemi, SQLite, PostgreSQL, S3 uyumlu nesne depolama ve Docker entegrasyonlarını ve her birinin dürüst tutarlılık sınırlarını açıklar.

---

## 1. Adaptör Ekosistemi Özeti

| Adaptör Türü | Rol | Durum (`v0.1.0`) | Temel Garanti |
|---|---|---|---|
| Yerel Dosya Sistemi (`file`, `directory`) | Korunan kaynak + CAS deposu | `COMPLETE` | Hedefin yanında atomik `rename`; kanonik yol ve izin koruması |
| SQLite (`sqlite`) | Korunan kaynak + `metadata.db` | `COMPLETE` | `modernc.org/sqlite` (sıfır CGO), WAL modu, güvenli çevrimiçi anlık görüntü ve `PRAGMA integrity_check` |
| PostgreSQL (`postgres`) | Korunan kaynak + çok düğümlü meta veri | `PARTIAL` | `pgx/v5` ile satır ve sıra değeri yedeği (DDL yok); yalnızca CI'da PostgreSQL 16 ile test edilir |
| S3 Uyumlu Depo (`s3`) | Uzak CAS `ObjectStore` | `PARTIAL` | Saf SigV4 HTTPS (AWS S3, MinIO, Cloudflare R2, Ceph RGW) + `x-amz-object-lock-mode` başlıkları |
| Docker Hacimleri (*Volumes*) | Konteynerleştirilmiş çalışma alanları | `COMPLETE` | Bind-mount / named volume üzerinden izole çalışma alanı ve loopback HTTP servisi |

---

## 2. Sertleştirilmiş Yerel Dosya Sistemi Adaptörü

Tek bir dosya (`--kind file`) veya dizin ağacı (`--kind directory`) kaydedilirken:

```bash
ure resource add --id app-conf --kind directory --path ./config \
  --exclude "*.tmp" \
  --exclude "logs/**" \
  --exclude "node_modules/**"

ure resource add --id single-cfg --kind file --path ./settings.toml
```

### Temel Özellikler
- **Büyük Dosya Akışı:** FastCDC parçalama sabit `O(chunk_size)` tamponlarla akar; çok gigabaytlık dosyalar belleği taşırmaz.
- **Meta Veri Koruma:** Dosya izinleri (`mode`) ve değişiklik zamanı (`mtime`) manifestte saklanır ve kurtarma sırasında geri uygulanır.
- **Disk Yerleşimi:** Dosya önce hedefinin yanına kopyalanır, `fsync` edilir, sonra atomik olarak yeniden adlandırılır. `.ure` başka bir diskte olabilir; hedef diskte kopya kadar boş yer gerekir.
- **`.ure` Hariç:** Kayıtlı dizin `.ure` klasörünü içerse bile yedeklenmez ve üzerine yazılmaz.
- **Windows Kilitleme Notu:** Windows üzerinde çalışan uygulamalar açık dosyaları münhasıran kilitlediğinde değiştirme işlemi başarısız olabilir; kritik kurtarmalardan önce hedef servisin dosya tanıtıcılarını bırakması önerilir.

---

## 3. SQLite Adaptörü ve Çevrimiçi Tutarlı Yedekleme

SQLite canlı çalışırken dosyanın doğrudan `cp` ile kopyalanması **bozuk (yırtılmış) yedek** üretir — özellikle WAL (`Write-Ahead Logging`) modunda verinin bir bölümü `.db-wal` dosyasındadır.

URE'nin SQLite adaptörü bu riski ortadan kaldırır:

```bash
# SQLite veritabanını kaynak olarak kaydet
ure resource add --id siparis-db --kind sqlite --path ./data/siparis.db

# Tutarlı kontrol noktası oluştur
ure checkpoint create --label "sqlite-migrasyon-oncesi"

# İzole prova ile PRAGMA integrity_check çalıştır
ure recovery rehearsal <checkpoint-id> --health-sqlite ./data/siparis.db
```

Kaynak veritabanı değiştirilmez. Başka bir süreç onu kilitli tutuyorsa checkpoint `ERR_IO` ile başarısız olur; ham dosya kopyalanmaz.

### Sağlık Kontrolü ve Şema Doğrulaması
- Kurtarma veya prova sırasında veritabanı açılır ve **`PRAGMA integrity_check`** yürütülür.
- Sonuç `ok` değilse:
  - `rehearsal` durumunda prova başarısız işaretlenir.
  - `recovery execute` durumunda **otomatik geri alma tetiklenir** ve CLI **çıkış kodu `6`** döndürür.

```bash
# Kurtarma sırasında SQLite sağlık yoklaması zorunlu kıl
ure recovery execute <checkpoint-id> \
  --approve \
  --health-sqlite ./data/siparis.db
```

---

## 4. PostgreSQL Adaptörü (`PARTIAL`)

PostgreSQL kaynakları `--kind postgres` ve bağlantı dizesi (`--dsn`) ile kaydedilir:

```bash
export URE_PG_DSN="postgres://ure_backup:gizli@127.0.0.1:5432/appdb?sslmode=require"
ure resource add --id core-pg --kind postgres --path ./db-snapshots --dsn "$URE_PG_DSN"
```

### Tasarım ve Dürüst Sınırlar
- **Anlık Görüntü Yaklaşımı:** `repeatable-read` görüntüyle tüm tabloların **satırları** (bölümlenmişler dahil) ve sıra (*sequence*) değerleri alınır; `pg_dump` ve `psql` gerekmez. Tablo tanımları alınmaz: şemayı değiştiren bir göçten sonra önce geri göçü (*down migration*) çalıştırın, sonra kurtarın. Geri yükleme tek işlemde yapılır; hata olursa veritabanı eski halinde kalır.
- **Kapsam Dışı:** Tablo tanımları, indeksler, kısıtlar, roller, yetkiler, eklentiler, fonksiyonlar ve görünümler. Bunları göç betiklerinizde tutun.
- **Biçim:** `ure-pg-logical-v2`. Önceki geliştirme sürümlerinin `v1` görüntüleri veri kaybedebildiği için reddedilir; yeni checkpoint alın.
- **Meta Veri Deposu Olarak PostgreSQL:** `URE_POSTGRES_DSN` ile etkinleşir (`pgx/v5`, sıfır CGO). Kilit yalnızca aynı `.ure` dizinini kapsar; farklı sunucular birbirini beklemez.
- **Sınır:** Çok büyük veritabanlarında (yüzlerce GB/TB) mantıksal döküm yerine WAL arşivlemeli fiziksel PITR araçlarıyla (`pgBackRest`, `WAL-G`) birlikte kullanılması ve mantıksal dökümün yalnızca yapılandırma/şema/küçük-orta tablolar için tercih edilmesi önerilir.
- **Bağlantı Güvenliği:** URE, günlük ve denetim kayıtlarında `postgres://kullanici:***@host/...` şeklinde parola maskelemesi yapar.

---

## 5. S3 Uyumlu Nesne Depolama ve Object Lock (`PARTIAL`)

Uzak ve fidye yazılımına dayanıklı çoğaltma için AWS S3, **MinIO**, **Cloudflare R2** veya **Ceph RGW** ile uyumlu SigV4 HTTPS adaptörü tasarlanmıştır.

```mermaid
flowchart LR
    Local["URE Çekirdek Motoru"] --> SigV4["SigV4 HTTPS İstemcisi"]
    SigV4 --> Bucket[("S3 Uyumlu Kova (AWS S3 / MinIO / R2 / Ceph)")]
    Bucket --> Lock["S3 Object Lock (x-amz-object-lock-mode: COMPLIANCE / GOVERNANCE)"]
```

`URE_S3_ENDPOINT` ve `URE_S3_BUCKET` tanımlıysa bloklar `.ure/objects/` yerine kovaya yazılır. Manifestler, imzalar ve meta veri **yerelde kalır**; bunları ayrıca yedekleyin.

### Güvenli Object Lock Yapılandırması Önerisi
- Kova oluşturulurken **Sürümleme (*Versioning*)** ve **Object Lock** etkin olmalıdır.
- Yerel WORM saklama süresiyle (`--worm-hours`) uzak kilidi hizalamak için `URE_S3_OBJECT_LOCK_MODE` tanımlayın; URE yeniden kullanılan blokların kilidini de uzatır, kova reddederse checkpoint başarısız olur.
- IAM / erişim anahtarına asla `s3:BypassGovernanceRetention` veya `s3:DeleteBucket` yetkisi vermeyin; yalnızca gerekli `PutObject`, `GetObject`, `ListBucket` ve Object Lock için `PutObjectRetention`, `GetObjectRetention` izinlerini tanımlayın.
- S3 adaptörü yalnızca sahte sunucuyla test edildi (`PARTIAL`); üretim verisine güvenmeden önce hedef sağlayıcınızda (özellikle MinIO / R2 uyumluluk farkları açısından) tam PUT → GET → HEAD → Object Lock testi çalıştırın.

---

## 6. Docker ve Docker Compose Entegrasyonu

URE konteyner imajı sıfır-CGO statik ikili dosyayı minimal çalışma katmanında barındırır.

### Örnek `docker-compose.yml` Kullanımı

```yaml
services:
  ure:
    build: .
    container_name: ure-daemon
    restart: unless-stopped
    ports:
      - "127.0.0.1:8420:8420"
    environment:
      URE_STORAGE: /data/.ure
      URE_API_TOKEN: ${URE_API_TOKEN}
      URE_PASSPHRASE: ${URE_PASSPHRASE}
    volumes:
      - ure_store:/data
      - ./config:/workspace/config
      - ./data:/workspace/data
    command:
      - serve
      - --init
      - --addr
      - 0.0.0.0:8420
      - --token-env
      - URE_API_TOKEN
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8420/v1/healthz"]
      interval: 30s
      timeout: 5s
      retries: 3

volumes:
  ure_store:
```

### Konteyner İçinde Tek Seferlik Komut Çalıştırma

```bash
docker compose exec ure ure checkpoint create --label "docker-yedek"
docker compose exec ure ure status --json
docker compose exec ure ure audit verify
```

---

## Sıradaki Adım

Canlı veriye dokunmadan RTO ölçen izole kurtarma provalarını ve dış API yan etkilerini yöneten dağıtık Saga telafi işlemlerini öğrenmek için [09 — Kurtarma Provası ve Saga](09-kurtarma-provasi-ve-saga.md) belgesine geçin.
