# 06 — Yapay Zeka Ajan Koruması ve MCP Sunucusu

[← SDK Rehberi](05-sdk-rehberi.md) | [Güvenlik ve Kriptografi →](07-guvenlik-ve-kriptografi.md)

Otonom yapay zeka kodlama ajanları (Antigravity, Cursor, özel ajan döngüleri) saniyeler içinde düzinelerce dosyayı değiştirebilir, yapılandırmaları bozabilir, `.env` gibi hassas dosyalara dokunabilir veya yanlış bir kabuk komutuyla proje verisini silebilir.

**URE**, yapay zeka ajanlarını **"güvenilmeyen yüksek hızlı değiştiriciler (*untrusted high-velocity mutators*)"** olarak ele alır. Bir yapay zeka ajanını başka bir LLM ile denetlemek yerine **%100 deterministik, sıfır LLM bağımlı** koruma sınırları uygular.

---

## 1. Güvenlik Mimarisi

```mermaid
sequenceDiagram
    participant Host as "Yapay Zeka İstemcisi (Antigravity / Cursor)"
    participant MCP as "ure mcp serve (JSON-RPC 2.0 stdio)"
    participant Guard as "ure agent guard (Patlama Yarıçapı Kalkanı)"
    participant Engine as "URE v1 Motoru & Politika"
    participant WS as "Çalışma Alanı (Dosyalar / SQLite)"

    Host->>MCP: "ure_checkpoint_create (görev öncesi)"
    MCP->>Engine: "Kontrol noktası oluştur"
    Engine->>WS: "FastCDC anlık görüntü al"
    Engine-->>Host: "checkpoint_id döndür"

    Host->>Guard: "Ajan görevini korumalı çalıştır"
    Guard->>WS: "Komutu yürüt"
    Guard->>Engine: "diff(checkpoint_id, working) + entropi ΔH analizi"
    alt "İhlal: deny-glob, max-deleted veya ΔH aşımı"
        Engine->>WS: "2-aşamalı WAIJ otomatik geri alma"
        Guard-->>Host: "Çıkış kodu 5 + ihlal raporu"
    else "Politikaya uygun"
        Guard-->>Host: "Çıkış kodu 0 + patlama yarıçapı özeti"
    end
```

---

## 2. Gömülü MCP Sunucusu (`ure mcp serve`)

URE, `stdio` üzerinden standart **JSON-RPC 2.0 Model Context Protocol (MCP)** sunucusu sağlar. Ek bir aracı sunucu veya Node/Python bağımlılığı gerektirmez.

### Kullanılabilir 11 Standart MCP Aracı

URE v1 sözleşmesine göre `ure mcp serve` tam olarak aşağıdaki 11 aracı sunar:

| MCP Araç Adı | İşlev | Risk Sınıfı |
|---|---|---|
| `ure_status` | Çalışma alanı yapılandırması, kilit ve depo özetini döndürür | Salt okunur |
| `ure_resource_list` | Açıkça kayıtlı tüm kaynakları listeler | Salt okunur |
| `ure_resource_add` | Yeni bir dosya, dizin veya SQLite kaynağını koruma altına alır | Yazma |
| `ure_checkpoint_create` | Mevcut durumdan tekilleştirilmiş yeni bir checkpoint oluşturur | Yazma |
| `ure_checkpoint_list` | Tüm kontrol noktalarını ve etiketlerini listeler | Salt okunur |
| `ure_checkpoint_diff` | İki checkpoint veya bir checkpoint ile `working` arasındaki farkı ve entropi değişimini döndürür | Salt okunur |
| `ure_checkpoint_verify` | Manifest ve FastCDC bloklarının kriptografik bütünlüğünü doğrular | Salt okunur |
| `ure_recovery_plan` | Canlı veriye dokunmadan kuru çalıştırma (*dry-run*) kurtarma planı çıkarır | Salt okunur |
| `ure_recovery_rehearsal` | Yalıtılmış kum havuzunda prova ve RTO ölçümü gerçekleştirir | İzole |
| `ure_recovery_execute` | Politika onayına tabi iki aşamalı WAIJ atomik kurtarmayı çalıştırır | Yüksek risk |
| `ure_audit_verify` | Hash-zincirli denetim defterinin bütünlüğünü doğrular | Salt okunur |

> [!IMPORTANT]
> `ure_recovery_execute` aracı çalışma alanı politikasını (`require_approval`, `max_recoveries_per_hour`, `require_signed`) **atlayamaz**. `approve` ve `skip_safety` parametreleri, sunucuyu `ure mcp serve --allow-approve` ile siz başlatmadıkça reddedilir; politika onay gerektiriyorsa insan müdahalesi gerekir. Aynı şekilde `immutable_globs` ile eşleşen dosyaları değiştiren kurtarmalar ve var olan bir kaynağı `ure_resource_add` ile başka yola yönlendirme de reddedilir.

---

## 3. MCP İstemci Yapılandırmaları

### Genel MCP istemcisi

İstemcinizin MCP yapılandırma dosyasına (örneğin `mcp.json`) ekleyin:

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

### Antigravity ve Cursor

Proje kökünde veya kullanıcı MCP ayarlarında (Windows'ta tam `.exe` yolu kullanılması önerilir):

```json
{
  "mcpServers": {
    "ure": {
      "command": "C:\\path\\to\\ure\\bin\\ure.exe",
      "args": ["--storage", "C:\\path\\to\\project\\.ure", "mcp", "serve"],
      "env": {
        "URE_STORAGE": "C:\\path\\to\\project\\.ure"
      }
    }
  }
}
```

### Stdio JSON-RPC 2.0 El Sıkışma Doğrulaması

Sunucunun doğru yanıt verdiğini doğrudan terminalden test edebilirsiniz:

```bash
printf '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}\n' | ure --storage ./.ure mcp serve
```

---

## 4. `ure agent guard`: Deterministik Kum Havuzu Sarmalayıcısı

Bir yapay zeka ajanını, göç betiğini veya otomatik kod dönüştürücüyü MCP olmadan doğrudan komut satırından güvenli bir zarf içinde çalıştırmak için `ure agent guard` kullanılır:

```bash
ure agent guard \
  --label "gorev-42-refaktor" \
  --deny-glob ".env*" \
  --deny-glob "secrets/**" \
  --deny-glob "*.pem" \
  --max-deleted 3 \
  --max-entropy-delta 1.2 \
  --auto-revert=true \
  -- <ajan-komutu> [argumanlar...]
```

### Bayrakların Anlamı

| Bayrak | Görevi |
|---|---|
| `--label <label>` | Görev öncesi otomatik alınan taban checkpoint etiketi |
| `--deny-glob <glob>...` | Ajanın dokunması, değiştirmesi veya silmesi yasak olan dosya desenleri (birden çok kez verilebilir) |
| `--max-deleted <n>` | Tek bir görevde silinmesine izin verilen maksimum dosya sayısı |
| `--max-entropy-delta <float>` | İzin verilen maksimum Shannon entropi sıçraması (`ΔH`); fidye yazılımı/şifreli bozulma tespiti |
| `--auto-revert=true\|false` | Politika ihlali tespit edildiğinde çalışma alanını otomatik olarak taban checkpoint'e döndürür |

---

## 5. Patlama Yarıçapı (*Blast-Radius*) ve Shannon Entropi (`ΔH`) Analizi

### Shannon Entropi Neden Kritiktir?

Düz metin kaynak kodları, JSON/YAML yapılandırmaları ve log dosyaları genellikle **3.5 – 5.2 bit/bayt** aralığında entropiye sahiptir. Buna karşılık şifrelenmiş veri (fidye yazılımı saldırısı veya bozuk ikili yazma) neredeyse tamamen rastgele dağılım göstererek **7.5 – 8.0 bit/bayt** seviyesine sıçrar:

```text
H(X) = - Σ p(x) * log2(p(x))     (x ∈ [0..255] bayt değerleri)
ΔH   = H_sonra - H_önce
```

Örnek yorumlama tablosu:

| `ΔH` Değişimi | Tipik Neden | URE Eylemi |
|---|---|---|
| `0.00 – 0.40` | Normal kod veya yapılandırma düzenlemesi | İzin ver |
| `0.40 – 1.20` | Büyük veri eklemesi veya sıkıştırılmış varlık güncellemesi | İncele / günlükle |
| `> 1.20` (veya yapılandırılan eşik) | Beklenmedik şifreleme, ikili veri sızıntısı veya fidye yazılımı belirtisi | **Alarm, budama dondurma ve `--auto-revert=true` ile geri alma (`exit 5`)** |

### Patlama Yarıçapı Raporunun Bileşenleri

`ure agent guard --json` çalıştırıldığında şu karar göstergeleri üretilir:
- `diff`: eklenen, değişen ve silinen yollar ile entropi değişimi
- `violations`: ihlal açıklamaları (boşsa ihlal yok)
- `reverted`: otomatik geri alma uygulanıp uygulanmadığı
- `baseline_checkpoint_id`: görev öncesi alınan taban checkpoint
- `command_exit_code`: sarılan komutun çıkış kodu; ihlal yoksa `ure` da bu kodla çıkar

Geri alma, ajan kayıtlı dizinin tamamını silse veya görev Ctrl+C ile kesilse de çalışır. Tüm `URE_*` değişkenleri sarılan komutun ortamından çıkarılır. Komutun arkada bıraktığı süreçler denetimden önce sonlandırılır (Unix'te etkileşimli terminal hariç).

`--exclude` ile dışlanan dosyalar checkpoint'te yoktur. Böyle bir dosya yasaklı desenle eşleşip değişirse ihlal olarak bildirilir ama **geri alınamaz**. Korumak istediğiniz dosyayı dışlamayın.

---

## 6. Önerilen Otonom Ajan Çalışma Protokolü

Ajan sistem istemlerinize (*system prompt*) aşağıdaki deterministik kural setini ekleyebilirsiniz:

1. Çok dosyalı her değişiklikten önce `ure_checkpoint_create` çağır ve `label` alanına görev kimliğini yaz.
2. Riskli düzenlemelerden sonra `ure_checkpoint_diff` ile beklenmedik silme veya yasaklı yol dokunuşu olup olmadığını kontrol et.
3. Geri yükleme gerekirse doğrudan `ure_recovery_execute` çalıştırmadan önce `ure_recovery_plan` ve `ure_recovery_rehearsal` adımlarını uygula.
4. İşlem sonunda `ure_audit_verify` çalıştırarak denetim zincirinin sağlamlığını doğrula.

> [!CAUTION]
> **Önemli Güvenlik İlkesi:** Yapay zeka ajanına asla `URE_PASSPHRASE`, `URE_API_TOKEN` veya `ed25519.key` özel anahtarını görme/okuma yetkisi vermeyin. Mümkünse ajan sürecini `.ure/` dizini üzerinde yalnızca MCP üzerinden iletişim kuracak şekilde kısıtlayın.

---

## Sıradaki Adım

Tehdit modelini, Argon2id + AEAD zarf şifrelemeyi, Ed25519 dijital imzaları ve WORM fidye yazılımı direncini incelemek için [07 — Güvenlik ve Kriptografi](07-guvenlik-ve-kriptografi.md) belgesine geçin.
