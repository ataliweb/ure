# 10 — Üretim Operasyonları, HTTP API ve Sorun Giderme

[← Kurtarma Provası ve Saga](09-kurtarma-provasi-ve-saga.md) | [Türkçe Dizin ↑](INDEX.md)

Bu belge, **Universal Recovery Engine (URE) v0.1.0** sisteminin üretim ortamında güvenli biçimde çalıştırılmasını, `ure serve` HTTP REST v1 API referansını, Prometheus gözlemlenebilirliğini, sık karşılaşılan arızaların çözümünü ve adım adım felaket kurtarma playbook'unu içerir.

---

## 1. Üretim Ortamı Dağıtım Kontrol Listesi

Üretime almadan önce aşağıdaki 8 maddeyi doğrulayın:

1. **Şifreleme Etkin:** Depo `aes-256-gcm` veya `xchacha20-poly1305` ile başlatılmış; `URE_PASSPHRASE` / `URE_MASTER_KEY_FILE` depo dışında güvenli bir kasadan enjekte ediliyor.
2. **İmzalama Zorunlu:** `ure keygen` üretildi; özel anahtar (`ed25519.key`) yalnızca yetkili yedekleme sürecinde erişilebilir; `ure policy set --require-signed=true` etkin.
3. **Onay ve Oran Limiti:** `require-approval=true` ve `max-recoveries-per-hour` tanımlı.
4. **Fidye Yazılımı Eşiği:** Kritik yollar `--immutable-glob` ile korunuyor ve `--max-entropy-delta` ayarlı; altın yedekler `--worm-hours` ile kilitleniyor.
5. **Yerleşim ve Yedek:** `.ure/` başka bir diskte olabilir. `config.json`, `metadata.db`, `manifests/` ve `objects/` dördü birden yedekleniyor; `metadata.db` manifestlerden yeniden üretilemez.
6. **Sürekli Doğrulama:** Zamanlanmış bir görev düzenli olarak `ure checkpoint verify`, `ure recovery rehearsal` ve `ure audit verify` çalıştırıyor.
7. **Ağ İzolasyonu ve TLS:** `ure serve` yalnızca `127.0.0.1:8420` arayüzüne bağlı; ağ dışına açılması gerekiyorsa `--tls-cert` / `--tls-key` ve ters vekil arkasında çalışıyor.
8. **Dış Kopya (*Off-Host*):** Kritik checkpoint'ler ayrı bir sunucuya veya S3 Object Lock kovasına çoğaltılıyor.

---

## 2. `ure serve`: Güvenli HTTP REST v1 Servisi

### Başlatma

```bash
# Varsayılan loopback modu (URE_API_TOKEN yoksa .ure/api.token 0600 dosyası otomatik üretilir)
ure serve --storage ./.ure --addr 127.0.0.1:8420

# Özel ortam değişkeni ve TLS ile üretim modu
export URE_API_TOKEN="en-az-32-bayt-kriptografik-rastgele-token"
ure serve \
  --storage ./.ure \
  --addr 127.0.0.1:8420 \
  --token-env URE_API_TOKEN \
  --tls-cert /etc/ure/tls.crt \
  --tls-key /etc/ure/tls.key
```

### Tam HTTP REST v1 Uç Nokta Referansı

`GET /v1/healthz` **dışındaki tüm uç noktalar** `Authorization: Bearer <token>` başlığı gerektirir:

| Metot | Uç Nokta | İşlev |
|---|---|---|
| `GET` | `/v1/healthz` | Kimlik doğrulamasız canlılık yoklaması → `{"ok":true}` |
| `GET` | `/v1/status` | Çalışma alanı yapılandırması, kilit ve istatistik özeti |
| `GET` | `/v1/resources` | Kayıtlı kaynakları listele |
| `POST` | `/v1/resources` | Yeni kaynak kaydet |
| `DELETE` | `/v1/resources/{id}` | Kaynak kaydını kaldır |
| `GET` | `/v1/checkpoints` | Tüm checkpoint'leri listele |
| `POST` | `/v1/checkpoints` | Yeni checkpoint oluştur |
| `GET` | `/v1/checkpoints/{id}` | Tek bir checkpoint manifest özetini incele |
| `DELETE` | `/v1/checkpoints/{id}` | Checkpoint sil (WORM kilitliyse `403`/`ERR_WORM_LOCKED`) |
| `POST` | `/v1/checkpoints/{id}/verify` | Kriptografik blok ve imza doğrulaması çalıştır |
| `GET` | `/v1/checkpoints/{id}/diff/{target}` | İki checkpoint veya `working` arasındaki farkı ve `ΔH` raporunu al |
| `POST` | `/v1/gc` | Referanssız CAS bloklarını temizle |
| `POST` | `/v1/checkpoints/prune` | Saklama politikasını uygula (`dry_run: true` verilmezse **siler**) |
| `POST` | `/v1/doctor` | Yarım kalan kurtarmaları denetle; `heal: true` ile onar |
| `GET` | `/v1/history` | İşlem geçmişini getir |
| `POST` | `/v1/recovery/plan` | Kuru çalıştırma (*dry-run*) kurtarma planı |
| `POST` | `/v1/recovery/execute` | 12-durumlu WAIJ atomik kurtarma çalıştır |
| `POST` | `/v1/recovery/rehearsal` | İzole kurtarma provası ve RTO ölçümü |
| `GET` | `/v1/transactions` | Saga işlemlerini listele |
| `POST` | `/v1/transactions` | Yeni Saga işlemi başlat |
| `POST` | `/v1/transactions/{id}/compensations` | Telafi edici adım ekle |
| `POST` | `/v1/transactions/{id}/commit` | Saga işlemini onayla/kapat |
| `POST` | `/v1/transactions/{id}/abort` | Ters sırada telafiler ve taban kurtarma ile iptal et |
| `GET` | `/v1/policy` | Etkin politikayı görüntüle |
| `PUT` | `/v1/policy` | Politikayı güncelle (gönderilmeyen alanlar değişmez) |
| `GET` | `/v1/audit` | Denetim defteri kayıtlarını getir |
| `GET` | `/v1/audit/verify` | Hash-zincirli denetim defterini doğrula (`?expect_head=<hash>` ile sondan silmeyi de yakala) |
| `GET` | `/v1/metrics` | Prometheus formatında operasyonel metrikler |

Bilinmeyen JSON alanları `400` ile reddedilir. Hata durumları: `403` politika/onay/WORM, `404` bulunamadı, `422` bütünlük/imza, `423` kilit, `429` hız sınırı, `502` sağlık kontrolü (geri alındı). Alan listesi: [API Reference](../11-reference/api-reference.md).

### Hızlı `curl` Doğrulama Örnekleri

```bash
# Sağlık yoklaması
curl -s http://127.0.0.1:8420/v1/healthz

# Durum sorgulama
curl -s -H "Authorization: Bearer ${URE_API_TOKEN}" \
  http://127.0.0.1:8420/v1/status

# Yeni checkpoint oluşturma
curl -s -X POST \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"label":"api-checkpoint","tags":{"source":"ops"}}' \
  http://127.0.0.1:8420/v1/checkpoints

# Denetim zinciri doğrulama
curl -s -H "Authorization: Bearer ${URE_API_TOKEN}" \
  http://127.0.0.1:8420/v1/audit/verify
```

---

## 3. Prometheus İzleme ve Önerilen Alarmlar

`/v1/metrics` uç noktası doğrudan Prometheus tarafından kazınabilir (*scrape*):

```yaml
scrape_configs:
  - job_name: "ure"
    scrape_interval: 30s
    metrics_path: /v1/metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/secrets/ure_api_token
    static_configs:
      - targets: ["127.0.0.1:8420"]
```

İzlenmesi gereken temel operasyonel göstergeler ve uyarı eşikleri:

| Senaryo | Öncelik | Aksiyon |
|---|---|---|
| Doğrulama veya imza hatası (`exit 4` / başarısız verify) | `P1 — Kritik` | Hemen depolama bütünlüğünü ve son değiştirilen dosyaları incele; şüpheli kurtarmayı durdur |
| Denetim zinciri doğrulaması başarısız (`ure audit verify`) | `P1 — Kritik` | Olası kurcalama/silme olayı; güvenlik ekibine eskalasyon yap ve dış kopyaları izole et |
| Yüksek Shannon entropi sıçraması (`ΔH` ihlali) | `P1 — Kritik` | Fidye yazılımı şüphesi; yazan süreçleri izole et, budama (`gc`) çalıştırma |
| Kurtarma sonrası sağlık kontrolü düşmesi (`exit 6`) | `P2 — Yüksek` | URE otomatik geri alma uyguladı; uygulama günlüklerini ve hedef checkpoint sürümünü incele |
| Uzun süren kilit çakışması (`exit 7`) | `P3 — Orta` | Kilidi tutan süreci `.ure/workspace.lock` içinden bul; ölen süreç kilidi tutmaz |
| Art arda başarısız `rehearsal` | `P2 — Yüksek` | En son sağlam checkpoint'e kadar doğrula; disk alanı ve SQLite sağlığını kontrol et |

---

## 4. Sistemd Servis Örneği (Linux)

```ini
[Unit]
Description=Universal Recovery Engine (URE) HTTP v1 Daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ure
Group=ure
EnvironmentFile=/etc/ure/ure.env
ExecStart=/usr/local/bin/ure serve --storage /var/lib/ure --addr 127.0.0.1:8420 --token-env URE_API_TOKEN
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/ure /srv/app/config /srv/app/data

[Install]
WantedBy=multi-user.target
```

---

## 5. Sorun Giderme Matrisi

| Belirti / Çıkış Kodu | Olası Neden | Çözüm Adımları |
|---|---|---|
| `exit 7` (`ERR_LOCKED`) | Başka bir `ure` komutu şu anda yazıyor | Bitmesini bekleyip yeniden dene. Bayat kilit oluşmaz; `.ure/workspace.lock` dosyasını silmeyin |
| `exit 4` (`ERR_INTEGRITY` / `ERR_CRYPTO`) | Yanlış `URE_PASSPHRASE`, yanlış `ed25519.pub` veya diskte bozulmuş CAS bloğu | Parola/anahtar değişkenlerini doğrula; bozuk bloğu `ure checkpoint verify <id> --verbose` ile saptayıp uzak kopyadan değiştir |
| `exit 5` (`ERR_APPROVAL_REQUIRED`) | Politikada `require_approval=true` aktif | Kurtarma planını (`ure recovery plan <id>`) inceledikten sonra `--approve` bayrağı ekle |
| `exit 5` (`ERR_WORM_LOCKED`) | Checkpoint `--worm-hours` süresi henüz dolmadı | Kilit süresinin bitmesini bekle; WORM kilitleri güvenlik gereği erken zorla silinmez |
| `exit 6` (`ERR_HEALTH_CHECK_FAILED`) | Kurtarma tamamlandı ancak HTTP/TCP/SQLite sağlık kontrolü geçmedi | URE önceki canlı durumu otomatik olarak geri koydu. Uygulama/port durumunu ve yanlış `--health-*` URL'ini kontrol et |
| Windows'ta dosya değiştirme hatası (`exit 1`) | Başka bir uygulama hedef dosyayı veya SQLite veritabanını açık tutuyor | İlgili servisi geçici olarak durdurup kurtarmayı tekrar çalıştır |
| Disk kullanımında beklenmeyen artış | Çok sık alınan ve `gc` çalıştırılmayan checkpoint'ler | `ure gc --dry-run` ile geri kazanılabilir alanı gör; `ure checkpoint prune --yes` ile saklama politikasını uygula, ardından `ure gc` çalıştır |

---

## 6. Acil Durum Felaket Kurtarma Playbook'u

Üretim ortamında kritik bir bozulma veya fidye yazılımı şüphesi oluştuğunda soğukkanlılıkla şu sırayı izleyin:

```mermaid
flowchart TD
    Incident["Olay Tespiti (Bozulma / Hatalı Dağıtım / Ajan Hatası)"] --> Freeze["1. Yazıcı Süreçleri ve GC'yi Durdur"]
    Freeze --> Doctor["2. ure doctor --heal (WAIJ Onarımı)"]
    Doctor --> Audit["3. ure audit verify (Kurcalama Kontrolü)"]
    Audit --> Select["4. En Son Temiz Checkpoint'i Seç & Verify Et"]
    Select --> Diff["5. ure checkpoint diff ID working (Etkiyi Gör)"]
    Diff --> Rehearse["6. ure recovery rehearsal ID (Mümkünse Önce Prova)"]
    Rehearse --> Execute["7. ure recovery execute ID --approve --health-*"]
    Execute --> Post["8. Uygulama İş Testleri & Yeni Altın Checkpoint Al"]
```

### Adım Adım Komutlar

```bash
# 1. Çökme artığı ve yarım WAIJ günlüklerini denetle ve onar
ure doctor
ure doctor --heal

# 2. Denetim defterinin sağlamlığını doğrula
ure audit verify

# 3. Mevcut kontrol noktalarını listele ve en son güvenilir olanı seç
ure checkpoint list
TARGET_CP="<secilen-temiz-checkpoint-id>"

# 4. Seçilen noktanın blok ve imza bütünlüğünü doğrula
ure checkpoint verify "${TARGET_CP}" --pub-key ./.ure/keys/ed25519.pub

# 5. Canlı dizin ile farkı ve entropi değişimini incele (adli analiz için kaydet)
ure checkpoint diff "${TARGET_CP}" working --json > incident-diff.json

# 6. Kurtarma planını gözden geçir
ure recovery plan "${TARGET_CP}"

# 7. Zaman elveriyorsa izole kurtarma provası çalıştır
ure recovery rehearsal "${TARGET_CP}" --health-sqlite ./data/app.db

# 8. Onaylı, sağlık yoklamalı iki aşamalı kurtarmayı yürüt
ure recovery execute "${TARGET_CP}" \
  --approve \
  --health-http http://127.0.0.1:8080/healthz \
  --health-sqlite ./data/app.db

# 9. Olay sonrası denetim kaydını dışa aktar ve yeni temiz durum için checkpoint al
ure audit export --out "incident-audit-$(date -u +%Y%m%dT%H%M%SZ).jsonl"
ure checkpoint create --label "olay-sonrasi-temiz-durum" --worm-hours 72
```

> [!TIP]
> Olay sonrası inceleme (*post-mortem*) için `incident-diff.json`, `incident-audit-*.jsonl` ve kurtarma sırasında otomatik oluşturulan güvenlik checkpoint'ini (örneğin bozulmuş durumun adli kopyasını) ayrı bir güvenli dizinde saklayın.

---

## Dokümantasyon Tamamlandı

- Ana giriş sayfasına dönmek için: [README.tr.md](../../README.tr.md)
- Belge haritası için: [INDEX.md](INDEX.md)
- İngilizce tam referans ve ADR belgeleri için: [docs/01-overview/introduction.md](../01-overview/introduction.md)
