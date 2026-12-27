# 03 — Mimari ve Protokol (URE v1)

[← Hızlı Başlangıç](02-hizli-baslangic.md) | [CLI Rehberi →](04-cli-rehberi.md)

Bu belge, **Universal Recovery Engine (URE) v1** protokolünün iç mimarisini, disk yerleşimini, Gear-Hash tabanlı **FastCDC** içerik tanımlı parçalama motorunu, **Merkle-DAG** içerik adresli depolama (**CAS**) tasarımını ve çift hata (*double-fault*) paradoksunu çözen **12-durumlu Write-Ahead Intent Journal (WAIJ)** atomik kurtarma durum makinesini detaylandırır.

---

## 1. Üst Düzey Bileşen Mimarisi

URE, tek bir sıfır-CGO statik sistem ikili dosyası (Go `1.24+`, modül yolu `github.com/universal-recovery-engine/ure`) içinde birbirinden kesin arayüzlerle ayrılmış katmanlardan oluşur:

```mermaid
flowchart TB
    subgraph Transport["Arayüz ve Taşıma Katmanı"]
        CLI["ure CLI (--json / metin)"]
        HTTP["HTTP REST v1 (ure serve)"]
        MCP["MCP JSON-RPC 2.0 (ure mcp serve)"]
        SDK["Gömülü Go SDK (pkg/uresdk)"]
    end

    subgraph Control["Kontrol ve Politika Düzlemi"]
        CFG["Yapılandırma ve Çalışma Alanı Kilidi"]
        POL["Politika Motoru (WORM, Onay, Oran Limiti)"]
        ENT["Patlama Yarıçapı ve Shannon Entropi Analizörü"]
    end

    subgraph Core["Çekirdek Motorlar"]
        OBS["Durum Gözlemcisi ve Kaynak Kayıt Defteri"]
        CHK["Checkpoint Motoru (FastCDC + Zstd + Merkle-DAG)"]
        CRY["Kripto Motoru (SHA-256 / BLAKE2b, Ed25519, AEAD)"]
        WAIJ["12-Durumlu WAIJ Kurtarma Orkestratörü"]
        SAGA["Dağıtık Saga Koordinatörü"]
        REH["İzole Kurtarma Provası (RTO Ölçümü)"]
        HLT["Sağlık Yoklayıcı (HTTP / TCP / SQLite)"]
        AUD["Hash-Zincirli Denetim Defteri"]
    end

    subgraph Storage["Ayrık Depolama Arayüzleri"]
        META["MetadataStore (SQLite WAL / PostgreSQL)"]
        OBJ["ObjectStore (Yerel Parçalı FS / S3 Object Lock)"]
        ADAP["ResourceAdapter (FS, SQLite, PostgreSQL)"]
    end

    Transport --> CFG --> POL --> ENT
    ENT --> OBS & CHK & WAIJ & SAGA & REH
    CHK --> CRY --> OBJ
    CHK --> META
    WAIJ --> CRY & HLT & ADAP & META
    SAGA --> WAIJ & META
    REH --> CRY & HLT
    POL & CHK & WAIJ & SAGA & REH --> AUD --> META
```

---

## 2. Kanonik URE v1 Depolama Yerleşimi

Varsayılan depolama dizini `./.ure` yoludur (`--storage <dir>` veya `URE_STORAGE` ortam değişkeni ile değiştirilir). Dizin yapısı dilden bağımsızdır; gelecekteki ikincil motor uygulamaları (ör. Rust) aynı yapıyı doğrudan okuyabilir:

```text
<storage>/
├── config.json                               # Çalışma alanı ayarları (hash, cipher, compression, policy)
├── api.token                                 # 0600 izinli otomatik üretilmiş 256-bit hex Bearer token
├── workspace.lock                            # PID ve zaman damgalı münhasır işlem kilidi
├── metadata.db                               # SQLite WAL meta veri veritabanı (modernc.org/sqlite)
├── objects/
│   └── <algo>/                               # sha256 veya blake2b-256
│       └── <2hex>/                           # İlk 2 hex karakter (dizin yelpazesi)
│           └── <2hex>/                       # Sonraki 2 hex karakter
│               └── <digest>                  # Zstd sıkıştırılmış (+ isteğe bağlı AEAD şifreli) blok
├── manifests/
│   ├── <checkpoint_id>.json                  # Kanonik sıralı Merkle-DAG manifesti
│   └── <checkpoint_id>.sig                   # İsteğe bağlı ayrık Ed25519 imzası
├── staging/
│   └── <op_id>/                              # İki aşamalı kurtarma hazırlama çalışma alanı
├── journal/
│   └── <op_id>.json                          # WAIJ kalıcı çökme-kurtarma niyet günlüğü
└── keys/
    ├── ed25519.key                           # Özel imza anahtarı (strict permissions!)
    └── ed25519.pub                           # Açık doğrulama anahtarı
```

### İki Katmanlı Yelpaze (*Sharding*) Mantığı

`<algo>/<2hex>/<2hex>/<digest>` yerleşimi tek bir dizinde milyonlarca dosya oluşmasını önleyerek (256 × 256 = 65.536 alt kova) NTFS, ext4 ve APFS dosya sistemlerinde `O(1)` nesne arama performansını korur.

---

## 3. Gear-Hash FastCDC Parçalama ve Merkle-DAG CAS

### Neden Tam Dosya Özeti (*Whole-File Hashing*) Yetersizdir?

Klasik tam dosya içerik adreslemesinde `4 GiB` boyutundaki bir SQLite veritabanının yalnızca tek bir `4 KiB` sayfası değiştiğinde tüm dosya için farklı bir SHA-256 özeti üretilir ve depoda ikinci bir `4 GiB` kopya oluşur.

**FastCDC (Content-Defined Chunking)** ise kesim sınırlarını sabit bayt aralıklarıyla değil, verinin kendi kayan özetiyle (*rolling Gear-hash*) belirler. Dosyanın başına birkaç bayt eklense bile (*insertion shift problem*) sonraki blokların sınırları yeniden senkronize olur ve değişmeyen blokların tamamı CAS deposunda tekilleştirilir.

### URE v1 Parçalama Parametreleri

| Parametre | Değer | Mühendislik Gerekçesi |
|---|---|---|
| Tek Blok Eşiği | `< 64 KiB` | Küçük yapılandırma ve kaynak dosyaları ek manifest yükü olmadan tek blokta saklanır |
| Minimum Parça Boyutu (`min`) | `16 KiB` | Aşırı küçük blok patlamasını ve meta veri şişkinliğini önler |
| Hedef Ortalama Boyut (`avg`) | `64 KiB` | Tekilleştirme oranı ile bellek/dizin yükü arasındaki en uygun denge |
| Maksimum Parça Boyutu (`max`) | `256 KiB` | Yüksek entropili veya tekrarlamayan verilerde üst sınır garantisi |
| Bellek Karmaşıklığı | `O(chunk_size)` | Çok gigabaytlık dosyalar sınırsız RAM tüketmeden akış (*streaming*) halinde işlenir |
| Özet Algoritması | `sha256` / `blake2b-256` | Hash çevikliği (*cryptographic hash agility*); her ikisi de 256-bit çarpışma direnci sunar |
| Sıkıştırma | `zstd` / `none` | Blok başına şeffaf sıkıştırma; sıkışmayan veride (`size >= raw`) ham içerik saklanır |

### Akış Hattı (*Ingestion Pipeline*)

```mermaid
flowchart LR
    File["Kaynak Dosya Akışı"] --> Size{"Boyut < 64 KiB?"}
    Size -->|"Evet"| Single["Tek Blok"]
    Size -->|"Hayır"| Gear["Gear-Hash FastCDC (16–256 KiB)"]
    Single & Gear --> Hash["İçerik Özeti (SHA-256 / BLAKE2b-256)"]
    Hash --> Exists{"CAS'ta Mevcut mu?"}
    Exists -->|"Evet (O(1) Tekilleştirme)"| Ref["Sadece Manifest Referansı Ekle"]
    Exists -->|"Hayır"| Zstd["Zstd Sıkıştırma"]
    Zstd --> AEAD["İsteğe Bağlı Zarf AEAD (DEK + AAD)"]
    AEAD --> Write["Atomik Temp Write + Sync + Rename"]
    Write --> Ref
    Ref --> Tree["Kanonik Sıralı Merkle Manifesti (.json)"]
```

### Kanonik Merkle-DAG Manifest Yapısı

Her checkpoint manifesti deterministik biçimde (yollar sözlük sırasıyla, JSON alanları tutarlı sıralamayla) serileştirilir. Böylece iki farklı makinede aynı içerikten üretilen manifestler birebir aynı özeti verir ve Ed25519 imzalama/doğrulama kırılmaz.

Örnek kavramsal manifest özeti:

```json
{
  "schema_version": "ure.manifest/v1",
  "checkpoint_id": "cp_20261227_002500_a1b2c3",
  "parent_id": "cp_20261226_180000_9z8y7x",
  "created_at": "2026-12-27T00:25:00Z",
  "hash_algorithm": "blake2b-256",
  "label": "v2-gecis-oncesi",
  "tags": { "env": "prod" },
  "resources": [
    {
      "id": "app-config",
      "kind": "directory",
      "root_path": "./config",
      "entries": [
        {
          "path": "app.yaml",
          "mode": "0644",
          "size": 148,
          "entropy": 4.21,
          "chunks": [
            { "offset": 0, "length": 148, "digest": "blake2b-256:..." }
          ]
        }
      ]
    }
  ],
  "merkle_root": "blake2b-256:..."
}
```

### Artımlı Soy Ağacı (*Parent-Linked Lineage*) ve Hızlı Fark

Yeni bir checkpoint `--parent <id>` ile veya son checkpoint'e bağlanarak oluşturulduğunda:
- Değişmeyen bloklar CAS'ta yeniden yazılmaz (`O(1)` referans).
- İki checkpoint arasındaki yapısal fark (`ure checkpoint diff <base> <target|working>`) dosya ağacı ve blok özetleri üzerinden `O(değişen_yollar)` karmaşıklığıyla hesaplanır.
- Ek olarak her giriş için **Shannon entropi farkı (`ΔH`)** raporlanarak gizli şifreleme anomalileri görünür kılınır.

---

## 4. Çift Hata Paradoksu ve 12-Durumlu WAIJ Kurtarma Makinesi

### Çözülen Temel Kusur (*Torn-Recovery Paradox*)

Naif kurtarma araçları dosyaları doğrudan canlı dizin üzerine açar. Kurtarma işleminin tam ortasında güç kesintisi veya `SIGKILL` meydana gelirse hedef dizin yarısı eski, yarısı yeni **yırtılmış durum (*torn state*)** içinde kalır. Kullanıcı kurtarmayı tekrar başlattığında ise araç bu bozuk durumu "kurtarma öncesi yedek" olarak kaydedip temiz geçmişi kirletebilir.

URE bu sorunu **12-durumlu Write-Ahead Intent Journal (WAIJ)** ve **iki aşamalı hazırlama (*two-phase staged swap*)** mimarisiyle çözer:

1. Canlı hedefe tek bir bayt bile yazılmadan önce tüm bloklar `.ure/staging/<op_id>/` altında birleştirilir.
2. Hazırlanan her dosyanın kriptografik özeti manifestle yeniden karşılaştırılır.
3. Kurtarma öncesinde sabitlenmiş bir `pre_recovery_checkpoint_id` kaydedilir (böylece yeniden deneme bozuk durumu baz almaz).
4. Her durum geçişi, hedef mutasyondan **önce** `.ure/journal/<op_id>.json` dosyasına kalıcı olarak (`fsync`) yazılır.

### 12 Durumlu WAIJ Durum Diyagramı

```mermaid
stateDiagram-v2
    [*] --> INIT
    INIT --> VALIDATING_POLICY : "İstek alındı, WAIJ açıldı"
    VALIDATING_POLICY --> QUARANTINED : "Politika / WORM / Onay ihlali"
    VALIDATING_POLICY --> VERIFYING_MANIFEST : "Politika geçti"
    VERIFYING_MANIFEST --> QUARANTINED : "İmza veya şema hatası"
    VERIFYING_MANIFEST --> CREATING_SAFETY_CHECKPOINT : "Manifest doğrulandı"
    CREATING_SAFETY_CHECKPOINT --> STAGING_CHUNKS : "Güvenlik noktası sabitlendi"
    STAGING_CHUNKS --> QUARANTINED : "Eksik / bozuk CAS bloğu"
    STAGING_CHUNKS --> VERIFYING_STAGED : "Staging tamamlandı"
    VERIFYING_STAGED --> QUARANTINED : "Staging hash uyuşmazlığı"
    VERIFYING_STAGED --> ATOMIC_SWAPPING : "Tüm bloklar doğrulandı"
    ATOMIC_SWAPPING --> PROBING_HEALTH : "Hedef değiştirme tamamlandı"
    ATOMIC_SWAPPING --> ROLLING_BACK : "G/Ç veya kilit hatası"
    PROBING_HEALTH --> COMMITTED : "Tüm sağlık yoklamaları geçti"
    PROBING_HEALTH --> ROLLING_BACK : "Zorunlu sağlık kontrolü başarısız"
    ROLLING_BACK --> ROLLED_BACK : "Güvenlik noktasına dönüldü"
    ROLLING_BACK --> QUARANTINED : "Kritik geri alma hatası (müdahale gerekli)"
    COMMITTED --> [*]
    ROLLED_BACK --> [*]
    QUARANTINED --> [*]
```

### Her Durumun Sözleşmesi

| # | Durum | Canlı Hedef Değişti mi? | Çökme (`SIGKILL`) Halinde `ure doctor --heal` Davranışı |
|---|---|---|---|
| 1 | `INIT` | Hayır | İşlemi iptal et, boş günlük kaydını kapat |
| 2 | `VALIDATING_POLICY` | Hayır | İşlemi güvenle iptal et |
| 3 | `VERIFYING_MANIFEST` | Hayır | İşlemi güvenle iptal et |
| 4 | `CREATING_SAFETY_CHECKPOINT` | Hayır | Tamamlanmamış güvenlik noktasını işaretle, işlemi iptal et |
| 5 | `STAGING_CHUNKS` | Hayır | `.ure/staging/<op_id>/` artıklarını temizle; canlı hedef dokunulmamıştır |
| 6 | `VERIFYING_STAGED` | Hayır | `.ure/staging/<op_id>/` artıklarını temizle |
| 7 | `ATOMIC_SWAPPING` | **Kısmen/Evet** | Sabitlenmiş `pre_recovery_checkpoint_id` üzerinden deterministik geri alma başlat |
| 8 | `PROBING_HEALTH` | Evet | Sağlık yoklamalarını yeniden koştur veya güvenlik noktasına geri al |
| 9 | `COMMITTED` | Evet (Doğrulandı) | Artık staging alanını temizle, başarı durumunu koru |
| 10 | `ROLLING_BACK` | **Geri alınıyor** | Kaldığı adımdan idempotent biçimde `ROLLED_BACK` durumuna tamamla |
| 11 | `ROLLED_BACK` | Hayır (Eski haline döndü) | Staging temizliğini tamamla |
| 12 | `QUARANTINED` | İnceleme bekliyor | Otomatik mutasyon yapma; denetim kaydıyla operatöre raporla |

---

## 5. Ayrık Meta Veri ve Nesne Depolama Katmanı

URE, meta veri dizinlemesi (`MetadataStore`) ile değişmez blok saklamasını (`ObjectStore`) birbirinden tamamen ayırır:

- **`MetadataStore`:** Checkpoint kayıtları, kaynak tanımları, etiketler, WORM son kullanma zamanları, Saga işlem durumları ve hash-zincirli denetim kayıtlarını tutar.
  - *Varsayılan:* `modernc.org/sqlite` (WAL modu, yabancı anahtar kısıtları, `busy_timeout`, sıfır CGO).
  - *Çok düğümlü seçenek:* PostgreSQL (`pgx/v5`) arayüzü.
- **`ObjectStore`:** Yalnızca değişmez, sıkıştırılmış ve isteğe bağlı şifrelenmiş içerik adresli blokları tutar (`PUT`, `GET`, `HEAD`, `DELETE`).
  - *Varsayılan:* Yerel parçalı dosya sistemi (`.ure/objects/<algo>/<2hex>/<2hex>/<digest>`).
  - *Uzak seçenek:* S3 uyumlu SigV4 HTTPS adaptörü (AWS S3, MinIO, Cloudflare R2, Ceph RGW + Object Lock başlıkları).

Bu ayrım sayesinde `ure gc` çöp toplama işlemi, meta veri deposundaki tüm aktif checkpoint manifestlerini tarayıp (*mark*) hiçbir manifestin işaret etmediği yetim CAS bloklarını güvenli biçimde temizler (*sweep*). WORM kilidi aktif olan checkpoint'lerin blokları asla silinemez.

---

## 6. Eşzamanlılık ve Kilitleme Modeli

URE, aynı depolama dizini üzerinde yıkıcı yarış koşullarını (*race conditions*) önlemek için `.ure/workspace.lock` atomik kilit dosyasını kullanır:
- Kilit dosyası oluşturan sürecin **PID** ve **zaman damgasını** taşır.
- Başka bir mutasyon işlemi (checkpoint oluşturma, GC, kurtarma, politika güncelleme) aynı anda çalışmaya kalkarsa hemen **çıkış kodu `7` (`ERR_LOCKED`)** döner.
- Bir süreç aniden öldüğünde kalan bayat kilit (*stale lock*) `ure doctor --heal` tarafından PID canlılık kontrolüyle güvenle temizlenir.

---

## Sıradaki Adım

Tüm `ure` komutlarını, global bayrakları, JSON otomasyon şemalarını ve `0..7` çıkış kodlarını incelemek için [04 — CLI Rehberi](04-cli-rehberi.md) belgesine geçin.
