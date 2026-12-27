# Universal Recovery Engine (URE) — PHP 8.1+ SDK

PSR-4 PHP 8.1+ SDK (`Ure\`) for **Universal Recovery Engine (URE)** supporting both:

- **Direct CLI JSON-IPC transport** (default when `$endpoint` is `null`) using `proc_open` with array arguments (no shell interpolation).
- **HTTP REST v1 Daemon transport** (when `$endpoint` is provided) sending `Authorization: Bearer <token>` resolved from `$apiToken`, `URE_API_TOKEN`, or `<storage>/api.token`.

## Installation

The package is not on Packagist. Clone the URE repository and add it as a Composer path repository:

```bash
composer config repositories.ure path /path/to/universal-recovery-engine/sdks/php
composer require universal-recovery-engine/sdk:@dev
```

Or use it directly via PSR-4 autoloading mapped to `sdks/php/src/`.

## Quick Start

```php
<?php

declare(strict_types=1);

use Ure\RecoveryEngine;
use Ure\Transaction;

$engine = new RecoveryEngine(storage: './.ure');
$engine->initialize(retainCount: 20);
$engine->registerResource(id: 'app-config', kind: 'directory', path: './config');

$engine->withTransaction('deploy-v2', static function (Transaction $tx) use ($engine): void {
    $tx->addCompensation(
        name: 'revert-webhook',
        kind: 'http',
        target: 'http://127.0.0.1:9000/rollback',
        payload: ['release' => 'v2'],
    );
    $report = $engine->verify($tx->checkpointId);
    if (($report['valid'] ?? false) !== true) {
        throw new RuntimeException('Baseline verification failed.');
    }
});

$engine->close();
```

## Testing

```bash
cd sdks/php
find src tests -name '*.php' -exec php -l {} +
composer install
composer test
```
