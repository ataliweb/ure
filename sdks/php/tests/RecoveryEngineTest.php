<?php

declare(strict_types=1);

namespace Ure\Tests;

use PHPUnit\Framework\TestCase;
use RuntimeException;
use Ure\Exception\HealthCheckException;
use Ure\Exception\IntegrityException;
use Ure\Exception\LockException;
use Ure\Exception\NotFoundException;
use Ure\Exception\PolicyException;
use Ure\Exception\UreException;
use Ure\Exception\ValidationException;
use Ure\RecoveryEngine;
use Ure\Transaction;
use Ure\Transport\TransportInterface;

final class RecoveryEngineTest extends TestCase
{
    public function testExitCodeMapping(): void
    {
        self::assertInstanceOf(ValidationException::class, UreException::forExitCode(2, 'bad'));
        self::assertInstanceOf(NotFoundException::class, UreException::forExitCode(3, 'missing'));
        self::assertInstanceOf(IntegrityException::class, UreException::forExitCode(4, 'corrupt'));
        self::assertInstanceOf(PolicyException::class, UreException::forExitCode(5, 'worm'));
        self::assertInstanceOf(HealthCheckException::class, UreException::forExitCode(6, 'unhealthy'));
        self::assertInstanceOf(LockException::class, UreException::forExitCode(7, 'locked'));
    }

    public function testHttpProtocolAndTransactionLifecycle(): void
    {
        $calls = [];
        $transport = new class($calls) implements TransportInterface {
            /** @param list<array{0: string, 1: string, 2: mixed, 3: bool}> $calls */
            public function __construct(public array &$calls)
            {
            }

            public function mode(): string
            {
                return 'http';
            }

            public function requestCli(array $args): array
            {
                throw new RuntimeException('Unexpected CLI call');
            }

            public function requestHttp(
                string $method,
                string $path,
                ?array $body = null,
                bool $auth = true,
                array $query = [],
            ): array {
                $this->calls[] = [$method, $path, $body, $auth];
                return match ("{$method} {$path}") {
                    'GET /v1/healthz' => ['ok' => true],
                    'GET /v1/status' => ['ok' => true, 'version' => '0.1.0'],
                    'POST /v1/resources' => $body ?? [],
                    'POST /v1/checkpoints' => ['id' => 'chk-0001', 'label' => $body['label'] ?? ''],
                    'POST /v1/checkpoints/chk-0001/verify' => ['valid' => true],
                    'POST /v1/transactions' => ['id' => 'tx-0001', 'checkpoint_id' => 'chk-tx-1', 'status' => 'OPEN'],
                    'POST /v1/transactions/tx-0001/compensations' => ['ok' => true],
                    'POST /v1/transactions/tx-0001/commit' => ['id' => 'tx-0001', 'status' => 'COMMITTED'],
                    'POST /v1/transactions/tx-0001/abort' => ['id' => 'tx-0001', 'status' => 'ABORTED'],
                    'GET /v1/audit/verify' => ['valid' => true, 'entry_count' => 3],
                    default => ['ok' => true],
                };
            }

            public function close(): void
            {
            }
        };

        $engine = new RecoveryEngine(transport: $transport);
        self::assertTrue($engine->healthCheck()['ok']);
        self::assertFalse($transport->calls[0][3], '/v1/healthz must skip auth header');

        $chk = $engine->checkpoint('baseline', ['env' => 'prod']);
        self::assertSame('chk-0001', $chk['id']);
        self::assertTrue($engine->verify('chk-0001')['valid']);

        $result = $engine->withTransaction('deploy-ok', static function (Transaction $tx): string {
            $tx->addCompensation('undo-webhook', 'http', 'http://127.0.0.1:9000/undo', 'POST', ['id' => 1]);
            return 'done';
        });
        self::assertSame('done', $result);

        try {
            $engine->withTransaction('deploy-fail', static function (): never {
                throw new RuntimeException('boom');
            });
            self::fail('Expected RuntimeException to propagate');
        } catch (RuntimeException $e) {
            self::assertSame('boom', $e->getMessage());
        }

        $methodsAndPaths = array_map(static fn (array $c): string => "{$c[0]} {$c[1]}", $transport->calls);
        self::assertContains('POST /v1/transactions/tx-0001/commit', $methodsAndPaths);
        self::assertContains('POST /v1/transactions/tx-0001/abort', $methodsAndPaths);
        self::assertTrue($engine->verifyAudit()['valid']);
    }
}
