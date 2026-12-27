# Example: PHP Application Deployment Guard

This example demonstrates embedding URE into a PHP 8.1+ deployment or administrative settings script using the PSR-4 `Ure\RecoveryEngine` SDK.

## Scenario

A PHP application updates its generated configuration file (`config/runtime.php` or `config/app.json`) and clears/rebuilds caches. Wrapping the change in a URE transaction ensures failed validation rolls the config directory back atomically.

## Complete Script (`deploy-settings.php`)

```php
<?php

declare(strict_types=1);

require __DIR__ . '/vendor/autoload.php';

use Ure\RecoveryEngine;

$storage = __DIR__ . '/.ure';
$configFile = __DIR__ . '/config/app.json';

$engine = new RecoveryEngine(
    storage: $storage,
    binary: 'ure',
);

try {
    $engine->initialize(hash: 'sha256', compression: 'zstd', retainCount: 15);
    $engine->registerResource(
        id: 'php-config',
        kind: 'directory',
        path: __DIR__ . '/config',
        excludes: ['*.cache', '*.tmp'],
    );

    $tx = $engine->beginTransaction(
        label: 'php-settings-update',
        idempotencyKey: 'php-cfg-' . date('Ymd-His'),
    );

    try {
        $tx->addCompensation(
            name: 'drop-maintenance-flag',
            kind: 'file_delete',
            target: __DIR__ . '/config/maintenance.flag',
        );

        file_put_contents(__DIR__ . '/config/maintenance.flag', "on\n");

        // Write updated config
        $candidate = ['app_env' => 'production', 'debug' => true]; // Oops: debug=true!
        file_put_contents($configFile, json_encode($candidate, JSON_PRETTY_PRINT));

        // Guard validation
        if ($candidate['app_env'] === 'production' && $candidate['debug'] === true) {
            throw new \RuntimeException('Refusing debug=true in production!');
        }

        unlink(__DIR__ . '/config/maintenance.flag');
        $tx->commit();
    } catch (\Throwable $e) {
        $tx->abort(approve: true);
        fwrite(STDERR, "Rolled back cleanly: {$e->getMessage()}\n");
        exit(1);
    }
} finally {
    $engine->close();
}
```

## Production Tip

Under PHP-FPM, prefer running `ure serve --addr 127.0.0.1:8420` as a separate OS user and connecting the PHP SDK over HTTP mode (`baseUrl`, `token`) so web worker processes do not hold direct file ownership over `.ure/keys/ed25519.key`.
