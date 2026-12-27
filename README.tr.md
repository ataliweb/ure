# Universal Recovery Engine (URE)

[English](README.md) | **Türkçe**

> **Görev kritik uygulamalar, veritabanı geçişleri, CI/CD hatları ve otonom yapay zeka ajanları için deterministik durum yakalama, FastCDC Merkle-DAG tekilleştirme, çökmeye dayanıklı 12-durumlu atomik kurtarma, dağıtık Saga orkestrasyonu ve fidye yazılımına dirençli altyapı.**

[![Sürüm](https://img.shields.io/badge/sürüm-0.1.0-0ea5e9.svg)](CHANGELOG.md)
[![Protokol](https://img.shields.io/badge/protokol-URE%20v1-6366f1.svg)](docs/tr/03-mimari-ve-protokol.md)
[![Lisans](https://img.shields.io/badge/lisans-Apache%202.0-10b981.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26%2B%20(CGO__ENABLED%3D0)-00ADD8.svg)](Makefile)
[![MCP](https://img.shields.io/badge/MCP-JSON--RPC%202.0-f59e0b.svg)](docs/tr/06-yapay-zeka-ajan-korumasi-mcp.md)
[![Dil](https://img.shields.io/badge/dokümantasyon-TR%20%7C%20EN-1e293b.svg)](docs/tr/INDEX.md)

**Universal Recovery Engine (URE)**; yazılım sistemlerinin kritik durumlarını (dosya sistemleri, yapılandırma dizinleri, SQLite/PostgreSQL veritabanları ve mantıksal kaynaklar) kriptografik olarak doğrulanan, tekilleştirilmiş ve geri alınabilir kontrol noktalarına (*checkpoint*) dönüştüren açık kaynaklı, kendi barındırdığınız (*self-hosted*) ve dilden bağımsız bir kurtarma motorudur.

Bulut bağımlılığı, zorunlu SaaS hesabı, gizli telemetri veya tescilli kontrol düzlemi içermez. Geliştirici dizüstü bilgisayarlarında, izole (*air-gapped*) veri merkezlerinde, konteynerlerde ve özel bulutlarda %100 yerel olarak çalışır.

---

## İçindekiler

- [Neden Universal Recovery Engine?](#neden-universal-recovery-engine)
- [v0.1.0 Temel Yetenekler Tablosu](#v010-temel-yetenekler-tablosu)
- [Sistem Mimarisi](#sistem-mimarisi)
- [Dürüst Özellik Durum Matrisi](#dürüst-özellik-durum-matrisi)
- [Hızlı Kurulum](#hızlı-kurulum)
- [60 Saniyede Hızlı Başlangıç](#60-saniyede-hızlı-başlangıç)
  - [CLI Kullanımı](#cli-kullanımı)
  - [Python SDK](#python-sdk)
  - [TypeScript / Node.js SDK](#typescript--nodejs-sdk)
  - [PHP 8.1+ SDK](#php-81-sdk)
  - [Go SDK](#go-sdk)
  - [Docker ile Çalıştırma](#docker-ile-çalıştırma)
  - [Yapay Zeka Ajanı MCP Yapılandırması](#yapay-zeka-ajanı-mcp-yapılandırması)
- [Dokümantasyon Haritası (Türkçe ve İngilizce)](#dokümantasyon-haritası-türkçe-ve-i̇ngilizce)
- [Güvenlik Uyarısı](#güvenlik-uyarısı)
- [Katkı Sağlama ve Lisans](#katkı-sağlama-ve-lisans)

---

## Neden Universal Recovery Engine?

Modern üretim ortamlarında veri ve durum kaybı nadiren yalnızca disk arızasından kaynaklanır. Asıl yıkıcı olaylar çoğunlukla **hatalı dağıtımlar**, **yarıda kesilen şema geçişleri (migration)**, **bozulan yapılandırmalar**, **fidye yazılımları** ve **yüksek hızlı otonom yapay zeka kodlama ajanlarının istenmeyen toplu değişiklikleridir**.

Geleneksel araçlar bu problemi parça parça çözmeye çalışır ancak kritik boşluklar bırakır:

| Yaklaşım | Sınırlılık | URE'nin Çözümü |
|---|---|---|
| **Git / Sürüm Kontrolü** | İkili dosyalar, canlı SQLite/PostgreSQL veritabanları, izinler ve büyük artefaktlar için tasarlanmamıştır. | FastCDC içerik tanımlı parçalama, çevrimiçi veritabanı adaptörleri ve dosya meta veri koruması. |
| **Klasik Yedekleme Scriptleri** | Kurtarma sırasında süreç çökerse (`SIGKILL`, güç kesintisi) hedef dizin yarı eski/yarı yeni (*torn state*) bozulur. | 12-durumlu **Write-Ahead Intent Journal (WAIJ)** ve iki aşamalı izole hazırlama (*staging*) + atomik değiştirme (*swap*). |
| **Tam Dosya Hash Depolama** | Çok gigabaytlık bir dosyada 1 baytlık değişiklik bile tüm dosyanın yeniden saklanmasına yol açar. | Gear-Hash **FastCDC** (16 KiB – 256 KiB) + **Merkle-DAG** CAS + **Zstd** sıkıştırma ile blok düzeyinde tekilleştirme. |
| **Doğrulanmamış Yedekler** | Çoğu yedek ancak gerçek felaket anında denendiğinde bozuk olduğu fark edilir. | Canlı veriye dokunmayan **İzole Kurtarma Provası (*Recovery Rehearsal*)**, RTO ölçümü ve otomatik sağlık yoklaması. |
| **Ajan Güvenliği İçin LLM Kullanımı** | Bir yapay zeka ajanını başka bir yapay zeka ile denetlemek deterministik değildir. | Sıfır LLM bağımlı **Policy-as-Code**, **Shannon Entropi (`ΔH`)** patlama yarıçapı analizi ve yerleşik **MCP sunucusu**. |
| **Dağıtık Yan Etkiler** | Ödeme API'leri veya e-posta gönderimleri yerel dosya geri almasıyla sihirli biçimde geri alınamaz. | İdempotent anahtarlı **Dağıtık Saga İşlemleri** ve ters sırada çalışan telafi edici işlemler (*compensating transactions*). |

> [!IMPORTANT]
> URE sihirli bir "her şeyi geri sar" aracı değildir. Yerel dosya sistemi atomik değiştirme sınırlarını, veritabanı anlık görüntü tutarlılığını ve dış servisler için Saga telafi modelini açık ve dürüst biçimde birbirinden ayırır. Ayrıntılar için [Genel Bakış ve Dürüst Sınırlar](docs/tr/01-genel-bakis.md) belgesini inceleyin.

---

## v0.1.0 Temel Yetenekler Tablosu

| Katman | Yetenek | Teknik Detay |
|---|---|---|
| **Depolama ve Tekilleştirme** | FastCDC Merkle-DAG CAS | Gear-Hash değişken boyutlu parçalama (`64 KiB` altı tek parça; `>= 64 KiB` için `16 KiB..256 KiB`, ort. `64 KiB`), `sha256` ve `blake2b-256` hash çevikliği |
| **Sıkıştırma** | Şeffaf Zstd Sıkıştırma | `klauspost/compress/zstd` ile düşük gecikmeli, sıkıştırılabilirlik duyarlı (`zstd` / `none`) blok sıkıştırma |
| **Gizlilik** | Zarf (*Envelope*) AEAD Şifreleme | **Argon2id** KDF (veya harici KEK) ile sarılmış nesne başına rastgele 256-bit DEK; **AES-256-GCM** ve **XChaCha20-Poly1305** |
| **Özgünlük** | Dijital Manifest İmzalama | Kanonik Merkle manifestleri üzerinde ayrık **Ed25519** imza (`ure keygen`, `--sign-key`, `require_signed` politikası) |
| **Çökmeye Dayanıklılık** | 12-Durumlu WAIJ Kurtarma | `.ure/journal/<op_id>.json` günlüğü, `.ure/staging/<op_id>/` hazırlama alanı, sabitlenmiş güvenlik kontrol noktası ve `ure doctor --heal` |
| **Sağlık ve Otomatik Geri Alma** | Kurtarma Sonrası Yoklama | `http`, `tcp`, `sqlite` (`PRAGMA integrity_check`) doğrulamaları; herhangi bir zorunlu kontrol başarısız olursa otomatik geri alma (çıkış kodu `6`) |
| **Doğrulama** | İzole Kurtarma Provası | Geçici kum havuzuna geri yükleme, tam kriptografik doğrulama, sağlık kontrolü, ampirik RTO/verim ölçümü ve otomatik temizlik |
| **Dağıtık İşlemler** | Saga ve Telafi Orkestrasyonu | `tx begin`, sıralı `tx compensate` (`http`, `file_delete`, `sql`), idempotency anahtarı, `tx commit` ve ters sırada `tx abort` |
| **Fidye Yazılımı Kalkanı** | WORM ve Shannon Entropi (`ΔH`) | `--worm-hours` değiştirilemez saklama kilitleri, `ΔH` entropi sıçrama sensörü, `immutable-glob` koruması ve S3 Object Lock başlıkları |
| **Denetim ve Gözlemlenebilirlik** | Hash-Zincirli Denetim Defteri | Değiştirildiği matematiksel olarak saptanan (`ure audit verify`) ekleme-only günlük, JSONL dışa aktarım ve `/v1/metrics` Prometheus çıkışı |
| **Yapay Zeka Ajan Güvenliği** | MCP Sunucusu ve Ajan Kalkanı | Stdio üzerinden JSON-RPC 2.0 `ure mcp serve` (11 araç) ve `ure agent guard` ile politika tabanlı otomatik geri alma |
| **Taşınabilirlik** | Sıfır-CGO Statik İkili Dosya | Go 1.26+ (`CGO_ENABLED=0`), saf Go SQLite (`modernc.org/sqlite`), `pgx/v5`, Windows/Linux/macOS çapraz derleme |

---

## Sistem Mimarisi

```mermaid
flowchart TB
    subgraph Istemciler["İstemciler ve Entegrasyonlar"]
        CLI["ure CLI (JSON / İnsan Okunur)"]
        PY["Python 3.10+ SDK"]
        TS["TypeScript / Node.js 20+ SDK"]
        PHP["PHP 8.1+ SDK"]
        GO["Go SDK (pkg/uresdk)"]
        MCP["Yapay Zeka Ajanları (MCP stdio)"]
    end

    subgraph Cekirdek["URE Çekirdek Motoru (URE v1 Protokolü)"]
        API["Kimlik Doğrulamalı HTTP v1 / CLI IPC / MCP Yönlendirici"]
        POL["Politika ve Patlama Yarıçapı Kalkanı (WORM, Entropi ΔH)"]
        OBS["Durum Gözlemcisi ve Açık Kaynak Kayıt Defteri"]
        CHK["Checkpoint Motoru (FastCDC + Merkle-DAG + Zstd)"]
        ORC["12-Durumlu WAIJ Kurtarma Orkestratörü ve Saga"]
        INT["Bütünlük ve Kripto Motoru (SHA-256 / BLAKE2b, Ed25519, AEAD)"]
        HLT["Sağlık Değerlendiricisi ve Otomatik Geri Alma"]
        REH["İzole Kurtarma Provası ve RTO Hesaplayıcısı"]
        AUD["Hash-Zincirli Denetim Defteri ve Prometheus Metrikleri"]
    end

    subgraph Depolama["Ayrık Depolama ve Kaynak Adaptörleri"]
        META[("Meta Veri Deposu: metadata.db (SQLite WAL) / PostgreSQL")]
        CAS[("Nesne CAS: Yerel Parçalı FS / S3 Object Lock")]
        RES[("Korunan Hedefler: Dosya Sistemi, SQLite, PostgreSQL")]
    end

    Istemciler --> API
    API --> POL
    POL --> OBS
    POL --> CHK
    POL --> ORC
    POL --> REH
    CHK --> INT
    INT --> CAS
    CHK --> META
    ORC --> INT
    ORC --> HLT
    ORC --> RES
    ORC --> META
    REH --> INT
    REH --> HLT
    POL --> AUD
    CHK --> AUD
    ORC --> AUD
    REH --> AUD
    AUD --> META
```

---

## Dürüst Özellik Durum Matrisi

URE geliştirme ilkesi gereği yalnızca uygulaması ve otomatik testleri bulunan yetenekler `COMPLETE` olarak raporlanır. Her bileşenin `v0.1.0` kapsamındaki dürüst durumu aşağıdadır:

| Bileşen / Yetenek | Durum | Kapsam ve Açık Sınırlar |
|---|---|---|
| FastCDC Gear-Hash Parçalama & Merkle-DAG CAS | `COMPLETE` | `<64 KiB` tek blok, `>=64 KiB` için `16 KiB..256 KiB` değişken blok, `sha256` ve `blake2b-256` desteği |
| Zstd Sıkıştırma ve Mark-and-Sweep GC (`ure gc`) | `COMPLETE` | Referans verilmeyen blokların güvenli temizliği; `--dry-run` önizleme modu |
| Zarf AEAD Şifreleme (AES-256-GCM / XChaCha20-Poly1305) | `COMPLETE` | Argon2id KDF ve nesne başına DEK; harici KMS entegrasyonu ortam değişkeni/dosya kancası ile sınırlı |
| Ed25519 Manifest İmzalama & Hash-Zincirli Denetim Defteri | `COMPLETE` | `ure keygen`, ayrık `.sig` doğrulaması ve `ure audit verify` zincir bütünlüğü kontrolü |
| 12-Durumlu WAIJ Atomik Kurtarma & `ure doctor --heal` | `COMPLETE` | Her dosya hedefinin yanına kopyalanıp atomik olarak yeniden adlandırılır (`.ure` başka diskte olabilir); çok dosyalı kurtarma günlüklüdür, tek bir atomik adım değildir |
| Sağlık Kontrolleri (`http`, `tcp`, `sqlite`) & Otomatik Geri Alma | `COMPLETE` | Başarısız zorunlu yoklamada sabitlenmiş güvenlik kontrol noktasına otomatik dönüş (çıkış kodu `6`) |
| İzole Kurtarma Provası (`ure recovery rehearsal`) | `COMPLETE` | Geçici kum havuzunda tam geri yükleme, kriptografik doğrulama, sağlık kontrolü ve RTO ölçümü |
| Yerel Dosya Sistemi & SQLite Çevrimiçi Yedekleme Adaptörü | `COMPLETE` | Kanonik yol sınırlaması, symlink kaçış reddi ve `PRAGMA integrity_check` doğrulaması |
| WORM Saklama Kilitleri & Shannon Entropi (`ΔH`) Kalkanı | `COMPLETE` | Yerel politika düzeyinde silme engeli ve entropi sıçrama tespiti; çekirdek (*kernel*) immutable bitleri işletim sistemine bağlıdır |
| HTTP REST v1 (`ure serve`), Bearer Token & Prometheus `/v1/metrics` | `COMPLETE` | Varsayılan `127.0.0.1:8420` bağlantısı, otomatik `0600` `api.token` üretimi ve isteğe bağlı TLS |
| Gömülü MCP Sunucusu (`ure mcp serve`) & `ure agent guard` | `COMPLETE` | Stdio üzerinden JSON-RPC 2.0, 11 standart araç ve deterministik patlama yarıçapı koruması |
| SDK'lar: Python, TypeScript/Node.js, Go | `COMPLETE` | Python sıfır zorunlu dış bağımlılık; CLI-IPC ve HTTP çift taşıma desteği |
| PHP 8.1+ SDK | `PARTIAL` | Uygulama tam; PHPUnit yalnızca GitHub Actions üzerinde çalışır |
| Dağıtık Saga & Telafi İşlemleri (`tx begin/compensate/commit/abort`) | `COMPLETE` | `http`, `file_delete` ve `sql` telafi adımları desteklenir; çoklu düğüm dağıtık kilit konsensüsü (Raft/etcd) v0.1.0 kapsamı dışındadır |
| PostgreSQL Mantıksal Anlık Görüntü & Meta Veri Adaptörü | `PARTIAL` | Satırlar ve sıra (*sequence*) değerleri yedeklenir, tablo tanımları (DDL) yedeklenmez; testleri yalnızca CI'da PostgreSQL 16 ile çalışır |
| S3 Uyumlu Depolama & Object Lock (AWS S3, MinIO, R2) | `PARTIAL` | SigV4 HTTPS adaptörü yalnızca sahte (*mock*) sunucuyla test edildi; üretim öncesi hedef S3 sağlayıcısında uçtan uca doğrulama önerilir |
| İkincil Rust Motor Uygulaması | `PLANNED` | Henüz yok; URE v1 tel ve depolama protokolü dilden bağımsız tanımlanmıştır; referans motor Go 1.26+ ile derlenir |

> [!NOTE]
> Tek bir dizüstü bilgisayarda alınan ölçümler [README.md](README.md#reproducible-benchmarks) içindedir. Kendi donanımınızda doğrulanmış verim (MB/s), tekilleştirme oranı ve gecikme metriklerini almak için `go test -bench=. -benchmem ./...` komutunu çalıştırın.

---

## Hızlı Kurulum

### Kaynaktan Derleme (Sıfır-CGO Statik İkili Dosya)

Go 1.26+ yüklü herhangi bir Windows, Linux veya macOS makinede harici C/C++ derleyicisi gerekmeden tek bir statik ikili dosya üretebilirsiniz:

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure

# Linux / macOS
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ure ./cmd/ure
./bin/ure version
```

```powershell
# Windows (PowerShell 5.1+ / 7+)
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o bin\ure.exe .\cmd\ure
.\bin\ure.exe version
```

Alternatif kurulum yöntemleri (Docker, paket yöneticileri ve servis kurulumu) için [Hızlı Başlangıç Kılavuzu](docs/tr/02-hizli-baslangic.md) sayfasına bakın.

---

## 60 Saniyede Hızlı Başlangıç

### CLI Kullanımı

```bash
# 1. Şifrelemeli ve BLAKE2b-256 özetli bir çalışma alanı başlat
export URE_PASSPHRASE="cok-guclu-bir-parola-buraya"
ure init --storage ./.ure --hash blake2b-256 --cipher aes-256-gcm --compression zstd --retain-count 20

# 2. İmzalama anahtar çifti oluştur (ed25519.key / ed25519.pub)
ure keygen --out-dir ./.ure/keys

# 3. Korunacak kaynakları açıkça kaydet
ure resource add --id app-config --kind directory --path ./config --exclude "*.tmp"
ure resource add --id app-db --kind sqlite --path ./data/app.db

# 4. İmzalı ve 24 saat WORM kilitli bir kontrol noktası al
ure checkpoint create --label "v2-gecis-oncesi" --tag env=prod --sign-key ./.ure/keys/ed25519.key --worm-hours 24

# 5. Bütünlüğü doğrula ve canlı veriye dokunmadan kurtarma provası yap
ure checkpoint verify <checkpoint-id> --pub-key ./.ure/keys/ed25519.pub
ure recovery rehearsal <checkpoint-id> --health-sqlite ./data/app.db

# 6. Riskli değişiklik sonrası farkı gör ve gerekiyorsa kurtarmayı çalıştır
ure checkpoint diff <checkpoint-id> working
ure recovery plan <checkpoint-id>
ure recovery execute <checkpoint-id> --approve --health-http http://127.0.0.1:8080/healthz

# 7. Hash-zincirli denetim defterini doğrula
ure audit verify
```

Otomasyon ve CI/CD betikleri için tüm komutlar `--json` bayrağını kabul eder ve deterministik `0..7` çıkış kodları üretir. Ayrıntılar için [CLI Rehberi](docs/tr/04-cli-rehberi.md) belgesine bakın.

### Python SDK

Sıfır zorunlu üçüncü taraf bağımlılıkla Python 3.10+ (`sdks/python/`):

```python
import asyncio
from ure import AsyncRecoveryEngine


async def guvenli_guncelleme() -> None:
    async with AsyncRecoveryEngine(storage="./.ure") as engine:
        await engine.initialize()
        await engine.register_resource(
            resource_id="app-config",
            kind="directory",
            path="./config",
        )

        async with engine.transaction(label="before-v2-upgrade") as tx:
            # Riskli yapılandırma veya şema değişikliğini burada uygulayın
            report = await engine.verify(tx.checkpoint_id)
            if not report.valid:
                raise RuntimeError("Kontrol noktası bütünlük doğrulaması başarısız!")
            # Blok hatasız biterse işlem commit edilir; istisna fırlatılırsa
            # iki aşamalı atomik kurtarma ve kayıtlı telafiler otomatik tetiklenir.


if __name__ == "__main__":
    asyncio.run(guvenli_guncelleme())
```

### TypeScript / Node.js SDK

Node.js 20+ tam tip tanımlı SDK (`sdks/typescript/`):

```typescript
import { RecoveryEngine } from "@universal-recovery-engine/sdk";

async function main(): Promise<void> {
  const engine = new RecoveryEngine({ storage: "./.ure" });
  try {
    await engine.initialize();
    await engine.registerResource({
      id: "app-config",
      kind: "directory",
      path: "./config",
    });

    const cp = await engine.checkpoint("deploy-oncesi", { tags: { env: "staging" } });
    const verification = await engine.verify(cp.id);
    if (!verification.valid) {
      throw new Error(`Bütünlük doğrulaması başarısız: ${cp.id}`);
    }

    const rehearsal = await engine.rehearsal(cp.id);
    console.log("İzole prova RTO (ms):", rehearsal.rtoMs);
  } finally {
    await engine.close();
  }
}

void main();
```

### PHP 8.1+ SDK

PSR-4 uyumlu Composer paketi (`sdks/php/`):

```php
<?php

declare(strict_types=1);

use Ure\RecoveryEngine;

$engine = new RecoveryEngine(storage: './.ure');
try {
    $engine->initialize();
    $engine->registerResource(
        id: 'app-config',
        kind: 'directory',
        path: './config',
    );

    $tx = $engine->beginTransaction(label: 'schema-migration', idempotencyKey: 'mig-' . date('YmdHis'));
    try {
        // Değişiklikleri uygula...
        $tx->commit();
    } catch (\Throwable $e) {
        $tx->abort(approve: true);
        throw $e;
    }
} finally {
    $engine->close();
}
```

### Go SDK

Yerel ve HTTP uzak istemcili Go paketi (`pkg/uresdk/`):

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/universal-recovery-engine/ure/pkg/uresdk"
)

func main() {
	ctx := context.Background()

	// Var olan çalışma alanı için: uresdk.OpenLocal(ctx, "./.ure")
	// Uzak servis için: uresdk.NewHTTPClient("http://127.0.0.1:8420", token)
	client, err := uresdk.InitLocal(ctx, uresdk.InitOptions{StorageDir: "./.ure"})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	if _, err := client.RegisterResource(ctx, uresdk.Resource{ID: "app-config", Kind: "directory", Path: "./config"}); err != nil {
		log.Fatal(err)
	}

	chk, err := client.CreateCheckpoint(ctx, uresdk.CheckpointRequest{Label: "go-sdk-snapshot"})
	if err != nil {
		log.Fatal(err)
	}

	rep, err := client.Rehearse(ctx, uresdk.RehearseRequest{CheckpointID: chk.ID})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Checkpoint: %s | Prova geçti: %v | RTO: %d ms\n", chk.ID, rep.Passed, rep.MeasuredRTOMS)
}
```

### Docker ile Çalıştırma

```bash
docker build -t ure:0.1.0 .
docker run --rm -p 127.0.0.1:8420:8420 \
  -e URE_API_TOKEN="uretim-icin-guclu-bearer-token" \
  -v ure_data:/data \
  -v "$(pwd)/data:/workspace/data" \
  ure:0.1.0 serve --init --addr 0.0.0.0:8420 --token-env URE_API_TOKEN
```

> [!TIP]
> Konteyner dışına port yayımlarken yalnızca `127.0.0.1:8420:8420` eşlemesini kullanın; ağ üzerinden erişim gerekiyorsa mutlaka `--tls-cert` ve `--tls-key` ile TLS etkinleştirin.

### Yapay Zeka Ajanı MCP Yapılandırması

**Antigravity**, **Cursor** ve diğer MCP uyumlu istemciler için `mcpServers` yapılandırması:

```json
{
  "mcpServers": {
    "ure": {
      "command": "ure",
      "args": ["--storage", "./.ure", "mcp", "serve"],
      "env": {
        "URE_STORAGE": "./.ure"
      }
    }
  }
}
```

Windows üzerinde tam ikili yolu kullanmanız önerilir (ör. `"command": "C:\\Users\\kullanici\\projeler\\UE\\bin\\ure.exe"`). Kullanılabilir 11 MCP aracı ve `ure agent guard` kalkanı için [Yapay Zeka Ajan Koruması ve MCP Rehberi](docs/tr/06-yapay-zeka-ajan-korumasi-mcp.md) belgesine bakın.

---

## Dokümantasyon Haritası (Türkçe ve İngilizce)

### Türkçe Dokümantasyon (`docs/tr/`)

| # | Belge | İçerik |
|---|---|---|
| — | [INDEX.md](docs/tr/INDEX.md) | Türkçe dokümantasyon haritası ve role göre okuma rehberi |
| 01 | [Genel Bakış](docs/tr/01-genel-bakis.md) | Vizyon, mühendislik felsefesi, kullanım senaryoları, hedef olmayanlar ve dürüst sınırlar |
| 02 | [Hızlı Başlangıç](docs/tr/02-hizli-baslangic.md) | Windows, Linux, macOS, Docker kurulumu, ilk proje, ilk checkpoint, hata simülasyonu ve kurtarma |
| 03 | [Mimari ve Protokol](docs/tr/03-mimari-ve-protokol.md) | Gear-Hash FastCDC, Merkle-DAG CAS, 12-durumlu WAIJ kurtarma makinesi ve ayrık depolama |
| 04 | [CLI Rehberi](docs/tr/04-cli-rehberi.md) | Tüm `ure` komutları, `--json` çıktıları, çıkış kodları (`0..7`), yapılandırma ve `ure doctor --heal` |
| 05 | [SDK Rehberi](docs/tr/05-sdk-rehberi.md) | Python Sync/Async, TypeScript/Node.js, PHP 8.1+ ve Go SDK tam API referansı |
| 06 | [Yapay Zeka Ajan Koruması ve MCP](docs/tr/06-yapay-zeka-ajan-korumasi-mcp.md) | `ure mcp serve`, `ure agent guard`, patlama yarıçapı ve Shannon entropi analizi |
| 07 | [Güvenlik ve Kriptografi](docs/tr/07-guvenlik-ve-kriptografi.md) | Tehdit modeli, Argon2id + AEAD zarf şifreleme, Ed25519, denetim defteri, WORM ve fidye yazılımı direnci |
| 08 | [Veritabanı ve Depolama Adaptörleri](docs/tr/08-veritabani-ve-depolama-adaptorleri.md) | Yerel FS, SQLite WAL çevrimiçi yedekleme, PostgreSQL, S3 Object Lock ve Docker |
| 09 | [Kurtarma Provası ve Saga](docs/tr/09-kurtarma-provasi-ve-saga.md) | İzole kurtarma provası, RTO/RPO hesaplama, dağıtık Saga ve idempotent telafi işlemleri |
| 10 | [Üretim Operasyonları ve Sorun Giderme](docs/tr/10-uretim-operasyonlari-ve-sorun-giderme.md) | Üretim dağıtımı, `ure serve` HTTP API, Prometheus metrikleri, sorun giderme ve felaket kurtarma playbook'u |

### İngilizce Dokümantasyon (`docs/`)

İngilizce tam teknik dokümantasyon setine [README.md](README.md) ve aşağıdaki dizinlerden erişebilirsiniz:

- [01 — Overview](docs/01-overview/introduction.md) · [02 — Getting Started](docs/02-getting-started/installation.md) · [03 — Architecture](docs/03-architecture/system-architecture.md) · [04 — SDKs](docs/04-sdk/sdk-overview.md)
- [05 — CLI](docs/05-cli/commands.md) · [06 — Integrations](docs/06-integrations/filesystem.md) · [07 — Recovery](docs/07-recovery/checkpoint-strategies.md) · [08 — Security](docs/08-security/threat-model.md)
- [09 — Operations](docs/09-operations/production-deployment.md) · [10 — Development](docs/10-development/development-setup.md) · [11 — Reference](docs/11-reference/cli-reference.md) · [12 — Examples](docs/12-examples/simple-python-app.md) · [13 — Design & ADRs](docs/13-design/protocol-specification.md)

---

## Güvenlik Uyarısı

> [!WARNING]
> **URE'yi üretim ortamına almadan önce şu kritik kuralları doğrulayın:**
> 1. **Kriptografik anahtarlar ve parolalar** (`URE_PASSPHRASE`, `URE_MASTER_KEY_FILE`, `ed25519.key`, `api.token`) asla Git deposuna eklenmemelidir.
> 2. **HTTP API güvenliği:** `ure serve` varsayılan olarak yalnızca `127.0.0.1:8420` arayüzüne bağlanır. Ağ dışına açmanız gerekiyorsa TLS (`--tls-cert` / `--tls-key`) ve güçlü `URE_API_TOKEN` zorunludur.
> 3. **Çift yönlü yedekleme:** Aynı makinedeki WORM kilidi mantıksal silmeyi engeller; ancak işletim sistemi düzeyinde root/SYSTEM yetkisi kazanmış saldırganlara karşı kontrol noktalarını ayrı bir makineye veya S3 Object Lock destekli uzak bir kovaya (*bucket*) çoğaltın.
> 4. **Güvenlik açığı bildirimi:** Açıkları herkese açık issue olarak açmayın. Lütfen [SECURITY.md](SECURITY.md) dosyasındaki sorumlu bildirim kanalını kullanın.

---

## Katkı Sağlama ve Lisans

Katkılarınız memnuniyetle karşılanır! Derleme ortamı, test matrisi, kod standartları ve PR süreci için [CONTRIBUTING.md](CONTRIBUTING.md) ve [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) dosyalarını okuyun. Yol haritası için [ROADMAP.md](ROADMAP.md), sürüm geçmişi için [CHANGELOG.md](CHANGELOG.md) dosyasına göz atın.

Bu proje **Apache License 2.0** lisansı altında dağıtılmaktadır. Ticari kullanım, değiştirme, dağıtım ve patent hakkı dahil tüm koşullar için [LICENSE](LICENSE) dosyasına bakın.
