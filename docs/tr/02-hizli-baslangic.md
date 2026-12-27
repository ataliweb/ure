# 02 — Hızlı Başlangıç: Kurulum, İlk Checkpoint ve İlk Kurtarma

[← Genel Bakış](01-genel-bakis.md) | [Mimari ve Protokol →](03-mimari-ve-protokol.md)

Bu rehberde **Universal Recovery Engine (URE) v0.1.0** ikili dosyasını Windows, Linux, macOS veya Docker ortamında kuracak; örnek bir proje ve SQLite veritabanı oluşturacak; şifreli ve imzalı bir checkpoint alacak; kasıtlı bir veri bozulması simüle edecek ve iki aşamalı atomik kurtarmayı uçtan uca gerçekleştireceksiniz.

---

## Ön Koşullar

- **Kaynaktan derlemek için:** Go `1.26+` (C/C++ derleyicisi, `gcc` veya MSVC **gerekmez**; `CGO_ENABLED=0` ile saf statik ikili dosya derlenir).
- **Konteynerle çalıştırmak için:** Docker Engine `24+` (isteğe bağlı Docker Compose).
- **SDK kullanımı için:** Python `3.10+`, Node.js `20+` veya PHP `8.1+` (CLI ikili dosyası ile iletişim kurmak için `ure` komutunun `PATH` üzerinde olması veya tam yolunun verilmesi yeterlidir).

---

## 1. Platforma Göre Kurulum

### Windows (PowerShell 5.1+ / 7+)

```powershell
# Depoyu klonlayın ve proje dizinine geçin
git clone https://github.com/universal-recovery-engine/ure.git
cd ure

# Sıfır-CGO statik ikili dosya derleme
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o bin\ure.exe .\cmd\ure

# Sürüm doğrulaması
.\bin\ure.exe version

# İsteğe bağlı: bin klasörünü kullanıcı PATH değişkenine ekleyin
$binDir = (Resolve-Path .\bin).Path
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$userPath;$binDir", "User")   # yeni terminalde geçerli olur
```

> [!NOTE]
> Windows PowerShell 5.1'de `&&` zincirleme operatörü çalışmaz; komutları yeni satırda veya `;` ile ayırarak çalıştırın.

### Linux

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure

CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ure ./cmd/ure
chmod +x bin/ure

# Sistem geneline kurulum (isteğe bağlı)
sudo install -m 0755 bin/ure /usr/local/bin/ure
ure version
```

### macOS (Apple Silicon & Intel)

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure

CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ure ./cmd/ure
chmod +x bin/ure
sudo install -m 0755 bin/ure /usr/local/bin/ure
ure version
```

Farklı bir hedef platform için çapraz derleme yapmak isterseniz:

```bash
# Linux amd64 için statik derleme
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/ure-linux-amd64 ./cmd/ure

# Linux arm64 için statik derleme
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/ure-linux-arm64 ./cmd/ure
```

### Docker

```bash
# İmajı yerel olarak derleyin
docker build -t ure:0.1.0 .

# CLI olarak tek seferlik çalıştırma
docker run --rm -v "$(pwd):/workspace" -w /workspace ure:0.1.0 version

# HTTP v1 servisi olarak başlatma (yalnızca loopback üzerinde)
docker run -d --name ure-daemon \
  -p 127.0.0.1:8420:8420 \
  -e URE_API_TOKEN="degistirin-en-az-32-karakter-rastgele-token" \
  -v ure_data:/data \
  -v "$(pwd)/config:/workspace/config" \
  ure:0.1.0 serve --init --addr 0.0.0.0:8420 --token-env URE_API_TOKEN

# Sağlık kontrolü (kimlik doğrulama gerektirmez)
curl -s http://127.0.0.1:8420/v1/healthz
# Çıktı: {"ok":true}
```

---

## 2. İlk Proje ve Çalışma Alanını Hazırlama

Küçük bir örnek uygulama dizini oluşturalım:

```bash
mkdir -p ure-demo/config ure-demo/data
cd ure-demo

cat << 'EOF' > config/app.yaml
app:
  name: siparis-servisi
  version: "1.0.0"
  port: 8080
features:
  yeni_odeme_akisi: false
EOF

cat << 'EOF' > config/routes.json
{
  "routes": ["/api/v1/orders", "/api/v1/health"]
}
EOF
```

### URE Deposunu Başlatma

Çalışma alanını `sha256` özetleme, `aes-256-gcm` zarf şifreleme ve `zstd` sıkıştırma ile başlatabilirsiniz. Şifreleme etkinleştirildiğinde parolayı ortam değişkeninden vermeniz gerekir:

```bash
# Linux / macOS
export URE_PASSPHRASE="ornek-gelistirici-parolasi-uzun-tutun"
ure init --storage ./.ure --hash sha256 --cipher aes-256-gcm --compression zstd --retain-count 20
```

```powershell
# Windows PowerShell
$env:URE_PASSPHRASE = "ornek-gelistirici-parolasi-uzun-tutun"
.\ure.exe init --storage .\.ure --hash sha256 --cipher aes-256-gcm --compression zstd --retain-count 20
```

> [!TIP]
> Şifreleme olmadan hızlı yerel test yapmak için `--cipher none` kullanabilirsiniz. Üretim verilerinde ise mutlaka `--cipher aes-256-gcm` veya `--cipher xchacha20-poly1305` tercih edin.

Oluşturulan `.ure/` dizin yapısını doğrulayın (`ure status`):

- `.ure/config.json` — Çalışma alanı yapılandırması
- `.ure/metadata.db` — SQLite WAL meta veri deposu
- `.ure/objects/` — İçerik adresli FastCDC parçaları (CAS)
- `.ure/manifests/` — Kanonik Merkle manifestleri ve `.sig` imzaları
- `.ure/journal/` — WAIJ çökme-kurtarma günlükleri
- `.ure/staging/` — İki aşamalı kurtarma hazırlama alanı

### İmzalama Anahtar Çifti Üretme ve Kaynak Kaydetme

```bash
# Ed25519 anahtar çifti oluştur
ure keygen --out-dir ./.ure/keys

# Korunacak dizini açıkça kaydet (geçici dosyaları hariç tut)
ure resource add --id app-config --kind directory --path ./config --exclude "*.tmp" --exclude "*.bak"

# Kayıtlı kaynakları listele
ure resource list
```

---

## 3. İlk Checkpoint Alma ve Doğrulama

```bash
# İmzalı ilk kontrol noktasını oluştur
ure checkpoint create \
  --label "ilk-temiz-durum" \
  --tag env=dev \
  --tag owner=platform \
  --sign-key ./.ure/keys/ed25519.key
```

JSON otomasyon çıktısı almak için `--json` bayrağını ekleyin:

```bash
ure checkpoint list --json
```

Oluşturulan kontrol noktasının kimliğini (örneğin `chk-20261227T002500Z-a1b2c3d4`) bir değişkene alıp derinlemesine bütünlük ve imza doğrulaması yapın:

```bash
CP_ID="<olusan-checkpoint-id>"

# Ayrıntılı inceleme
ure checkpoint inspect "$CP_ID"

# Kriptografik Merkle blok doğrulaması + Ed25519 imza kontrolü
ure checkpoint verify "$CP_ID" --pub-key ./.ure/keys/ed25519.pub
```

---

## 4. Hata Simülasyonu ve Güvenli Kurtarma

Şimdi tipik bir dağıtım hatasını simüle edelim: yapılandırmayı bozalım ve `routes.json` dosyasını yanlışlıkla silelim.

```bash
# Hatalı yapılandırma yaz
echo "BOZUK_YAML: {{{" > config/app.yaml

# Kritik dosyayı yanlışlıkla sil
rm config/routes.json

# Canlı çalışma dizini ile checkpoint arasındaki farkı incele
ure checkpoint diff "$CP_ID" working
```

Çıktıda `config/app.yaml` dosyasının değiştiği (`modified`), `config/routes.json` dosyasının silindiği (`deleted`) ve değişimin patlama yarıçapı ile entropi metrikleri görünür.

### Önce İzole Kurtarma Provası (*Recovery Rehearsal*)

Canlı dosyalarınıza dokunmadan geri yüklemenin gerçekten başarılı olacağını kanıtlayın:

```bash
ure recovery rehearsal "$CP_ID"
```

Prova geçici bir kum havuzu oluşturur, tüm blokları açar/deşifre eder, hash doğrulaması yapar, ölçülen **RTO** süresini raporlar ve kum havuzunu otomatik temizler.

### Kurtarma Planını İncele ve Uygula

```bash
# 1. Kuru çalıştırma (dry-run) planını gör
ure recovery plan "$CP_ID"

# 2. İki aşamalı atomik kurtarmayı çalıştır
ure recovery execute "$CP_ID" --approve
```

URE bu noktada arka planda otomatik olarak:
1. Politikayı ve manifest imzasını kontrol eder.
2. Mevcut bozuk durumun dahi geri alınabilmesi için sabitlenmiş bir **güvenlik kontrol noktası** (*safety checkpoint*) oluşturur.
3. Blokları `.ure/staging/<op_id>/` içinde birleştirir ve özetlerini yeniden doğrular.
4. Atomik değiştirme (*atomic swap*) ile `./config` dizinini temiz haline getirir.
5. Varsa `--health-http`, `--health-tcp` veya `--health-sqlite` yoklamalarını çalıştırır.
6. Tüm geçişleri hash-zincirli denetim defterine işler.

### Sonucu ve Denetim Defterini Doğrula

```bash
cat config/app.yaml
cat config/routes.json
ure audit verify
ure doctor
```

---

## 5. Tekrarlanan Hızlı Başlangıç Kontrol Listesi

Yeni bir projede URE'yi devreye alırken aşağıdaki sırayı izleyin:

1. `ure init` ile depoyu (üretimde şifrelemeli) başlatın.
2. `ure keygen` ile Ed25519 anahtarları üretin ve özel anahtarı güvenli bir kasaya (*secret manager*) taşıyın.
3. `ure resource add` ile yalnızca kritik yolları açıkça kaydedin.
4. `ure policy set` ile saklama sayısını, entropi eşiğini ve onay zorunluluğunu tanımlayın.
5. `.ure` dizinini `gitignore` içine ekleyin; şifreleme parolalarını ve `api.token` dosyasını asla depoya göndermeyin.
6. Belirli aralıklarla `ure checkpoint verify` ve `ure recovery rehearsal` çalıştırın.

---

## Sıradaki Adım

FastCDC parçalama algoritmasının, Merkle-DAG veri yapısının ve 12-durumlu WAIJ kurtarma makinesinin iç mekanizmalarını öğrenmek için [03 — Mimari ve Protokol](03-mimari-ve-protokol.md) belgesine geçin.
