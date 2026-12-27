<?php

declare(strict_types=1);

namespace Ure\Transport;

/**
 * Contract for URE CLI JSON-IPC and HTTP REST v1 transports.
 */
interface TransportInterface
{
    /**
     * Returns either "cli" or "http".
     */
    public function mode(): string;

    /**
     * Execute a URE CLI subcommand with `--storage` and `--json`.
     *
     * @param list<string> $args
     * @return array<string, mixed>
     */
    public function requestCli(array $args): array;

    /**
     * Execute an HTTP REST v1 request against the URE daemon.
     *
     * @param array<string, mixed>|null $body
     * @param array<string, scalar|null> $query
     * @return array<string, mixed>
     */
    public function requestHttp(
        string $method,
        string $path,
        ?array $body = null,
        bool $auth = true,
        array $query = [],
    ): array;

    public function close(): void;
}
