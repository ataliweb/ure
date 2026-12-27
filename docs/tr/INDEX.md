# Türkçe Dokümantasyon Haritası ve Okuma Rehberi

[English Docs](../01-overview/introduction.md) | [Türkçe Ana Sayfa](../../README.tr.md)

**Universal Recovery Engine (URE) v0.1.0** Türkçe teknik dokümantasyon kütüphanesine hoş geldiniz. Bu dizin, hem hızlıca başlamak isteyen geliştiriciler hem de sistemi üretim ortamında işleten mimarlar, güvenlik mühendisleri ve SRE ekipleri için uçtan uca başvuru kaynağı olarak hazırlanmıştır.

---

## Belge Kataloğu

| # | Belge | Hedef Kitle | Anahtar Konular |
|---|---|---|---|
| **01** | [01-genel-bakis.md](01-genel-bakis.md) | Tüm kullanıcılar, teknik liderler | Proje vizyonu, mühendislik felsefesi, kullanım senaryoları, hedef olmayanlar (*non-goals*) ve dürüst sistem sınırları |
| **02** | [02-hizli-baslangic.md](02-hizli-baslangic.md) | Geliştiriciler, DevOps | Windows, Linux, macOS ve Docker kurulumu, ilk proje, ilk checkpoint, kasıtlı hata simülasyonu ve ilk kurtarma |
| **03** | [03-mimari-ve-protokol.md](03-mimari-ve-protokol.md) | Yazılım ve sistem mimarları | URE v1 depolama yerleşimi, Gear-Hash FastCDC, Merkle-DAG CAS, Zstd, 12-durumlu WAIJ kurtarma makinesi ve ayrık depolama |
| **04** | [04-cli-rehberi.md](04-cli-rehberi.md) | Geliştiriciler, CI/CD mühendisleri | Tüm `ure` komutları, global bayraklar, `--json` otomasyon şemaları, `0..7` çıkış kodları ve `ure doctor --heal` |
| **05** | [05-sdk-rehberi.md](05-sdk-rehberi.md) | Uygulama geliştiricileri | Python (Sync/Async), TypeScript/Node.js, PHP 8.1+ ve Go SDK tam API referansı, hata sınıflandırması ve çalışan örnekler |
| **06** | [06-yapay-zeka-ajan-korumasi-mcp.md](06-yapay-zeka-ajan-korumasi-mcp.md) | Yapay zeka mühendisleri, platform ekipleri | `ure mcp serve` (11 MCP aracı), Claude/Antigravity/Cursor yapılandırması, `ure agent guard`, patlama yarıçapı ve Shannon entropi |
| **07** | [07-guvenlik-ve-kriptografi.md](07-guvenlik-ve-kriptografi.md) | Güvenlik mühendisleri, denetçiler | Tehdit modeli, Argon2id + AES-256-GCM / XChaCha20-Poly1305 zarf şifreleme, Ed25519 imza, hash-zincirli denetim defteri ve WORM |
| **08** | [08-veritabani-ve-depolama-adaptorleri.md](08-veritabani-ve-depolama-adaptorleri.md) | DBA'ler, altyapı mühendisleri | Yerel atomik dosya sistemi, SQLite WAL çevrimiçi yedekleme, PostgreSQL mantıksal anlık görüntü, S3 Object Lock ve Docker |
| **09** | [09-kurtarma-provasi-ve-saga.md](09-kurtarma-provasi-ve-saga.md) | Dağıtık sistem mühendisleri, SRE | İzole kurtarma provası (*rehearsal*), RTO/RPO hesaplama, dağıtık Saga orkestrasyonu ve idempotent telafi işlemleri |
| **10** | [10-uretim-operasyonlari-ve-sorun-giderme.md](10-uretim-operasyonlari-ve-sorun-giderme.md) | SRE, operasyon ekipleri | Üretim dağıtımı, `ure serve` HTTP REST v1 API, Prometheus metrikleri, sorun giderme matrisi ve felaket kurtarma playbook'u |

---

## Role Göre Önerilen Okuma Yolu

```mermaid
flowchart LR
    Start["Başlangıç"] --> Dev["Uygulama Geliştiricisi"]
    Start --> AI["Yapay Zeka Ajan Mühendisi"]
    Start --> Sec["Güvenlik / AppSec Uzmanı"]
    Start --> SRE["SRE / Platform Mühendisi"]

    Dev --> D1["01 → 02 → 04 → 05"]
    AI --> A1["02 → 06 → 07"]
    Sec --> S1["03 → 07 → 04 (audit)"]
    SRE --> R1["03 → 08 → 09 → 10"]
```

- **İlk kez deniyorsanız (15 dakika):** [01 — Genel Bakış](01-genel-bakis.md) → [02 — Hızlı Başlangıç](02-hizli-baslangic.md).
- **CI/CD hattına entegre ediyorsanız:** [04 — CLI Rehberi](04-cli-rehberi.md) → [09 — Kurtarma Provası ve Saga](09-kurtarma-provasi-ve-saga.md).
- **Uygulama koduna gömüyorsanız:** [05 — SDK Rehberi](05-sdk-rehberi.md) → [09 — Kurtarma Provası ve Saga](09-kurtarma-provasi-ve-saga.md).
- **Otonom kodlama ajanlarını izole ediyorsanız:** [06 — Yapay Zeka Ajan Koruması ve MCP](06-yapay-zeka-ajan-korumasi-mcp.md) → [07 — Güvenlik ve Kriptografi](07-guvenlik-ve-kriptografi.md).
- **Üretim sunucusunda çalıştırıyorsanız:** [03 — Mimari ve Protokol](03-mimari-ve-protokol.md) → [08 — Veritabanı ve Depolama](08-veritabani-ve-depolama-adaptorleri.md) → [10 — Üretim Operasyonları](10-uretim-operasyonlari-ve-sorun-giderme.md).

---

## Sözleşme ve Sürüm Bilgisi

Bu dokümantasyon setindeki tüm CLI komutları, HTTP REST v1 uç noktaları, MCP araç adları, depolama yolları ve çıkış kodları (`0..7`) doğrudan **URE v1 kanonik sözleşmesine** (`0.1.0`, modül yolu `github.com/universal-recovery-engine/ure`) dayanmaktadır.

İngilizce derinlemesine tasarım kararları (ADR) ve protokol şartnameleri için ilgili bağlantılar:
- [URE Protokol Şartnamesi (EN)](../13-design/protocol-specification.md)
- [Checkpoint Formatı (EN)](../13-design/checkpoint-format.md)
- [Manifest Formatı (EN)](../13-design/manifest-format.md)
- [Kurtarma Durum Makinesi (EN)](../13-design/recovery-state-machine.md)
- [HTTP API Başvurusu (EN)](../11-reference/api-reference.md)
- [Hata Kodları ve Çıkış Kodları (EN)](../11-reference/error-codes.md)
- [Terimler Sözlüğü (EN)](../11-reference/glossary.md)

---

## Terminoloji Politikası

Türkçe dokümantasyonda akıcı ve doğal bir mühendislik dili korunurken, endüstride evrensel olarak kabul görmüş ve kod/CLI çıktılarında İngilizce yer alan terimler ilk kullanımda karşılıklarıyla birlikte verilir:

| Terim | Türkçe Açıklama |
|---|---|
| **Checkpoint** | Değiştirilemez, içerik adresli anlık durum kontrol noktası |
| **Content-Addressed Storage (CAS)** | Dosyaların/parçaların ad yerine kriptografik özetleriyle (`sha256` / `blake2b-256`) saklandığı depo |
| **FastCDC** | Gear-Hash tabanlı değişken boyutlu içerik tanımlı parçalama algoritması |
| **Merkle-DAG** | Her düğümün alt parçaların özetine bağlı olduğu yönlü çevrimsiz doğrulama grafiği |
| **Write-Ahead Intent Journal (WAIJ)** | Her hedef değişiklikten önce niyeti kalıcı diske yazan çökme-kurtarma günlüğü |
| **Recovery Rehearsal** | Canlı veriye dokunmadan yalıtılmış kum havuzunda yapılan kurtarma provası |
| **Blast-Radius (Patlama Yarıçapı)** | Bir işlemin veya yapay zeka ajanının etkilediği dosya, silme ve entropi değişim alanı |
| **Saga / Compensating Transaction** | ACID geri almanın mümkün olmadığı dış yan etkileri ters sırada telafi eden iş akışı |
| **WORM (Write Once, Read Many)** | Belirlenen süre boyunca silinemeyen ve değiştirilemeyen saklama kilidi |
| **Envelope Encryption (Zarf Şifreleme)** | Her nesnenin kendi rastgele DEK'iyle şifrelenip DEK'in harici bir KEK ile sarıldığı model |
| **RTO / RPO** | Kurtarma Süresi Hedefi (*Recovery Time Objective*) / Kurtarma Noktası Hedefi (*Recovery Point Objective*) |
