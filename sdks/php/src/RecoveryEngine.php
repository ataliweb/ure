<?php

declare(strict_types=1);

namespace Ure;

use Throwable;
use Ure\Exception\UreException;
use Ure\Exception\ValidationException;
use Ure\Transport\CliTransport;
use Ure\Transport\HttpTransport;
use Ure\Transport\TransportInterface;

/**
 * Official Universal Recovery Engine (URE) PHP 8.1+ client.
 *
 * Supports dual transport modes:
 *  - Direct CLI JSON-IPC (default when `$endpoint` is null)
 *  - HTTP REST v1 Daemon (when `$endpoint` is provided)
 */
final class RecoveryEngine
{
    private const POLICY_FLAGS = [
        'require_approval' => '--require-approval',
        'require_signed' => '--require-signed',
        'max_recoveries_per_hour' => '--max-recoveries-per-hour',
        'retain_count' => '--retain-count',
        'retain_max_age_hours' => '--retain-max-age-hours',
        'max_entropy_delta' => '--max-entropy-delta',
    ];

    private readonly TransportInterface $transport;

    public function __construct(
        private readonly string $storage = './.ure',
        ?string $endpoint = null,
        ?string $apiToken = null,
        ?string $binaryPath = null,
        private readonly ?int $retention = null,
        float $timeoutSeconds = 3600.0,
        ?TransportInterface $transport = null,
    ) {
        if ($transport !== null) {
            $this->transport = $transport;
        } elseif ($endpoint !== null && $endpoint !== '') {
            $this->transport = new HttpTransport($endpoint, $this->storage, $apiToken, $timeoutSeconds);
        } else {
            $this->transport = new CliTransport($this->storage, $binaryPath);
        }
    }

    public function mode(): string
    {
        return $this->transport->mode();
    }

    public function close(): void
    {
        $this->transport->close();
    }

    /**
     * @return array<string, mixed>
     */
    public function initialize(
        ?string $hash = null,
        ?string $cipher = null,
        ?string $compression = null,
        ?int $retainCount = null,
    ): array {
        if ($this->mode() === 'http') {
            return $this->status();
        }

        $args = ['init'];
        if ($hash !== null) {
            $args[] = '--hash';
            $args[] = $hash;
        }
        if ($cipher !== null) {
            $args[] = '--cipher';
            $args[] = $cipher;
        }
        if ($compression !== null) {
            $args[] = '--compression';
            $args[] = $compression;
        }
        $effectiveRetain = $retainCount ?? $this->retention;
        if ($effectiveRetain !== null) {
            $args[] = '--retain-count';
            $args[] = (string) $effectiveRetain;
        }
        return $this->transport->requestCli($args);
    }

    /**
     * @return array<string, mixed>
     */
    public function status(): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/status')
            : $this->transport->requestCli(['status']);
    }

    /**
     * @return array<string, mixed>
     */
    public function healthCheck(): array
    {
        if ($this->mode() === 'http') {
            return $this->transport->requestHttp('GET', '/v1/healthz', null, false);
        }
        $st = $this->status();
        return array_key_exists('ok', $st) ? $st : ['ok' => true, ...$st];
    }

    /**
     * Report interrupted operations and, with `$heal`, repair them. Check `healthy` in the report: an
     * unhealthy workspace is a result, not an exception.
     *
     * @return array<string, mixed>
     */
    public function doctor(bool $heal = false): array
    {
        if ($this->mode() === 'http') {
            return $this->transport->requestHttp('POST', '/v1/doctor', ['heal' => $heal]);
        }
        try {
            return $this->transport->requestCli($heal ? ['doctor', '--heal'] : ['doctor']);
        } catch (UreException $e) {
            // The CLI prints the report and exits with 1 when the workspace is unhealthy.
            $report = $e->details;
            if (is_array($report) && isset($report['healthy']) && !isset($report['error'])) {
                return $report;
            }
            throw $e;
        }
    }

    /**
     * @return list<array<string, mixed>>
     */
    public function history(?int $limit = null): array
    {
        $res = $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/history', null, true, ['limit' => $limit])
            : $this->transport->requestCli($limit !== null ? ['history', '--limit', (string) $limit] : ['history']);

        return $this->extractList($res, ['history', 'items', 'events']);
    }

    /**
     * @param list<string> $exclude
     * @return array<string, mixed>
     */
    public function registerResource(
        string $id,
        string $kind,
        string $path,
        array $exclude = [],
        ?string $dsn = null,
    ): array {
        if ($this->mode() === 'http') {
            $body = [
                'id' => $id,
                'kind' => $kind,
                'path' => $path,
                'excludes' => array_values($exclude),
            ];
            if ($dsn !== null) {
                $body['dsn'] = $dsn;
            }
            return $this->transport->requestHttp('POST', '/v1/resources', $body);
        }

        $args = ['resource', 'add', '--id', $id, '--kind', $kind, '--path', $path];
        foreach ($exclude as $pattern) {
            $args[] = '--exclude';
            $args[] = $pattern;
        }
        if ($dsn !== null) {
            $args[] = '--dsn';
            $args[] = $dsn;
        }
        return $this->transport->requestCli($args);
    }

    /**
     * @return array<string, mixed>
     */
    public function unregisterResource(string $id): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('DELETE', '/v1/resources/' . rawurlencode($id))
            : $this->transport->requestCli(['resource', 'remove', $id]);
    }

    /**
     * @return list<array<string, mixed>>
     */
    public function listResources(): array
    {
        $res = $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/resources')
            : $this->transport->requestCli(['resource', 'list']);

        return $this->extractList($res, ['resources', 'items']);
    }

    /**
     * @param array<string, string> $tags
     * @param list<string> $resourceIds only capture these registered resources; default is all of them
     * @return array<string, mixed>
     */
    public function checkpoint(
        string $label = '',
        array $tags = [],
        ?string $parentId = null,
        ?string $signKey = null,
        ?int $wormHours = null,
        array $resourceIds = [],
    ): array {
        if ($this->mode() === 'http') {
            $body = [
                'label' => $label,
                'tags' => (object) $tags,
            ];
            if ($parentId !== null) {
                $body['parent_id'] = $parentId;
            }
            if ($signKey !== null) {
                $body['sign_key_path'] = $signKey;
            }
            if ($wormHours !== null) {
                $body['worm_hours'] = $wormHours;
            }
            if ($resourceIds !== []) {
                $body['resource_ids'] = array_values($resourceIds);
            }
            return $this->transport->requestHttp('POST', '/v1/checkpoints', $body);
        }

        $args = ['checkpoint', 'create'];
        if ($label !== '') {
            $args[] = '--label';
            $args[] = $label;
        }
        foreach ($tags as $k => $v) {
            $args[] = '--tag';
            $args[] = "{$k}={$v}";
        }
        if ($parentId !== null) {
            $args[] = '--parent';
            $args[] = $parentId;
        }
        if ($signKey !== null) {
            $args[] = '--sign-key';
            $args[] = $signKey;
        }
        if ($wormHours !== null) {
            $args[] = '--worm-hours';
            $args[] = (string) $wormHours;
        }
        foreach ($resourceIds as $resourceId) {
            $args[] = '--resource';
            $args[] = $resourceId;
        }
        return $this->transport->requestCli($args);
    }

    /**
     * @return list<array<string, mixed>>
     */
    public function listCheckpoints(): array
    {
        $res = $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/checkpoints')
            : $this->transport->requestCli(['checkpoint', 'list']);

        return $this->extractList($res, ['checkpoints', 'items']);
    }

    /**
     * @return array<string, mixed>
     */
    public function inspect(string $checkpointId): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/checkpoints/' . rawurlencode($checkpointId))
            : $this->transport->requestCli(['checkpoint', 'inspect', $checkpointId]);
    }

    /**
     * @return array<string, mixed>
     */
    public function diff(string $baseId, string $targetId = 'working'): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp(
                'GET',
                '/v1/checkpoints/' . rawurlencode($baseId) . '/diff/' . rawurlencode($targetId)
            )
            : $this->transport->requestCli(['checkpoint', 'diff', $baseId, $targetId]);
    }

    /**
     * @return array<string, mixed>
     */
    public function verify(string $checkpointId, ?string $pubKey = null): array
    {
        if ($this->mode() === 'http') {
            $body = $pubKey !== null ? ['pub_key_path' => $pubKey] : [];
            return $this->transport->requestHttp(
                'POST',
                '/v1/checkpoints/' . rawurlencode($checkpointId) . '/verify',
                $body
            );
        }

        $args = ['checkpoint', 'verify', $checkpointId];
        if ($pubKey !== null) {
            $args[] = '--pub-key';
            $args[] = $pubKey;
        }
        return $this->transport->requestCli($args);
    }

    /**
     * @return array<string, mixed>
     */
    public function deleteCheckpoint(string $checkpointId, bool $yes = true): array
    {
        if (!$yes) {
            throw new ValidationException('Deleting a checkpoint requires yes: true.');
        }
        if ($this->mode() === 'http') {
            return $this->transport->requestHttp('DELETE', '/v1/checkpoints/' . rawurlencode($checkpointId));
        }

        return $this->transport->requestCli(['checkpoint', 'delete', $checkpointId, '--yes']);
    }

    /**
     * Delete the checkpoints that the retention policy no longer keeps.
     *
     * @return array<string, mixed>
     */
    public function prune(bool $dryRun = false): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('POST', '/v1/checkpoints/prune', ['dry_run' => $dryRun])
            : $this->transport->requestCli(['checkpoint', 'prune', $dryRun ? '--dry-run' : '--yes']);
    }

    /**
     * @return array<string, mixed>
     */
    public function gc(bool $dryRun = false): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('POST', '/v1/gc', ['dry_run' => $dryRun])
            : $this->transport->requestCli($dryRun ? ['gc', '--dry-run'] : ['gc']);
    }

    /**
     * @return array<string, mixed>
     */
    public function planRecovery(string $checkpointId): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('POST', '/v1/recovery/plan', ['checkpoint_id' => $checkpointId])
            : $this->transport->requestCli(['recovery', 'plan', $checkpointId]);
    }

    /**
     * @param list<array{kind: string, target: string}> $healthChecks
     * @return array<string, mixed>
     */
    public function recover(
        string $checkpointId,
        bool $approve = false,
        bool $skipSafety = false,
        array $healthChecks = [],
        ?string $pubKey = null,
    ): array {
        if ($this->mode() === 'http') {
            $body = [
                'checkpoint_id' => $checkpointId,
                'approve' => $approve,
                'skip_safety' => $skipSafety,
            ];
            if ($healthChecks !== []) {
                $body['health_checks'] = array_map([self::class, 'healthBody'], array_values($healthChecks));
            }
            if ($pubKey !== null) {
                $body['pub_key_path'] = $pubKey;
            }
            return $this->transport->requestHttp('POST', '/v1/recovery/execute', $body);
        }

        $args = ['recovery', 'execute', $checkpointId];
        if ($approve) {
            $args[] = '--approve';
        }
        if ($skipSafety) {
            $args[] = '--skip-safety';
        }
        if ($pubKey !== null) {
            array_push($args, '--pub-key', $pubKey);
        }
        array_push($args, ...self::healthCliFlags($healthChecks, ['http', 'tcp', 'sqlite']));
        return $this->transport->requestCli($args);
    }

    /**
     * @param list<array{kind: string, target: string}> $healthChecks
     * @return array<string, mixed>
     */
    public function rehearsal(
        string $checkpointId,
        bool $keepSandbox = false,
        array $healthChecks = [],
        ?string $pubKey = null,
    ): array {
        if ($this->mode() === 'http') {
            $body = [
                'checkpoint_id' => $checkpointId,
                'keep_sandbox' => $keepSandbox,
            ];
            if ($healthChecks !== []) {
                $body['health_checks'] = array_map([self::class, 'healthBody'], array_values($healthChecks));
            }
            if ($pubKey !== null) {
                $body['pub_key_path'] = $pubKey;
            }
            return $this->transport->requestHttp('POST', '/v1/recovery/rehearsal', $body);
        }

        $args = ['recovery', 'rehearsal', $checkpointId];
        if ($keepSandbox) {
            $args[] = '--keep-sandbox';
        }
        if ($pubKey !== null) {
            array_push($args, '--pub-key', $pubKey);
        }
        array_push($args, ...self::healthCliFlags($healthChecks, ['http', 'sqlite']));
        return $this->transport->requestCli($args);
    }

    public function beginTransaction(string $label, ?string $idempotencyKey = null): Transaction
    {
        if ($this->mode() === 'http') {
            $body = ['label' => $label];
            if ($idempotencyKey !== null) {
                $body['idempotency_key'] = $idempotencyKey;
            }
            $rec = $this->transport->requestHttp('POST', '/v1/transactions', $body);
        } else {
            $args = ['tx', 'begin', '--label', $label];
            if ($idempotencyKey !== null) {
                $args[] = '--idempotency-key';
                $args[] = $idempotencyKey;
            }
            $rec = $this->transport->requestCli($args);
        }

        $tx = new Transaction($this, $rec);
        // A reused idempotency key can name a finished transaction, which protects nothing any more.
        if (in_array(strtolower($tx->status), ['committed', 'aborted', 'failed'], true)) {
            throw new ValidationException(
                "Transaction {$tx->id} is already {$tx->status}; use a new idempotencyKey."
            );
        }
        return $tx;
    }

    /**
     * Execute `$fn(Transaction $tx)` inside a transaction that commits on clean return
     * and aborts/rolls back automatically if any Throwable is raised.
     *
     * @template T
     * @param callable(Transaction): T $fn
     * @return T
     */
    public function withTransaction(
        string $label,
        callable $fn,
        ?string $idempotencyKey = null,
        bool $approveOnAbort = true,
    ): mixed {
        $tx = $this->beginTransaction($label, $idempotencyKey);
        try {
            $result = $fn($tx);
            if (!$tx->closed) {
                $tx->commit();
            }
            return $result;
        } catch (Throwable $e) {
            if (!$tx->closed) {
                try {
                    $tx->abort($approveOnAbort);
                } catch (Throwable $abortErr) {
                    $tx->abortError = $abortErr;
                    // The caller must learn that its changes are still in place, not only why $fn failed.
                    throw new UreException(
                        "Transaction failed ({$e->getMessage()}) and could not be rolled back: {$abortErr->getMessage()}",
                        null,
                        1,
                        null,
                        ['abort_error' => $abortErr->getMessage()],
                        $e,
                    );
                }
            }
            throw $e;
        }
    }

    /**
     * @return list<array<string, mixed>>
     */
    public function listTransactions(): array
    {
        $res = $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/transactions')
            : $this->transport->requestCli(['tx', 'list']);

        return $this->extractList($res, ['transactions', 'items']);
    }

    /**
     * @param array<string, mixed>|string|null $payload
     * @return array<string, mixed>
     * @internal
     */
    public function addCompensation(
        string $txId,
        string $name,
        string $kind,
        string $target,
        string $method = 'POST',
        array|string|null $payload = null,
    ): array {
        if ($this->mode() === 'http') {
            $body = [
                'name' => $name,
                'kind' => $kind,
                'target' => $target,
                'method' => $method,
            ];
            if ($payload !== null) {
                $body['payload'] = is_string($payload) ? $payload : json_encode($payload, JSON_THROW_ON_ERROR);
            }
            return $this->transport->requestHttp(
                'POST',
                '/v1/transactions/' . rawurlencode($txId) . '/compensations',
                $body
            );
        }

        $args = [
            'tx', 'compensate', $txId,
            '--name', $name,
            '--kind', $kind,
            '--target', $target,
            '--method', $method,
        ];
        if ($payload !== null) {
            $args[] = '--payload';
            $args[] = is_string($payload) ? $payload : json_encode($payload, JSON_THROW_ON_ERROR);
        }
        return $this->transport->requestCli($args);
    }

    /**
     * @return array<string, mixed>
     * @internal
     */
    public function commitTransaction(string $txId): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('POST', '/v1/transactions/' . rawurlencode($txId) . '/commit', [])
            : $this->transport->requestCli(['tx', 'commit', $txId]);
    }

    /**
     * @return array<string, mixed>
     * @internal
     */
    public function abortTransaction(string $txId, bool $approve = false): array
    {
        if ($this->mode() === 'http') {
            return $this->transport->requestHttp(
                'POST',
                '/v1/transactions/' . rawurlencode($txId) . '/abort',
                ['approve' => $approve]
            );
        }
        $args = ['tx', 'abort', $txId];
        if ($approve) {
            $args[] = '--approve';
        }
        return $this->transport->requestCli($args);
    }

    /**
     * @return array<string, mixed>
     */
    public function getPolicy(): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/policy')
            : $this->transport->requestCli(['policy', 'show']);
    }

    /**
     * Change the given settings; settings left out or null keep their value.
     *
     * @param array<string, mixed> $updates
     * @return array<string, mixed>
     */
    public function setPolicy(array $updates): array
    {
        $changes = array_filter($updates, static fn (mixed $v): bool => $v !== null);
        if (isset($changes['immutable_globs'])) {
            if (!is_array($changes['immutable_globs'])) {
                throw new ValidationException('immutable_globs must be an array of patterns.');
            }
            $changes['immutable_globs'] = array_values($changes['immutable_globs']);
        }
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('PUT', '/v1/policy', $changes)
            : $this->transport->requestCli(['policy', 'set', ...self::policyCliFlags($changes)]);
    }

    /**
     * @return array<string, mixed>
     */
    public function verifyAudit(): array
    {
        return $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/audit/verify')
            : $this->transport->requestCli(['audit', 'verify']);
    }

    /**
     * @return list<array<string, mixed>>
     */
    public function listAudit(?int $limit = null): array
    {
        $res = $this->mode() === 'http'
            ? $this->transport->requestHttp('GET', '/v1/audit', null, true, ['limit' => $limit])
            : $this->transport->requestCli($limit !== null ? ['audit', 'list', '--limit', (string) $limit] : ['audit', 'list']);

        return $this->extractList($res, ['entries', 'events', 'audit', 'items']);
    }

    /**
     * @param list<string> $command
     * @param list<string> $denyGlobs
     * @return array<string, mixed>
     */
    public function agentGuard(
        array $command,
        string $label,
        array $denyGlobs = [],
        ?int $maxDeleted = null,
        ?float $maxEntropyDelta = null,
        bool $autoRevert = true,
    ): array {
        $args = ['agent', 'guard', '--label', $label];
        foreach ($denyGlobs as $glob) {
            $args[] = '--deny-glob';
            $args[] = $glob;
        }
        if ($maxDeleted !== null) {
            $args[] = '--max-deleted';
            $args[] = (string) $maxDeleted;
        }
        if ($maxEntropyDelta !== null) {
            $args[] = '--max-entropy-delta';
            $args[] = (string) $maxEntropyDelta;
        }
        $args[] = '--auto-revert=' . ($autoRevert ? 'true' : 'false');
        $args[] = '--';
        foreach ($command as $part) {
            $args[] = $part;
        }
        try {
            return $this->transport->requestCli($args);
        } catch (UreException $e) {
            // The guard exits with the command's own code. Without violations that is a result.
            $report = $e->details;
            if (is_array($report) && isset($report['baseline_checkpoint_id']) && !isset($report['error'])) {
                return $report;
            }
            throw $e;
        }
    }

    /**
     * @param array<string, mixed> $changes
     * @return list<string>
     */
    private static function policyCliFlags(array $changes): array
    {
        $flags = [];
        foreach ($changes as $key => $value) {
            if ($key === 'immutable_globs') {
                if ($value === []) {
                    $flags[] = '--clear-immutable-globs';
                }
                foreach ($value as $glob) {
                    array_push($flags, '--immutable-glob', (string) $glob);
                }
            } elseif (isset(self::POLICY_FLAGS[$key])) {
                $text = is_bool($value) ? ($value ? 'true' : 'false') : (string) $value;
                $flags[] = self::POLICY_FLAGS[$key] . '=' . $text;
            } elseif ($key !== 'updated_at') {
                // updated_at is read-only, but part of what getPolicy() returns.
                throw new ValidationException("Unknown policy setting: {$key}");
            }
        }
        return $flags;
    }

    /**
     * @param array<string, mixed> $check
     * @return array<string, mixed>
     */
    private static function healthBody(array $check): array
    {
        if (isset($check['timeout_seconds'])) {
            $check['timeout_ms'] = (int) round((float) $check['timeout_seconds'] * 1000);
            unset($check['timeout_seconds']);
        }
        return $check;
    }

    /**
     * A health check that cannot be passed on must fail loudly: dropping it would report a recovery
     * as healthy although nobody looked.
     *
     * @param array<int, array<string, mixed>> $checks
     * @param list<string> $kinds
     * @return list<string>
     */
    private static function healthCliFlags(array $checks, array $kinds): array
    {
        $flags = [];
        foreach ($checks as $check) {
            $kind = strtolower((string) ($check['kind'] ?? ''));
            $target = (string) ($check['target'] ?? '');
            if (array_diff(array_keys($check), ['kind', 'target']) !== []) {
                throw new ValidationException('Health check options besides kind and target need the HTTP transport.');
            }
            if ($target === '' || !in_array($kind, $kinds, true)) {
                throw new ValidationException("Health check not supported here: kind={$kind} target={$target}");
            }
            $flags[] = "--health-{$kind}";
            $flags[] = $target;
        }
        return $flags;
    }

    /**
     * @param array<string, mixed> $payload
     * @param list<string> $keys
     * @return list<array<string, mixed>>
     */
    private function extractList(array $payload, array $keys): array
    {
        if (array_is_list($payload)) {
            return $payload;
        }
        foreach ($keys as $key) {
            if (isset($payload[$key]) && is_array($payload[$key])) {
                return array_values($payload[$key]);
            }
        }
        return [];
    }
}
