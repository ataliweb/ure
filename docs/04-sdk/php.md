# PHP SDK (`sdks/php/`)

The URE PHP SDK targets **PHP 8.1+** with `strict_types=1`, PSR-4 autoloading under namespace `Ure\`, and Composer packaging (`sdks/php/composer.json`). It supports both CLI-IPC (invoking the `ure` static binary safely with escaped argument arrays—never shell string interpolation) and HTTP REST v1 (`ure serve`).

## Installation & Validation

```bash
cd sdks/php
composer validate --strict
php -l src/*.php
composer test
```

Include Composer's autoloader in your application:

```php
<?php

declare(strict_types=1);

require __DIR__ . '/vendor/autoload.php';
```

## Quickstart (CLI-IPC Mode)

```php
<?php

declare(strict_types=1);

use Ure\RecoveryEngine;

$engine = new RecoveryEngine(
    storage: __DIR__ . '/.ure',
    binary: 'ure',
);

try {
    $engine->initialize(hash: 'sha256', compression: 'zstd', retainCount: 20);
    $engine->registerResource(
        id: 'app-config',
        kind: 'directory',
        path: __DIR__ . '/config',
        excludes: ['*.tmp', '*.cache'],
    );

    $checkpoint = $engine->checkpoint(
        label: 'pre-composer-deploy',
        tags: ['app' => 'portal', 'env' => 'prod'],
    );

    $verify = $engine->verify($checkpoint['id']);
    if (!($verify['valid'] ?? false)) {
        throw new \RuntimeException('Checkpoint integrity check failed.');
    }

    $rehearsal = $engine->rehearsal($checkpoint['id']);
    var_dump($rehearsal);
} finally {
    $engine->close();
}
```

## HTTP REST v1 Mode

```php
<?php

declare(strict_types=1);

use Ure\RecoveryEngine;

$token = getenv('URE_API_TOKEN');
if ($token === false || $token === '') {
    throw new \RuntimeException('URE_API_TOKEN is required for HTTP transport.');
}

$engine = new RecoveryEngine(
    baseUrl: 'http://127.0.0.1:8420',
    token: $token,
);

$health = $engine->healthCheck();
$list = $engine->listCheckpoints();
$audit = $engine->verifyAudit();
```

## Guarded Transaction Pattern

```php
$tx = $engine->beginTransaction(label: 'settings-update', idempotencyKey: 'cfg-2026-01');

try {
    $tx->addCompensation(
        name: 'cleanup-temp-flag',
        kind: 'file_delete',
        target: __DIR__ . '/config/migration.lock',
    );

    applyApplicationSettings();

    $tx->commit();
} catch (\Throwable $e) {
    $tx->abort(approve: true);
    throw $e;
}
```

## PHP Runtime Security Guidance

1. Never pass untrusted request query parameters directly into `registerResource($id, $kind, $path)`.
2. Prefer HTTP mode (`ure serve` bound to `127.0.0.1:8420`) under PHP-FPM so worker pools don't inherit direct write permissions over `<storage>/keys/ed25519.key` or raw CLI execution rights.
3. Always map exceptions to HTTP 500/503/409 responses without leaking Bearer tokens or DSNs into browser output.

See also: [PHP Application Example](../12-examples/php-application.md) and [Error Handling](error-handling.md).
