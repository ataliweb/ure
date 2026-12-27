# 05 — SDK Rehberi: Python, TypeScript/Node.js, PHP ve Go

[← CLI Rehberi](04-cli-rehberi.md) | [Yapay Zeka Ajan Koruması ve MCP →](06-yapay-zeka-ajan-korumasi-mcp.md)

Tüm resmi URE SDK'ları aynı **URE v1** sözleşmesini, aynı yöntem semantiğini ve aynı çıkış/hata taksonomisini (`0..7`) paylaşır. Uygulamanızı yerel `ure` ikili dosyasına (**CLI-IPC**) veya çalışan bir `ure serve` servisine (**HTTP REST v1**) bağlayabilirsiniz.

---

## 1. Birleşik SDK API Matrisi

| İşlem | Python (`sdks/python/`) | TypeScript (`sdks/typescript/`) | PHP (`sdks/php/`) | Go (`pkg/uresdk/`) |
|---|---|---|---|---|
| Başlatma | `initialize()` | `initialize()` | `initialize()` | `Initialize(ctx)` |
| Kaynak ekle | `register_resource(...)` | `registerResource(...)` | `registerResource(...)` | `RegisterResource(ctx, ...)` |
| Kaynak sil | `unregister_resource(id)` | `unregisterResource(id)` | `unregisterResource($id)` | `UnregisterResource(ctx, id)` |
| Kaynak listele | `list_resources()` | `listResources()` | `listResources()` | `ListResources(ctx)` |
| Checkpoint al | `checkpoint(...)` | `checkpoint(...)` | `checkpoint(...)` | `Checkpoint(ctx, ...)` |
| Listele | `list_checkpoints()` | `listCheckpoints()` | `listCheckpoints()` | `ListCheckpoints(ctx)` |
| İncele | `inspect(id)` | `inspect(id)` | `inspect($id)` | `Inspect(ctx, id)` |
| Fark al | `diff(base_id, target_id)` | `diff(baseId, targetId)` | `diff($baseId, $targetId)` | `Diff(ctx, base, target)` |
| Doğrula | `verify(id)` | `verify(id)` | `verify($id)` | `Verify(ctx, id)` |
| Planla | `plan_recovery(id)` | `planRecovery(id)` | `planRecovery($id)` | `PlanRecovery(ctx, id)` |
| Kurtar | `recover(id, ...)` | `recover(id, ...)` | `recover($id, ...)` | `Recover(ctx, ...)` |
| Prova | `rehearsal(id, ...)` | `rehearsal(id, ...)` | `rehearsal($id, ...)` | `Rehearsal(ctx, ...)` |
| Saga başlat | `begin_transaction(...)` | `beginTransaction(...)` | `beginTransaction(...)` | `BeginTransaction(ctx, ...)` |
| Sağlık kontrolü | `health_check()` | `healthCheck()` | `healthCheck()` | `HealthCheck(ctx)` |
| Denetim doğrula | `verify_audit()` | `verifyAudit()` | `verifyAudit()` | `VerifyAudit(ctx)` |
| Kapat | `close()` / `with` | `close()` | `close()` | `Close()` |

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
            idempotency_key="upgrade-v2-001",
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
from ure import RecoveryEngine

with RecoveryEngine(storage="./.ure") as engine:
    engine.initialize()
    engine.register_resource(resource_id="orders-db", kind="sqlite", path="./data/orders.db")

    cp = engine.checkpoint(label="gunluk-yedek", tags={"env": "prod"})
    print("Checkpoint:", cp.id)

    rehearsal = engine.rehearsal(cp.id, health_sqlite="./data/orders.db")
    print(f"Prova geçerli mi: {rehearsal.valid}, RTO: {rehearsal.rto_ms} ms")

    audit = engine.verify_audit()
    assert audit.valid, "Denetim zinciri bozulmuş!"
```

### HTTP Uzak Sunucu Bağlantısı

```python
import os
from ure import RecoveryEngine

with RecoveryEngine(
    base_url="http://127.0.0.1:8420",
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
import { RecoveryEngine, TransactionScope } from "@universal-recovery-engine/sdk";

async function safeDeploy(): Promise<void> {
  const engine = new RecoveryEngine({
    storage: "./.ure",
    // HTTP modu için opsiyonel:
    // baseUrl: "http://127.0.0.1:8420",
    // apiToken: process.env.URE_API_TOKEN,
  });

  try {
    await engine.initialize();
    await engine.registerResource({
      resourceId: "app-config",
      kind: "directory",
      path: "./config",
      exclude: ["*.tmp"],
    });

    const tx = new TransactionScope(engine, {
      label: "release-2-4-0",
      idempotencyKey: "rel-240",
    });

    await tx.run(async (scope) => {
      await scope.addCompensation({
        name: "cdn-cache-geri-al",
        kind: "http",
        target: "http://127.0.0.1:9000/cdn/purge",
        method: "POST",
        payload: { release: "2.4.0" },
      });

      const diff = await engine.diff(scope.checkpointId, "working");
      console.log("Değişen dosya sayısı:", diff.changes.length);

      // Kurtarma provasını çalıştır
      const rehearsal = await engine.rehearsal(scope.checkpointId);
      if (!rehearsal.valid) {
        throw new Error("Kurtarma provası başarısız, işlem geri alınıyor");
      }
    });
  } finally {
    await engine.close();
  }
}

void safeDeploy();
```

### `AgentSandbox` ile Otonom İşlem Güvenliği

```typescript
import { AgentSandbox, RecoveryEngine } from "@universal-recovery-engine/sdk";

async function runAgentSafely(): Promise<void> {
  const engine = new RecoveryEngine({ storage: "./.ure" });
  const sandbox = new AgentSandbox(engine, {
    label: "refactor-task-42",
    denyGlobs: [".env*", "secrets/**"],
    maxDeleted: 5,
    maxEntropyDelta: 1.2,
    autoRevert: true,
  });

  try {
    const result = await sandbox.execute(async () => {
      // Ajan mutasyonunu burada gerçekleştirin
    });
    console.log("İzinli mi:", result.allowed, "Geri alındı mı:", result.reverted);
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
use Ure\Exceptions\UrePolicyException;
use Ure\Exceptions\UreHealthCheckException;

$engine = new RecoveryEngine(
    storage: './.ure',
    // HTTP modu için opsiyonel:
    // baseUrl: 'http://127.0.0.1:8420',
    // apiToken: getenv('URE_API_TOKEN') ?: null,
);

try {
    $engine->initialize();
    $engine->registerResource(
        resourceId: 'app-config',
        kind: 'directory',
        path: './config',
    );

    $tx = $engine->beginTransaction(
        label: 'fiyatlandirma-gecisi',
        idempotencyKey: 'price-mig-2026-12',
    );

    $tx->addCompensation(
        name: 'eski-cache-temizle',
        kind: 'file_delete',
        target: './cache/pricing.json',
    );

    try {
        // Riskli PHP geçiş mantığı burada çalışır
        $verify = $engine->verify($tx->checkpointId());
        if (!$verify['valid']) {
            throw new \RuntimeException('Manifest doğrulaması başarısız');
        }
        $tx->commit();
    } catch (\Throwable $e) {
        $tx->abort(approve: true);
        throw $e;
    }
} catch (UrePolicyException $e) {
    error_log('Politika engeli (exit 5): ' . $e->getMessage());
} catch (UreHealthCheckException $e) {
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

	client, err := uresdk.New(uresdk.Config{
		Storage: "./.ure",
		// Uzak HTTP modu için:
		// BaseURL:  "http://127.0.0.1:8420",
		// APIToken: os.Getenv("URE_API_TOKEN"),
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	if err := client.Initialize(ctx); err != nil {
		log.Fatal(err)
	}

	if err := client.RegisterResource(ctx, uresdk.ResourceInput{
		ID:   "app-config",
		Kind: "directory",
		Path: "./config",
	}); err != nil {
		log.Fatal(err)
	}

	cp, err := client.Checkpoint(ctx, uresdk.CheckpointOptions{
		Label: "go-servis-gecisi",
		Tags:  map[string]string{"env": "prod"},
	})
	if err != nil {
		log.Fatal(err)
	}

	rep, err := client.Rehearsal(ctx, cp.ID, uresdk.RehearsalOptions{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Checkpoint: %s | Prova geçerli: %v | RTO: %d ms\n", cp.ID, rep.Valid, rep.RTOMs)
}
```

---

## 6. Birleşik Hata Eşleştirme Tablosu

Tüm SDK'lar CLI çıkış kodlarını ve HTTP hata yanıtlarını aynı kavramsal hata sınıflarına dönüştürür:

| Exit Kodu | URE Hata Kodu | Python | TypeScript | PHP |
|---|---|---|---|---|
| `1` | `ERR_INTERNAL` / `ERR_IO` | `UreError` | `UreError` | `UreException` |
| `2` | `ERR_INVALID_INPUT` / `ERR_CONFIG` | `UreConfigError` | `UreValidationError` | `UreValidationException` |
| `3` | `ERR_NOT_FOUND` | `UreNotFoundError` | `UreNotFoundError` | `UreNotFoundException` |
| `4` | `ERR_INTEGRITY` / `ERR_SIGNATURE` / `ERR_CRYPTO` | `UreIntegrityError` | `UreIntegrityError` | `UreIntegrityException` |
| `5` | `ERR_POLICY` / `ERR_APPROVAL_REQUIRED` / `ERR_WORM_LOCKED` | `UrePolicyError` | `UrePolicyError` | `UrePolicyException` |
| `6` | `ERR_HEALTH_CHECK_FAILED` | `UreHealthCheckError` | `UreHealthCheckError` | `UreHealthCheckException` |
| `7` | `ERR_LOCKED` | `UreLockedError` | `UreLockedError` | `UreLockedException` |

> [!TIP]
> SDK istemcinizi her zaman `with` / `async with` (Python), `try { ... } finally { await engine.close(); }` (TypeScript / PHP) veya `defer client.Close()` (Go) ile kapatın. Bu alışkanlık açık dosya tanıtıcılarının ve HTTP bağlantılarının sızmasını önler.

---

## Sıradaki Adım

Otonom yapay zeka kodlama ajanlarını Model Context Protocol (MCP) ve patlama yarıçapı kalkanıyla güvenli biçimde çalıştırmak için [06 — Yapay Zeka Ajan Koruması ve MCP](06-yapay-zeka-ajan-korumasi-mcp.md) belgesine geçin.
