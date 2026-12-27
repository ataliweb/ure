<?php

declare(strict_types=1);

namespace Ure\Transport;

use Ure\Exception\UreException;
use Ure\Exception\ValidationException;

/**
 * HTTP REST v1 transport authenticating via Bearer token (`apiToken`, `URE_API_TOKEN`, or `<storage>/api.token`).
 */
final class HttpTransport implements TransportInterface
{
    private readonly string $endpoint;

    public function __construct(
        string $endpoint,
        private readonly string $storage = './.ure',
        private readonly ?string $apiToken = null,
        private readonly float $timeoutSeconds = 3600.0,
    ) {
        $scheme = strtolower((string) parse_url($endpoint, PHP_URL_SCHEME));
        $host = parse_url($endpoint, PHP_URL_HOST);
        if (!in_array($scheme, ['http', 'https'], true) || !is_string($host) || $host === '') {
            throw new ValidationException(
                "Invalid URE endpoint URL (must use http:// or https://): {$endpoint}"
            );
        }
        $this->endpoint = rtrim($endpoint, '/');
    }

    public function mode(): string
    {
        return 'http';
    }

    public function resolveToken(): ?string
    {
        if ($this->apiToken !== null && trim($this->apiToken) !== '') {
            return trim($this->apiToken);
        }
        $env = getenv('URE_API_TOKEN');
        if (is_string($env) && trim($env) !== '') {
            return trim($env);
        }
        $tokenFile = rtrim($this->storage, '/\\') . DIRECTORY_SEPARATOR . 'api.token';
        if (is_file($tokenFile)) {
            $raw = file_get_contents($tokenFile);
            if (is_string($raw) && trim($raw) !== '') {
                return trim($raw);
            }
        }
        return null;
    }

    /**
     * @param list<string> $args
     * @return array<string, mixed>
     */
    public function requestCli(array $args): array
    {
        throw new ValidationException(
            'CLI call `' . implode(' ', $args) . '` attempted on HTTP transport.'
        );
    }

    /**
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
    ): array {
        $url = $this->endpoint . $path;
        $filteredQuery = array_filter($query, static fn (mixed $v): bool => $v !== null);
        if ($filteredQuery !== []) {
            $url .= '?' . http_build_query($filteredQuery);
        }

        $headers = ['Accept: application/json'];
        if ($auth) {
            $token = $this->resolveToken();
            if ($token !== null) {
                $headers[] = "Authorization: Bearer {$token}";
            }
        }

        $payload = null;
        if ($body !== null) {
            $payload = json_encode($body === [] ? new \stdClass() : $body, JSON_THROW_ON_ERROR);
            $headers[] = 'Content-Type: application/json';
        }

        $upperMethod = strtoupper($method);
        if (extension_loaded('curl')) {
            [$status, $rawBody] = $this->sendWithCurl($upperMethod, $url, $headers, $payload);
        } else {
            [$status, $rawBody] = $this->sendWithStream($upperMethod, $url, $headers, $payload);
        }

        $decoded = null;
        $trimmed = trim($rawBody);
        if ($trimmed !== '') {
            $decoded = json_decode($trimmed, true);
        }

        if ($status < 200 || $status >= 300) {
            throw UreException::forHttpResponse($status, $decoded, $trimmed);
        }

        if ($trimmed === '') {
            return [];
        }
        if (json_last_error() !== JSON_ERROR_NONE) {
            throw new UreException("URE daemon returned invalid JSON for {$upperMethod} {$path}");
        }

        return is_array($decoded) ? $decoded : ['value' => $decoded];
    }

    public function close(): void
    {
    }

    /**
     * @param list<string> $headers
     * @return array{0: int, 1: string}
     */
    private function sendWithCurl(string $method, string $url, array $headers, ?string $payload): array
    {
        $ch = curl_init($url);
        if ($ch === false) {
            throw new UreException("Failed to initialize cURL handle for {$url}");
        }

        curl_setopt_array($ch, [
            CURLOPT_CUSTOMREQUEST => $method,
            CURLOPT_HTTPHEADER => $headers,
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_TIMEOUT => max(1, (int) ceil($this->timeoutSeconds)),
            CURLOPT_CONNECTTIMEOUT => 10,
        ]);

        if ($payload !== null) {
            curl_setopt($ch, CURLOPT_POSTFIELDS, $payload);
        }

        $response = curl_exec($ch);
        if ($response === false) {
            $err = curl_error($ch);
            curl_close($ch);
            throw new UreException("Failed to connect to URE daemon at {$url}: {$err}");
        }

        $status = (int) curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
        curl_close($ch);
        return [$status, (string) $response];
    }

    /**
     * @param list<string> $headers
     * @return array{0: int, 1: string}
     */
    private function sendWithStream(string $method, string $url, array $headers, ?string $payload): array
    {
        $httpOptions = [
            'method' => $method,
            'header' => implode("\r\n", $headers),
            'timeout' => $this->timeoutSeconds,
            'ignore_errors' => true,
        ];
        if ($payload !== null) {
            $httpOptions['content'] = $payload;
        }

        $context = stream_context_create(['http' => $httpOptions]);
        $http_response_header = [];
        $body = @file_get_contents($url, false, $context);
        if ($body === false) {
            $error = error_get_last()['message'] ?? 'connection failed';
            throw new UreException("Failed to connect to URE daemon at {$url}: {$error}");
        }

        $status = 0;
        if (isset($http_response_header[0]) && preg_match('/\s(\d{3})\s/', $http_response_header[0], $m) === 1) {
            $status = (int) $m[1];
        }

        return [$status, $body];
    }
}
