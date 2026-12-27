# 07 — Güvenlik ve Kriptografi

[← Yapay Zeka Ajan Koruması ve MCP](06-yapay-zeka-ajan-korumasi-mcp.md) | [Veritabanı ve Depolama Adaptörleri →](08-veritabani-ve-depolama-adaptorleri.md)

**Universal Recovery Engine (URE)** güvenliği sonradan eklenen bir eklenti değil, mimari temel olarak tasarlar. Hiçbir özel kriptografik algoritma icat edilmez; tüm primitifler standartlaştırılmış Go kriptografi kütüphaneleri (`crypto/ed25519`, `crypto/aes` GCM, `golang.org/x/crypto` Argon2id ve XChaCha20-Poly1305) üzerinden kullanılır.

---

## 1. Tehdit Modeli ve Savunma Matrisi

| Tehdit Vektörü | Saldırgan Hedefi | URE Savunma Kontrolü |
|---|---|---|
| **Fidye Yazılımı (*Ransomware*)** | Çalışma alanını şifrelemek ve yedekleri silmek | WORM saklama kilitleri (`--worm-hours`), Shannon entropi sıçrama (`ΔH`) eşiğiyle otomatik budama dondurma, S3 Object Lock çoğaltması |
| **Depolama Bozulması (*Bit-Rot*) veya Kurcalama** | Sessiz veri bozulması veya sahte manifest enjeksiyonu | Her kurtarma öncesi zorunlu Merkle blok özet doğrulaması (`sha256` / `blake2b-256`) ve `require_signed` Ed25519 imza kontrolü |
| **Disk / Bulut Kovası Sızıntısı** | Şifresiz yedeklerden hassas veri çalmak | **Argon2id + AES-256-GCM / XChaCha20-Poly1305** zarf şifreleme; harici tutulan KEK (`URE_PASSPHRASE` / `URE_MASTER_KEY_FILE`) |
| **Yol Geçişi (`../`) ve Symlink Kaçışı** | Geri yükleme ile `/etc` veya kritik sistem dosyalarının üzerine yazmak | Kanonik yol sınırlaması, `..` reddi, symlink kaçış engellemesi ve yalnızca kayıtlı kökler içine geri yükleme |
| **Kurtarma Sırasında Çökme (`SIGKILL`)** | Sistemi yarı eski / yarı yeni yırtılmış durumda bırakmak | 12-durumlu WAIJ günlüğü, `.ure/staging/<op_id>/` hazırlama alanı, sabitlenmiş güvenlik checkpoint'i ve `ure doctor --heal` |
| **Yetkisiz Uzaktan Geri Alma** | Eski ve zafiyetli bir sürüme zorla döndürme (*rollback attack*) | Varsayılan `127.0.0.1:8420` loopback bağlantısı, sabit zamanlı Bearer token doğrulaması, isteğe bağlı TLS, `require-approval` politikası |
| **Zararlı Yedekten Kod Çalıştırma** | Geri yüklenen betik veya ikili dosyanın otomatik yürütülmesi | URE geri yüklenen dosyaları **asla** çalıştırmaz; sağlık kontrolü ayarları manifestlerden okunmaz |
| **Denetim İzi Silme / Değiştirme** | Saldırganın izlerini gizlemesi | `SHA256(seq || timestamp || prev_hash || payload)` hash-zincirli ekleme-only denetim defteri (`ure audit verify`) |
| **Günlüklerde Sır Sızıntısı** | DSN, token veya anahtarların loglara düşmesi | Yapılandırılmış günlük ve denetim dışa aktarımlarında otomatik regex/anahtar tabanlı maskeleme (*secret scrubbing*) |

---

## 2. Dört Katmanlı Kriptografik Mimari

URE'de kriptografik görevler kesin biçimde ayrılmıştır:

1. **İçerik Adresleme ve Bütünlük:** `sha256` (varsayılan) veya yüksek hızlı `blake2b-256`.
2. **Gizlilik (*Confidentiality*):** **Zarf (*Envelope*) AEAD Şifreleme** (`aes-256-gcm` veya `xchacha20-poly1305`).
3. **Özgünlük (*Authenticity*):** Kanonik Merkle manifesti üzerinde ayrık **Ed25519** dijital imza.
4. **Denetim Değiştirilemezliği:** Hash-zincirli **Denetim Defteri (*Audit Ledger*)**.

---

## 3. Zarf (*Envelope*) AEAD Şifreleme Tasarımı

```mermaid
flowchart TB
    Pass["URE_PASSPHRASE veya URE_MASTER_KEY_FILE"] --> KDF["Argon2id KDF (tuz + bellek-sert türetme)"]
    KDF --> KEK["256-bit KEK (Anahtar Şifreleme Anahtarı — Sadece Bellekte)"]
    Rand["Kriptografik Rastgele Sayı Üreteci"] --> DEK["Nesne Başına Benzersiz 256-bit DEK"]
    DEK --> AEAD["AES-256-GCM veya XChaCha20-Poly1305"]
    Plain["Zstd Sıkıştırılmış FastCDC Bloğu"] --> AEAD
    AAD["AAD: Nesne ID + Tür Bağlamı"] --> AEAD
    KEK --> Wrap["DEK Sarma (Wrap DEK)"]
    DEK --> Wrap
    Wrap & AEAD --> Stored["CAS Nesne Formatı (.ure/objects/...)"]
```

### Neden Zarf Şifreleme?
- **Anahtar Döndürme (*Key Rotation*) Kolaylığı:** Tüm çok gigabaytlık blokları baştan şifrelemek yerine yalnızca nesne başlıklarındaki küçük sarılmış DEK'ler yeni KEK ile yeniden sarılabilir.
- **AAD (Associated Data) Bağlaması:** Her şifreli blok, kendi nesne kimliği ve türüne kriptografik olarak bağlanır. Bir saldırgan A bloğunun şifreli gövdesini B bloğunun yerine kopyalarsa kimlik doğrulama etiketi (*authentication tag*) **çıkış kodu `4`** ile reddedilir.
- **AES-256-GCM ve XChaCha20-Poly1305 Seçimi:**
  - `aes-256-gcm`: AES-NI donanım hızlandırmasına sahip modern x86_64/ARM64 sunucular için idealdir.
  - `xchacha20-poly1305`: Geniş 192-bit nonce alanı sayesinde rastgele nonce çakışma riskini pratik olarak sıfırlar ve AES donanım hızlandırması olmayan ortamlarda yüksek performans sağlar.

### Anahtar Yönetimi En İyi Uygulamaları

```bash
# Ortam değişkeni üzerinden parola (geliştirme ve otomasyon)
export URE_PASSPHRASE="uzun-rastgele-kasa-parolasi"
ure init --storage ./.ure --cipher xchacha20-poly1305 --hash blake2b-256

# veya harici anahtar dosyası (üretimde secret manager tarafından monte edilmiş salt-okunur dosya)
# içerik: 64 hex karakter, ör. openssl rand -hex 32
export URE_MASTER_KEY_FILE="/run/secrets/ure_master.key"
ure init --storage ./.ure --cipher aes-256-gcm --hash sha256
```

> [!CAUTION]
> `URE_PASSPHRASE` veya `URE_MASTER_KEY_FILE` kaybedilirse şifrelenmiş CAS bloklarını kurtarmanın hiçbir arka kapısı yoktur. Parola kullanıyorsanız `config.json` dosyasını da yedekleyin: çalışma alanı onsuz açılmaz. İçindeki `key_check` alanı sayesinde yanlış anahtar daha açılışta reddedilir. Anahtarlarınızı üretimde ayrı ve güvenli bir parola/anahtar kasasında yedekleyin.

---

## 4. Ed25519 Dijital Manifest İmzalama

Depolama dizinine yazma erişimi elde eden bir saldırgan, sahte bir manifest oluşturup tüm hash'leri yeniden hesaplayabilir. **Ed25519 ayrık imzalama** bu saldırıyı engeller:

```bash
# 1. Anahtar çifti üret (.ure/keys/ed25519.key ve ed25519.pub)
ure keygen --out-dir ./.ure/keys

# 2. Özel anahtarı güvenli konuma taşıyıp sıkı izin ver (Linux/macOS)
chmod 0600 ./.ure/keys/ed25519.key

# 3. İmzalı checkpoint oluştur (.ure/manifests/<id>.sig)
ure checkpoint create --label "imzali-surum" --sign-key ./.ure/keys/ed25519.key

# 4. İmzayı politika düzeyinde zorunlu kıl
ure policy set --require-signed=true

# 5. Açık anahtarla doğrula
ure checkpoint verify <checkpoint-id> --pub-key ./.ure/keys/ed25519.pub
```

Manifest veya `.sig` dosyasında tek bir bit değiştirilirse doğrulama **çıkış kodu `4` (`ERR_SIGNATURE`)** ile durdurulur. `require_signed` etkinken imzasız bir checkpoint ile kurtarma ise `5` (`ERR_POLICY`) ile reddedilir. Güvenilen açık anahtarı `.ure` dışında tutun ve `--pub-key` veya `URE_TRUSTED_PUBKEY` ile verin.

---

## 5. Hash-Zincirli Denetim Defteri (*Tamper-Evident Audit Ledger*)

Her kritik URE olayı (checkpoint oluşturma/silme, politika değişikliği, kurtarmanın başlangıcı, sonucu ve reddi, Saga adımları, ajan ihlali) ekleme-only denetim defterine hash zinciriyle yazılır:

```text
H(n) = SHA256("seq|timestamp|event_type|actor|details_json|H(n-1)")

Kayıt 1 (Genesis): H(0) = "0000...0000"
Kayıt 2:           H1'i içerir
Kayıt 3:           H2'yi içerir
```

Bir saldırgan ortadaki 2 numaralı kaydı değiştirir, siler veya sırasını bozarsa `H3`'ün doğrulaması çöker:

```bash
# Son 50 denetim olayını incele
ure audit list --limit 50

# Tüm hash zincirini baştan sona doğrula
ure audit verify

# Sondan silinen kayıtları da yakala (hash başka yerde saklanmış olmalı)
ure audit verify --expect-head <entry_hash>

# Uyumluluk / adli bilişim (forensics) için JSONL dışa aktar
ure audit export --out audit-2026-12.jsonl
```

---

## 6. WORM Saklama Kilitleri ve Fidye Yazılımı Direnci

URE fidye yazılımı saldırılarına karşı çok katmanlı savunma uygular:

1. **Zaman Kilitli WORM (`--worm-hours`):**
   ```bash
   ure checkpoint create --label "haftalik-altin-yedek" --worm-hours 168
   ```
   Bu 168 saat dolmadan `ure checkpoint delete <id> --yes` veya `ure gc` komutu bu kontrol noktasını ve işaret ettiği CAS bloklarını **silemez** (`exit 5`, `ERR_WORM_LOCKED`).
2. **Değiştirilemez Dosya Desenleri (`--immutable-glob`):**
   ```bash
   ure policy set --immutable-glob "keys/**" --immutable-glob ".env*" --immutable-glob "compliance/**"
   ```
   Eşleşen dosyayı değiştiren kurtarma `--approve` ister; `agent guard` her değişikliği ihlal sayar. `--clear-immutable-globs` listeyi boşaltır.
3. **Shannon Entropi Sıçrama (`ΔH`) Sigortası:**
   `--max-entropy-delta` sınırı aşıldığında çalışma alanı yüksek olasılıkla şifrelenmeye başlanmıştır; `ure gc` ve `ure checkpoint prune` çalışmayı reddederek eldeki temiz yedekleri korur.
4. **Hava Boşluğu / Çoğaltma (*Off-Host Immutability*):**
   Yerel WORM koruması root/SYSTEM düzeyindeki bir saldırgana karşı tek başına yeterli değildir. Üretimde kontrol noktalarını **S3 Object Lock (`COMPLIANCE` / `GOVERNANCE`)** etkinleştirilmiş ayrı bir uzak depoya çoğaltın.

---

## 7. Güvenli Geri Yükleme (*Secure Restoration*) İlkeleri

- **Yol Sınırlaması (*Canonical Prefix Confinement*):** Manifest içindeki her göreli yol temizlenir ve kaynağın **şu an kayıtlı** kök dizininin dışına çıkıp çıkmadığı doğrulanır; manifestteki yol hedef olarak kullanılmaz (`../../etc/passwd` girişimleri **reddedilir**).
- **Symlink Güvenliği:** Kök ile hedef arasındaki her dizin yazmadan hemen önce denetlenir; `symlink_policy: deny` altında sembolik bağlantılar ve Windows junction'ları takip edilmez ve dışarıya yazma vektörü olarak kullanılamaz.
- **Sıfır Otomatik Yürütme:** Geri yüklenen hiçbir dosya çalıştırılmaz; `ure recovery execute` sırasında kullanılan sağlık yoklaması hedefleri (`--health-http`, `--health-tcp`, `--health-sqlite`) yalnızca güvenilir operatör tarafından sağlanır.

---

## Sıradaki Adım

Yerel atomik dosya sistemi, SQLite WAL çevrimiçi yedekleme, PostgreSQL, S3 uyumlu Object Lock ve Docker entegrasyonlarını incelemek için [08 — Veritabanı ve Depolama Adaptörleri](08-veritabani-ve-depolama-adaptorleri.md) belgesine geçin.
