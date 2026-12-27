# 01 — Genel Bakış: Vizyon, Felsefe ve Dürüst Sınırlar

[← Türkçe Dizin](INDEX.md) | [Hızlı Başlangıç →](02-hizli-baslangic.md)

## Giriş: Kurtarma Neden Birinci Sınıf Bir Altyapı Problemidir?

Yazılım geliştirme dünyası **dağıtım hızı**, **otomasyon** ve **otonom ajanlar** konusunda olağanüstü bir ivme kazandı. Ancak aynı hız, bir hata meydana geldiğinde sistemi güvenli bir önceki duruma döndürme (*rollback / recovery*) kapasitemizi çoğu zaman geride bırakıyor.

Bir üretim veritabanı geçişi (*migration*) yarısında başarısız olduğunda, bir dağıtım betiği kritik yapılandırma dosyalarını bozduğunda, bir fidye yazılımı çalışma dizinini şifrelemeye başladığında ya da bir kodlama ajanı yanlış bir regex ile onlarca dosyayı sildiğinde mühendisin en çok ihtiyaç duyduğu şey şudur:

> *"Tam olarak ne değişti, elimdeki geri dönüş noktası gerçekten sağlam mı, geri alırken elektrik kesilirse sistem daha da kötüye gider mi ve kurtarma işlemi bittikten sonra uygulama gerçekten sağlıklı ayağa kalktı mı?"*

**Universal Recovery Engine (URE)**, bu dört soruya tahminlerle değil **kriptografik kanıtlarla ve deterministik durum makineleriyle** yanıt veren açık kaynaklı bir kurtarma motorudur.

---

## Mühendislik Felsefesi

URE'nin her tasarım kararı altı değişmez mühendislik ilkesine dayanır:

### 1. Önce Güvenilirlik ve Çökmeye Dayalı Tasarım (*Crash-Only Design*)
Bir kurtarma mekanizması, kurtardığı operasyondan **kesinlikle daha güvenli** olmalıdır. URE, hedeflenen canlı dosyaların üzerine yeni veriyi doğrudan yazmaz. Tüm bloklar önce `.ure/staging/<op_id>/` alanında birleştirilir, kriptografik olarak doğrulanır ve ancak ondan sonra iki aşamalı atomik değiştirme (*two-phase staged swap*) uygulanır. Her durum geçişi `.ure/journal/<op_id>.json` **Write-Ahead Intent Journal (WAIJ)** günlüğüne yazıldığı için süreç herhangi bir noktada `SIGKILL` ile sonlandırılsa bile `ure doctor --heal` sistemi tutarlı hale getirir.

### 2. Bütünlük, Özgünlük ve Gizlilik Ayrımı
Kriptografide kavramlar birbirine karıştırılmaz:
- **Bütünlük (*Integrity*):** FastCDC parçaları ve kanonik Merkle manifestleri üzerindeki `sha256` veya `blake2b-256` özetleri.
- **Özgünlük (*Authenticity*):** Güvenilir anahtar çiftiyle (`ure keygen`) üretilmiş ayrık **Ed25519** dijital imzalar.
- **Gizlilik (*Confidentiality*):** **Argon2id** (veya harici KEK) ile korunan **AES-256-GCM** / **XChaCha20-Poly1305** zarf şifreleme.
- **İnkar Edilemezlik / Değiştirilemez Denetim:** Her kaydın bir önceki kaydın özetini içerdiği hash-zincirli denetim defteri.

### 3. Açık Kayıt ve Sıfır Gizli Tarama
URE hiçbir zaman geliştiriciden habersiz tüm diski taramaz. Yalnızca `ure resource add` (veya SDK'daki `register_resource`) ile açıkça kaydedilmiş dosya, dizin, SQLite, PostgreSQL veya özel kaynakları izler.

### 4. Sıfır Bulut ve SaaS Kilitlenmesi (*Zero Lock-in*)
URE kullanmak için hesap açmanıza, lisans sunucusuna bağlanmanıza veya telemetri paylaşmanıza gerek yoktur. Tamamen çevrimdışı ve izole (*air-gapped*) ağlarda çalışır. İsteyen ekipler uzak çoğaltma için kendi S3 uyumlu depolarını (MinIO, Ceph RGW, Cloudflare R2, AWS S3) bağlayabilir.

### 5. Çok Dilli Eşitlik (*Polyglot Parity*)
İster Python, ister TypeScript/Node.js, ister PHP 8.1+, ister Go, ister doğrudan CLI veya HTTP API kullanın; tüm istemciler aynı **URE v1** sözleşmesini ve aynı hata/çıkış kodu taksonomisini paylaşır. Bir geliştirici 10 satırdan kısa kodla checkpoint alabilir, doğrulayabilir ve güvenli işlem bloğu açabilir.

### 6. Dürüst Dağıtık Sistem Garantileri
URE pazarlama dili kullanmaz. Atomik `rename` garantisinin dosya başına olduğunu, tüm kurtarma için olmadığını, veritabanı mantıksal anlık görüntü sınırlarını ve dış API yan etkileri için Saga telafi zorunluluğunu açıkça belgeler.

---

## Temel Kullanım Senaryoları

| Senaryo | Sorun | URE Çözümü |
|---|---|---|
| **Uygulama Yükseltmesi ve Dağıtım** | Sürüm geçişinde yapılandırma ve yerel veri uyumsuzluğu nedeniyle kesinti yaşanması | Dağıtım öncesi imzalı checkpoint, `--health-http` doğrulamalı kurtarma; sağlık kontrolü düşerse otomatik geri alma (`exit 6`) |
| **Veritabanı Şema Geçişleri** | Yarım kalan SQLite veya PostgreSQL migrasyonlarının veriyi tutarsız bırakması | SQLite çevrimiçi anlık görüntü + `PRAGMA integrity_check` provası, PostgreSQL için satır yedeği (tablo tanımları dahil değildir) |
| **Otonom Yapay Zeka Kodlama Ajanları** | Ajanların `.env` dosyalarına dokunması, kritik modülleri silmesi veya hatalı refaktör üretmesi | `ure mcp serve` ile kontrollü araç erişimi ve `ure agent guard` ile `--deny-glob`, `--max-deleted`, `ΔH` entropi kalkanı |
| **CI/CD ve Otomatik Kalite Kapıları** | Yedeklerin hiç test edilmeden yalnızca arşivlenmesi | Her gece veya dağıtım öncesi `ure recovery rehearsal` çalıştırarak RTO sertifikası ve doğrulama raporu üretme |
| **Fidye Yazılımı (*Ransomware*) Savunması** | Zararlı yazılımın dosyaları yüksek entropili veriye dönüştürüp yedekleri silmesi | `--worm-hours` saklama kilidi, `max-entropy-delta` eşiği, değiştirilemez glob koruması ve S3 Object Lock çoğaltması |
| **Mikroservis İş Akışları** | Dosya güncellemesi başarılı olup harici ödeme/bildirim API çağrısının başarısız olması | `ure tx begin` + `ure tx compensate` (HTTP/SQL/dosya silme) + idempotent `tx abort` ters sıra telafisi |

---

## URE'nin Kapsamı Dışındakiler (*Non-Goals*)

URE'yi doğru konumlandırmak için bilinçli olarak **çözmeye çalışmadığı** problemler:

1. **Tam Disk İmajı / Hypervisor Yedeği Değildir:** Blok aygıtı (`/dev/sda`), işletim sistemi çekirdeği veya sanal makine canlı bellek (*RAM*) görüntüsü almaz. Uygulama ve çalışma alanı düzeyinde çalışır.
2. **Git'in Yerine Geçmez:** Kaynak kodu dallanma (*branching*), satır bazlı kod inceleme (*PR*), üç yönlü birleştirme (*merge*) için Git kullanmaya devam edin. URE, çalışma zamanı durumunu, veritabanlarını, yapılandırmaları ve yüksek riskli değişiklikleri korur.
3. **Sürekli Çoğaltma (*CDC Streaming / Replication*) Motoru Değildir:** Alt saniye gecikmeli aktif-aktif veritabanı replikasyonu veya Raft/Paxos tabanlı konsensüs kümesi yerine geçmez.
4. **Dış API'ler İçin Sihirli Geri Alma Yapmaz:** Gönderilmiş bir e-postayı geri çekemez veya tamamlanmış bir kredi kartı çekimini veritabanı gibi "silip geri yükleyemez". Bu tür yan etkiler açıkça tanımlanmış **idempotent Saga telafi işlemleriyle** yönetilir.
5. **Üçüncü Taraf Kodları Otomatik Çalıştırmaz:** Kurtarılan ikili dosyalar veya betikler asla URE tarafından otomatik yürütülmez. Sağlık kontrolü komutları güvenilmeyen manifestlerden değil, yalnızca yerel güvenilir yapılandırmadan okunur.

---

## Dürüst Sistem Sınırları

Mühendislik şeffaflığı gereği aşağıdaki teknik sınırların üretim tasarımında göz önünde bulundurulması gerekir:

```mermaid
flowchart TD
    Action["Kurtarma Kapsamındaki İşlem"] --> Type{"Kaynak Türü Nedir?"}
    Type -->|"Yerel Dosyalar"| SameFS["Hedefin Yanına Kopya + Atomik Rename (Dosya Başına Atomik, Bütünü Günlüklü)"]
    Type -->|"SQLite / PostgreSQL"| DB["Anlık Görüntü Tutarlılığı (VACUUM INTO / Mantıksal Dump; Eşzamanlı Yazmalar İçin Kesinti Penceresi Planlayın)"]
    Type -->|"Harici HTTP / E-posta / Ödeme"| Ext["ACID Rollback Yok → Dağıtık Saga & İdempotent Telafi Zorunlu"]
```

- **Dosya Başına Atomiklik:** Her dosya hedefinin yanına kopyalanıp `rename` ile yerine konur; `.ure` başka bir diskte olabilir. Çok dosyalı bir kurtarma tek bir atomik adım değildir: kısa süre eski ve yeni dosyalar bir arada görülebilir. Yarıda kalırsa `ure doctor --heal` geri alır.
- **Yedeklenmeyenler:** Boş dizinler, dizin izinleri, Windows ACL'leri, genişletilmiş öznitelikler ve sabit bağlantılar (*hard link*).
- **Değişmemiş Dosya Kısayolu:** `--parent` ile boyutu ve değişiklik zamanı aynı kalan dosya yeniden okunmaz. İçeriği değiştirip zamanı eski haline getiren araçlar varsa `--parent` kullanmayın.
- **Windows Dosya Kilitleme Davranışı:** Windows üzerinde başka bir sürecin açık tuttuğu dosya/SQLite bağlantıları atomik değiştirme sırasında kilit hatasına (`sharing violation`) yol açabilir. Kurtarma öncesinde hedef dosyaları tutan uygulama süreçlerinin durdurulması veya kontrollü yeniden başlatılması gerekir.
- **Aynı Makinedeki Root / SYSTEM Tehdidi:** URE'nin WORM kilidi normal kullanıcı ve ajan süreçlerine karşı mantıksal silme koruması sağlar; ancak işletim sisteminde tam yönetici yetkisi ele geçirilmişse yerel `.ure` dizini risk altındadır. Gerçek felaket izolasyonu için uzak S3 Object Lock çoğaltması uygulanmalıdır.
- **Çok Düğümlü Kilitlenme:** `workspace.lock` yerel dosya tabanlı özel kilit sağlar. Birden çok sunucunun aynı çalışma alanına eşzamanlı yazacağı dağıtık ortamlarda harici koordinasyon ve PostgreSQL meta veri arka ucu gerekir.
- **Ölçüm Şeffaflığı:** README'deki sayılar tek bir dizüstü bilgisayardan alınmıştır. Gerçek donanım değerlerinizi her zaman kendi ortamınızda `go test -bench=. -benchmem ./...` ve `ure recovery rehearsal` ile ölçün.

---

## Sıradaki Adım

Kurulum yapmak, ilk çalışma alanınızı oluşturmak ve 5 dakika içinde kasıtlı bir bozulmadan otomatik kurtarma gerçekleştirmek için [02 — Hızlı Başlangıç](02-hizli-baslangic.md) rehberine geçin.
