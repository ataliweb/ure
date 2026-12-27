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

        // Field names the server rejects (it no longer ignores unknown ones).
        $engine->registerResource('d', 'directory', '/data', ['*.tmp']);
        self::assertSame(['*.tmp'], $transport->calls[1][2]['excludes']);
        $engine->checkpoint('signed', signKey: '/k/ed25519.key');
        self::assertSame('/k/ed25519.key', $transport->calls[2][2]['sign_key_path']);
        $engine->recover('chk-0001', healthChecks: [['kind' => 'http', 'target' => 'http://x', 'timeout_seconds' => 1.5]]);
        self::assertSame(1500, $transport->calls[3][2]['health_checks'][0]['timeout_ms']);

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

    public function testHttpErrorMapping(): void
    {
        self::assertInstanceOf(LockException::class, UreException::forHttpResponse(423, null, 'locked'));
        self::assertInstanceOf(
            PolicyException::class,
            UreException::forHttpResponse(500, ['error' => ['code' => 'ERR_POLICY', 'message' => 'no']])
        );
    }

    public function testHttpErrorKeepsReport(): void
    {
        $e = UreException::forHttpResponse(502, [
            'report' => ['op_id' => 'rec-1', 'rolled_back' => true],
            'error' => ['code' => 'ERR_HEALTH_CHECK_FAILED', 'message' => 'down', 'exit_code' => 6],
        ]);
        self::assertInstanceOf(HealthCheckException::class, $e);
        self::assertTrue($e->details['report']['rolled_back']);

        $e = UreException::forHttpResponse(422, ['valid' => false, 'broken_seq' => 3, 'failure_desc' => 'hash mismatch']);
        self::assertInstanceOf(IntegrityException::class, $e);
        self::assertSame('hash mismatch', $e->getMessage());
        self::assertSame(3, $e->details['broken_seq']);
    }

    public function testFinishedTransactionIsRefused(): void
    {
        $engine = new RecoveryEngine(transport: self::fake('http', ['id' => 'tx-1', 'status' => 'aborted']));
        $ran = false;
        try {
            $engine->withTransaction('again', static function () use (&$ran): void {
                $ran = true;
            }, 'key');
            self::fail('Expected ValidationException');
        } catch (ValidationException) {
            self::assertFalse($ran);
        }
    }

    public function testAbortReadsNestedStatus(): void
    {
        $engine = new RecoveryEngine(transport: self::fake('http', ['transaction' => ['id' => 'tx-1', 'status' => 'aborted']]));
        $tx = new Transaction($engine, ['id' => 'tx-1', 'status' => 'active']);
        $tx->abort();
        self::assertSame('aborted', $tx->status);
    }

    public function testDeleteWithoutYesIsRefused(): void
    {
        $transport = self::fake('http', []);
        try {
            (new RecoveryEngine(transport: $transport))->deleteCheckpoint('chk-1', false);
            self::fail('Expected ValidationException');
        } catch (ValidationException) {
            self::assertSame([], $transport->calls);
        }
    }

    public function testCliArguments(): void
    {
        $transport = self::fake('cli', []);
        $engine = new RecoveryEngine(transport: $transport);
        $engine->setPolicy(['require_approval' => true, 'retain_count' => 5, 'immutable_globs' => [], 'updated_at' => 'x']);
        $engine->setPolicy(['immutable_globs' => ['*.pem'], 'retain_count' => null]);
        $engine->prune(dryRun: true);
        $engine->prune();
        $engine->checkpoint('part', resourceIds: ['a', 'b']);
        self::assertSame([
            ['policy', 'set', '--require-approval=true', '--retain-count=5', '--clear-immutable-globs'],
            ['policy', 'set', '--immutable-glob', '*.pem'],
            ['checkpoint', 'prune', '--dry-run'],
            ['checkpoint', 'prune', '--yes'],
            ['checkpoint', 'create', '--label', 'part', '--resource', 'a', '--resource', 'b'],
        ], $transport->calls);

        $this->expectException(ValidationException::class);
        $engine->setPolicy(['require_aproval' => true]);
    }

    public function testDoctorReturnsUnhealthyReport(): void
    {
        $report = ['healthy' => false, 'healed' => false, 'findings' => []];
        $engine = new RecoveryEngine(transport: self::fake('cli', UreException::forExitCode(1, 'x', null, null, $report)));
        self::assertFalse($engine->doctor()['healthy']);

        $broken = UreException::forExitCode(1, 'x', null, null, ['error' => ['code' => 'ERR_IO']]);
        $this->expectExceptionObject($broken);
        (new RecoveryEngine(transport: self::fake('cli', $broken)))->doctor();
    }

    /**
     * @param array<string, mixed>|UreException $answer
     */
    private static function fake(string $mode, array|UreException $answer): TransportInterface
    {
        return new class($mode, $answer) implements TransportInterface {
            /** @var list<mixed> */
            public array $calls = [];

            /** @param array<string, mixed>|UreException $answer */
            public function __construct(private readonly string $mode, private readonly array|UreException $answer)
            {
            }

            public function mode(): string
            {
                return $this->mode;
            }

            public function requestCli(array $args): array
            {
                return $this->answer($args);
            }

            public function requestHttp(
                string $method,
                string $path,
                ?array $body = null,
                bool $auth = true,
                array $query = [],
            ): array {
                return $this->answer([$method, $path, $body]);
            }

            public function close(): void
            {
            }

            /**
             * @param list<mixed> $call
             * @return array<string, mixed>
             */
            private function answer(array $call): array
            {
                $this->calls[] = $call;
                if ($this->answer instanceof UreException) {
                    throw $this->answer;
                }
                return $this->answer;
            }
        };
    }

    public function testLiveBinary(): void
    {
        $binary = getenv('URE_BINARY');
        if (!is_string($binary) || $binary === '') {
            self::markTestSkipped('URE_BINARY not set');
        }
        $dir = sys_get_temp_dir() . '/ure-php-' . bin2hex(random_bytes(6));
        mkdir($dir . '/data', 0700, true);
        file_put_contents($dir . '/data/a.txt', 'v1');
        $engine = new RecoveryEngine($dir . '/.ure', binaryPath: $binary);
        $engine->initialize();
        $engine->registerResource('d', 'directory', $dir . '/data');
        $chk = $engine->checkpoint('v1');
        file_put_contents($dir . '/data/a.txt', 'v2');
        $engine->recover($chk['id']);
        self::assertSame('v1', file_get_contents($dir . '/data/a.txt'));
        self::assertSame([], $engine->prune(dryRun: true)['pruned'] ?? []);
        self::assertTrue($engine->doctor()['healthy']);

        $this->expectException(NotFoundException::class);
        $engine->verify('chk-missing');
    }
}
