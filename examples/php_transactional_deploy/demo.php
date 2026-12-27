<?php

declare(strict_types=1);

/**
 * Real-world URE PHP 8.1+ SDK demo: transactional release deployment with
 * compensating webhook registration and automatic rollback on failure.
 *
 * Prerequisites:
 *   composer install (or register PSR-4 autoloading for Ure\ => sdks/php/src/)
 *
 * Run from repository root:
 *   php examples/php_transactional_deploy/demo.php
 */

spl_autoload_register(static function (string $class): void {
    $prefix = 'Ure\\';
    if (!str_starts_with($class, $prefix)) {
        return;
    }
    $relative = str_replace('\\', DIRECTORY_SEPARATOR, substr($class, strlen($prefix)));
    $file = dirname(__DIR__, 2) . '/sdks/php/src/' . $relative . '.php';
    if (is_file($file)) {
        require $file;
    }
});

use Ure\RecoveryEngine;
use Ure\Transaction;

$tmpBase = sys_get_temp_dir() . DIRECTORY_SEPARATOR . 'ure-php-demo-' . bin2hex(random_bytes(4));
$storageDir = $tmpBase . DIRECTORY_SEPARATOR . '.ure';
$releaseDir = $tmpBase . DIRECTORY_SEPARATOR . 'release';
mkdir($releaseDir, 0755, true);

$envFile = $releaseDir . DIRECTORY_SEPARATOR . 'release.json';
$stableConfig = json_encode(['version' => '3.2.0', 'maintenance' => false], JSON_PRETTY_PRINT) . "\n";
file_put_contents($envFile, $stableConfig);

$binary = getenv('URE_BINARY') ?: null;
$engine = new RecoveryEngine(storage: $storageDir, binaryPath: $binary);

try {
    echo "[1/5] Initializing URE workspace at {$storageDir}\n";
    $engine->initialize(retainCount: 20);
    $engine->registerResource(id: 'web-release', kind: 'directory', path: $releaseDir);

    echo "[2/5] Capturing pre-deploy checkpoint\n";
    $baseline = $engine->checkpoint(
        label: 'pre-deploy-3.3.0',
        tags: ['app' => 'storefront', 'env' => 'production'],
    );
    echo "      Checkpoint ID: " . ($baseline['id'] ?? 'unknown') . "\n";

    echo "[3/5] Running deployment inside transactional saga guard\n";
    try {
        $engine->withTransaction(
            label: 'deploy-release-3.3.0',
            fn: static function (Transaction $tx) use ($envFile): void {
                // Register idempotent compensating webhook to revert external CDN/cache state
                // if this deployment fails (external APIs cannot be rolled back by filesystem snapshots).
                $tx->addCompensation(
                    name: 'purge-cdn-release',
                    kind: 'http',
                    target: 'https://ops.example.invalid/webhooks/rollback-cdn',
                    method: 'POST',
                    payload: ['restore_version' => '3.2.0', 'tx_id' => $tx->txId],
                );

                // Simulate partial release write followed by fatal smoke-check failure
                file_put_contents($envFile, json_encode(['version' => '3.3.0-broken', 'maintenance' => true]) . "\n");
                throw new RuntimeException('Post-deploy checkout smoke check returned HTTP 503');
            },
            idempotencyKey: 'deploy-3.3.0-' . date('YmdHis'),
            approveOnAbort: true,
        );
    } catch (RuntimeException $e) {
        echo "      Caught failure ({$e->getMessage()}); transaction rolled back automatically.\n";
    }

    echo "[4/5] Confirming local release state was restored cleanly\n";
    $restored = file_get_contents($envFile);
    if ($restored !== $stableConfig) {
        throw new RuntimeException("Rollback verification failed! Got: {$restored}");
    }
    echo "      Restored config matches stable v3.2.0 byte-for-byte.\n";

    echo "[5/5] Verifying tamper-evident audit ledger\n";
    $audit = $engine->verifyAudit();
    echo "      Audit valid=" . (($audit['valid'] ?? false) ? 'true' : 'false') . "\n";
} finally {
    $engine->close();
}
