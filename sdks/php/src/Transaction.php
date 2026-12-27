<?php

declare(strict_types=1);

namespace Ure;

/**
 * Active recovery transaction / distributed saga handle.
 */
final class Transaction
{
    public readonly string $id;
    public readonly string $txId;
    public readonly string $label;
    public readonly string $checkpointId;
    public string $status;
    public bool $closed = false;
    public ?\Throwable $abortError = null;

    /**
     * @param array<string, mixed> $record
     */
    public function __construct(
        private readonly RecoveryEngine $engine,
        public array $record,
    ) {
        $id = (string) ($record['id'] ?? $record['tx_id'] ?? '');
        $this->id = $id;
        $this->txId = $id;
        $this->label = (string) ($record['label'] ?? '');
        $this->checkpointId = (string) ($record['checkpoint_id'] ?? $record['baseline_checkpoint_id'] ?? '');
        $this->status = (string) ($record['status'] ?? $record['state'] ?? 'active');
    }

    /**
     * Register an ordered idempotent compensating action for rollback.
     *
     * @param array<string, mixed>|string|null $payload
     * @return array<string, mixed>
     */
    public function addCompensation(
        string $name,
        string $kind,
        string $target,
        string $method = 'POST',
        array|string|null $payload = null,
    ): array {
        return $this->engine->addCompensation(
            $this->txId,
            $name,
            $kind,
            $target,
            $method,
            $payload,
        );
    }

    /**
     * Commit the transaction, finalizing all protected state mutations.
     *
     * @return array<string, mixed>
     */
    public function commit(): array
    {
        $res = $this->engine->commitTransaction($this->txId);
        $this->record = $res;
        $this->status = (string) ($res['status'] ?? 'committed');
        $this->closed = true;
        return $res;
    }

    /**
     * Abort the transaction, triggering recovery rollback and reverse compensations.
     *
     * @return array<string, mixed>
     */
    public function abort(bool $approve = false): array
    {
        $res = $this->engine->abortTransaction($this->txId, $approve);
        $this->record = $res;
        // The engine answers with ['transaction' => ..., 'compensations' => ..., 'recovery' => ...].
        $this->status = (string) ($res['transaction']['status'] ?? $res['status'] ?? 'aborted');
        $this->closed = true;
        return $res;
    }
}
