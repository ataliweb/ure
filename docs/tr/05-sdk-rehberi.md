# 05 — SDK Rehberi: Python, TypeScript/Node.js, PHP ve Go

[← CLI Rehberi](04-cli-rehberi.md) | [Yapay Zeka Ajan Koruması ve MCP →](06-yapay-zeka-ajan-korumasi-mcp.md)

Tüm resmi URE SDK'ları aynı **URE v1** sözleşmesini, aynı yöntem semantiğini ve aynı çıkış/hata taksonomisini (`0..7`) paylaşır. Uygulamanızı yerel `ure` ikili dosyasına (**CLI-IPC**) veya çalışan bir `ure serve` servisine (**HTTP REST v1**) bağlayabilirsiniz.

---

## 1. Birleşik SDK API Matrisi

| İşlem | Python (`sdks/python/`) | TypeScript (`sdks/typescript/`) | PHP (`sdks/php/`) | Go (`pkg/uresdk/`) |
|---|---|---|---|---|
| Başlatma | `initialize()` | `initialize()` | `initialize()` | `uresdk.InitLocal(ctx, ...)` / `OpenLocal` |
| Kaynak ekle | `register_resource(...)` | `registerResource(...)` | `registerResource(...)` | `RegisterResource(ctx, ...)` |
| Kaynak sil | `unregister_resource(id)` | `unregisterResource(id)` | `unregisterResource($id)` | `UnregisterResource(ctx, id)` |
| Kaynak listele | `list_resources()` | `listResources()` | `listResources()` | `ListResources(ctx)` |
| Checkpoint al | `checkpoint(...)` | `checkpoint(...)` | `checkpoint(...)` | `CreateCheckpoint(ctx, ...)` |
| Listele | `list_checkpoints()` | `listCheckpoints()` | `listCheckpoints()` | `ListCheckpoints(ctx)` |
| İncele | `inspect(id)` | `inspect(id)` | `inspect($id)` | `InspectCheckpoint(ctx, id)` |
| Fark al | `diff(base_id, target_id)` | `diff(baseId, targetId)` | `diff($baseId, $targetId)` | `Diff(ctx, base, target)` |
| Doğrula | `verify(id)` | `verify(id)` | `verify($id)` | `Verify(ctx, id, pubKeyPath)` |
| Planla | `plan_recovery(id)` | `planRecovery(id)` | `planRecovery($id)` | `PlanRecovery(ctx, id)` |
| Kurtar | `recover(id, ...)` | `recover(id, ...)` | `recover($id, ...)` | `Recover(ctx, ...)` |
| Prova | `rehearsal(id, ...)` | `rehearsal(id, ...)` | `rehearsal($id, ...)` | `Rehearse(ctx, RehearseRequest{...})` |
| Saga başlat | `begin_transaction(...)` | `beginTransaction(...)` | `beginTransaction(...)` | `BeginTransaction(ctx, ...)` |
| Sağlık kontrolü | `health_check()` | `healthCheck()` | `healthCheck()` | `Status(ctx)` |
| Denetim doğrula | `verify_audit()` | `verifyAudit()` | `verifyAudit()` | `VerifyAudit(ctx)` |
| Kapat | `close()` / `with` | `close()` | `close()` | `Close()` |

**Bilinmesi gerekenler:**
- Her denemede yeni bir idempotency anahtarı kullanın; bitmiş bir işlemin anahtarı reddedilir.
- `prune()` kuru çalıştırma istemezseniz **siler**.
- `doctor()` sağlıksız durumda da raporu döndürür; `healthy` alanına bakın.
- Politika ayarlarken verilmeyen veya null alanlar değişmez; boş liste `immutable_globs` değerini temizler.
- SDK'lar çağrıyı kendiliğinden kesmez; yalnızca PHP, HTTP üzerinde 3600 saniye sonra keser.

### Taşıma Modları (*Dual Transport*)

```mermaid
flowchart LR
    App["Uygulama Kodu"] --> SDK["URE SDK (Python / TS / PHP / Go)"]
    SDK -->|"Yerel Mod (CLI-IPC)"| Bin["ure --json Alt Süreci"]
    SDK -->|"Uzak Mod (HTTP REST v1)"| Srv["ure serve (Bearer Token / TLS)"]
    Bin & Srv --> Core["URE v1 Çekirdek Motoru"]
```

---

## 2. Python 3.10+ SDK (`sdks/python/`)

Python SDK **sıfır zorunlu üçüncü taraf bağımlılıkla** (yalnızca standart kütüphane) çalışır; hem senkron `RecoveryEngine` hem de asenkron `AsyncRecoveryEngine` sınıflarını sağlar.

### Kurulum

```bash
pip install -e ./sdks/python
```

### Asenkron Kullanım ve Güvenli Transaction Scope

```python
import asyncio
import uuid
from ure import AsyncRecoveryEngine, UreIntegrityError, UrePolicyError


async def apply_v2_upgrade() -> None:
    # Uygulama yükseltme adımları (ör. config yazma, şema güncelleme)
    pass


async def run_safe_upgrade() -> None:
    async with AsyncRecoveryEngine(storage="./.ure", retention=20) as engine:
        await engine.initialize()
        await engine.register_resource(
            resource_id="app-config",
            kind="directory",
            path="./config",
        )

        # Bağlam yöneticisi (async with) otomatik olarak checkpoint alır.
        # Blok hatasız biterse commit eder; istisna fırlatılırsa iki aşamalı
        # atomik kurtarma ve kayıtlı telafileri ters sırada çalıştırır.
        async with engine.transaction(
            label="before-v2-upgrade",
            idempotency_key=f"upgrade-v2-{uuid.uuid4()}",
        ) as tx:
            await tx.add_compensation(
                name="webhook-iptal",
                kind="http",
                target="http://127.0.0.1:9000/rollback",
                method="POST",
                payload={"version": "2.0.0"},
            )
            await apply_v2_upgrade()
            report = await engine.verify(tx.checkpoint_id)
            if not report.valid:
                raise RuntimeError("Checkpoint bütünlük doğrulaması başarısız")


async def main() -> None:
    try:
        await run_safe_upgrade()
    except UreIntegrityError as exc:
        print(f"Kriptografik bütünlük hatası (exit 4): {exc}")
    except UrePolicyError as exc:
        print(f"Politika veya WORM engeli (exit 5): {exc}")


if __name__ == "__main__":
    asyncio.run(main())
```

### Senkron Kullanım (`with RecoveryEngine(...)`)

```python
from ure import HealthCheck, RecoveryEngine

with RecoveryEngine(storage="./.ure") as engine:
    engine.initialize()
    engine.register_resource(resource_id="orders-db", kind="sqlite", path="./data/orders.db")

    cp = engine.checkpoint(label="gunluk-yedek", tags={"env": "prod"})
    print("Checkpoint:", cp.id)

    rehearsal = engine.rehearsal(cp.id, health_checks=[HealthCheck("sqlite", "./data/orders.db")])
    print(f"Prova geçerli mi: {rehearsal.passed}, RTO: {rehearsal.rto_ms} ms")

    audit = engine.verify_audit()
    assert audit.valid, "Denetim zinciri bozulmuş!"
```

### HTTP Uzak Sunucu Bağlantısı

```python
import os
from ure import RecoveryEngine

with RecoveryEngine(
    endpoint="http://127.0.0.1:8420",
    api_token=os.environ["URE_API_TOKEN"],
) as engine:
    assert engine.health_check()["ok"] is True
    for cp in engine.list_checkpoints():
        print(cp.id, cp.label)
```

---

## 3. TypeScript / Node.js 20+ SDK (`sdks/typescript/`)

Tam TypeScript tip tanımları, çift taşıma (CLI-IPC ve HTTP REST v1), `TransactionScope` ve yapay zeka ajan sarmalayıcısı `AgentSandbox` içerir.

### Kurulum

```bash
cd sdks/typescript
npm install
npm run build
```

### Temel Kullanım ve Saga İşlemi

```typescript
import { RecoveryEngine } from "@universal-recovery-engine/sdk";

async function safeDeploy(): Promise<void> {
  const engine = new RecoveryEngine({
    storage: "./.ure",
    // HTTP modu için opsiyonel:
    // endpoint: "http://127.0.0.1:8420",
    // apiToken: process.env.URE_API_TOKEN,
  });

  try {
    await engine.initialize();
    await engine.registerResource({
      id: "app-config",
      kind: "directory",
      path: "./config",
      exclude: ["*.tmp"],
    });

    // Fonksiyon hatasız biterse commit, istisna fırlatırsa otomatik geri alma
    await engine.withTransaction("release-2-4-0", async (scope) => {
      await scope.addCompensation({
        name: "cdn-cache-geri-al",
        kind: "http",
        target: "http://127.0.0.1:9000/cdn/purge",
        method: "POST",
        payload: { release: "2.4.0" },
      });

      const diff = await engine.diff(scope.checkpointId, "working");
      console.log("Değişen dosya sayısı:", diff.added.length + diff.modified.length + diff.deleted.length);

      // Kurtarma provasını çalıştır
      const rehearsal = await engine.rehearsal(scope.checkpointId);
      if (!rehearsal.passed) {
        throw new Error("Kurtarma provası başarısız, işlem geri alınıyor");
      }
    }, { idempotencyKey: `rel-240-${Date.now()}` });
  } finally {
    await engine.close();
  }
}

void safeDeploy();
```

### `AgentSandbox` ile Otonom İşlem Güvenliği

```typescript
import { AgentSandbox, RecoveryEngine, UrePolicyError } from "@universal-recovery-engine/sdk";

async function runAgentSafely(): Promise<void> {
  const engine = new RecoveryEngine({ storage: "./.ure" });
  const sandbox = new AgentSandbox(engine, {
    denyGlobs: [".env*", "secrets/**"],
    maxDeleted: 5,
    maxEntropyDelta: 1.2,
  });

  try {
    await sandbox.run("refactor-task-42", async () => {
      // Ajan mutasyonunu burada gerçekleştirin
    });
  } catch (err) {
    // İhlalde çalışma alanı geri alınır ve UrePolicyError fırlatılır
    if (err instanceof UrePolicyError) console.error("Geri alındı:", err.message);
    else throw err;
  } finally {
    await engine.close();
  }
}

void runAgentSafely();
```

---

## 4. PHP 8.1+ SDK (`sdks/php/`)

PSR-4 uyumlu (`Ure\RecoveryEngine`), `declare(strict_types=1);` kullanan modern Composer paketidir.

### Kurulum

```bash
cd sdks/php
composer install
```

### Örnek Kullanım

```php
<?php

declare(strict_types=1);

use Ure\RecoveryEngine;
use Ure\Exception\PolicyException;
use Ure\Exception\HealthCheckException;

$engine = new RecoveryEngine(
    storage: './.ure',
    // HTTP modu için opsiyonel:
    // endpoint: 'http://127.0.0.1:8420',
    // apiToken: getenv('URE_API_TOKEN') ?: null,
);

try {
    $engine->initialize();
    $engine->registerResource(
        id: 'app-config',
        kind: 'directory',
        path: './config',
    );

    $tx = $engine->beginTransaction(
        label: 'fiyatlandirma-gecisi',
        idempotencyKey: 'price-mig-' . date('YmdHis'),
    );

    $tx->addCompensation(
        name: 'eski-cache-temizle',
        kind: 'file_delete',
        target: './cache/pricing.json',
    );

    try {
        // Riskli PHP geçiş mantığı burada çalışır
        $verify = $engine->verify($tx->checkpointId);
        if (!$verify['valid']) {
            throw new \RuntimeException('Manifest doğrulaması başarısız');
        }
        $tx->commit();
    } catch (\Throwable $e) {
        $tx->abort(approve: true);
        throw $e;
    }
} catch (PolicyException $e) {
    error_log('Politika engeli (exit 5): ' . $e->getMessage());
} catch (HealthCheckException $e) {
    error_log('Sağlık kontrolü düştü, otomatik geri dönüldü (exit 6): ' . $e->getMessage());
} finally {
    $engine->close();
}
```

---

## 5. Go SDK (`pkg/uresdk/`)

Go uygulamaları `ure` ikili dosyasını ayrı bir alt süreç olarak çağırmadan doğrudan gömülü olarak veya uzak HTTP v1 istemcisi üzerinden kullanabilir.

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

	chk, err := client.CreateCheckpoint(ctx, uresdk.CheckpointRequest{Label: "go-servis-gecisi"})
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

---

## 6. Birleşik Hata Eşleştirme Tablosu

Tüm SDK'lar CLI çıkış kodlarını ve HTTP hata yanıtlarını aynı kavramsal hata sınıflarına dönüştürür:

| Exit Kodu | URE Hata Kodu | Python | TypeScript | PHP |
|---|---|---|---|---|
| `1` | `ERR_INTERNAL` / `ERR_IO` | `UreError` | `UreError` | `UreException` |
| `2` | `ERR_INVALID_INPUT` / `ERR_CONFIG` | `UreValidationError` | `UreValidationError` | `ValidationException` |
| `3` | `ERR_NOT_FOUND` | `UreNotFoundError` | `UreNotFoundError` | `NotFoundException` |
| `4` | `ERR_INTEGRITY` / `ERR_SIGNATURE` / `ERR_CRYPTO` | `UreIntegrityError` | `UreIntegrityError` | `IntegrityException` |
| `5` | `ERR_POLICY` / `ERR_APPROVAL_REQUIRED` / `ERR_WORM_LOCKED` | `UrePolicyError` | `UrePolicyError` | `PolicyException` |
| `6` | `ERR_HEALTH_CHECK_FAILED` | `UreHealthCheckError` | `UreHealthCheckError` | `HealthCheckException` |
| `7` | `ERR_LOCKED` | `UreLockError` | `UreLockError` | `LockException` |

> [!WARNING]
> Otomatik geri alma da başarısız olursa değişiklikleriniz yerinde kalır. Python özgün istisnaya not ekler ve `tx.abort_error` alanını doldurur; TypeScript ve PHP "could not be rolled back" hatası fırlatır (özgün hata: `cause` / `getPrevious()`). `ure tx abort <tx-id> --approve` ile yeniden deneyin; tamamlanan telafiler tekrarlanmaz.

> [!TIP]
> SDK istemcinizi her zaman `with` / `async with` (Python), `try { ... } finally { await engine.close(); }` (TypeScript / PHP) veya `defer client.Close()` (Go) ile kapatın. Bu alışkanlık açık dosya tanıtıcılarının ve HTTP bağlantılarının sızmasını önler.

---

## Sıradaki Adım

Otonom yapay zeka kodlama ajanlarını Model Context Protocol (MCP) ve patlama yarıçapı kalkanıyla güvenli biçimde çalıştırmak için [06 — Yapay Zeka Ajan Koruması ve MCP](06-yapay-zeka-ajan-korumasi-mcp.md) belgesine geçin.
