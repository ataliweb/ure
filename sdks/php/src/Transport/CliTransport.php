<?php

declare(strict_types=1);

namespace Ure\Transport;

use Ure\Exception\UreException;
use Ure\Exception\ValidationException;

/**
 * Direct CLI JSON-IPC transport invoking `ure --storage <dir> --json ...` without a shell.
 */
final class CliTransport implements TransportInterface
{
    private ?string $resolvedBinary = null;

    public function __construct(
        private readonly string $storage = './.ure',
        private readonly ?string $binaryPath = null,
    ) {
    }

    public function mode(): string
    {
        return 'cli';
    }

    public function resolveBinary(): string
    {
        if ($this->resolvedBinary !== null) {
            return $this->resolvedBinary;
        }

        if ($this->binaryPath !== null && $this->binaryPath !== '') {
            $found = $this->findBinary($this->binaryPath);
            if ($found !== null) {
                return $this->resolvedBinary = $found;
            }
            throw new ValidationException("Configured URE binary not found: {$this->binaryPath}");
        }

        $envBin = getenv('URE_BINARY');
        if (is_string($envBin) && $envBin !== '') {
            $found = $this->findBinary($envBin);
            if ($found !== null) {
                return $this->resolvedBinary = $found;
            }
            throw new ValidationException("URE_BINARY does not exist: {$envBin}");
        }

        $cwd = getcwd() ?: '.';
        foreach (['bin/ure.exe', 'bin/ure'] as $rel) {
            $candidate = $cwd . DIRECTORY_SEPARATOR . str_replace('/', DIRECTORY_SEPARATOR, $rel);
            if (is_file($candidate)) {
                return $this->resolvedBinary = $candidate;
            }
        }

        $found = $this->findInPath(['ure.exe', 'ure']);
        if ($found !== null) {
            return $this->resolvedBinary = $found;
        }

        throw new ValidationException(
            'Unable to locate the `ure` binary. Provide binaryPath, set URE_BINARY, build ./bin/ure(.exe), or add `ure` to PATH.'
        );
    }

    /**
     * @param list<string> $args
     * @return array<string, mixed>
     */
    public function requestCli(array $args): array
    {
        $binary = $this->resolveBinary();
        $cmd = [$binary, '--storage', $this->storage, '--json', ...$args];

        // stderr goes to a file: with two pipes read one after the other, a full stderr pipe would
        // block the engine while we still wait for the end of stdout.
        $stderrFile = tmpfile();
        if ($stderrFile === false) {
            throw new UreException('Failed to create a temporary file for URE output');
        }
        $descriptors = [
            0 => ['pipe', 'r'],
            1 => ['pipe', 'w'],
            2 => $stderrFile,
        ];

        $pipes = [];
        $process = @proc_open($cmd, $descriptors, $pipes, null, null, ['bypass_shell' => true]);
        if (!is_resource($process)) {
            throw new UreException("Failed to start URE binary: {$binary}");
        }

        fclose($pipes[0]);
        $stdout = stream_get_contents($pipes[1]) ?: '';
        fclose($pipes[1]);
        $exitCode = proc_close($process);
        rewind($stderrFile);
        $stderr = stream_get_contents($stderrFile) ?: '';
        fclose($stderrFile);

        if ($exitCode !== 0) {
            $message = trim($stderr) !== '' ? trim($stderr) : trim($stdout);
            if ($message === '') {
                $message = "URE CLI exited with status {$exitCode}";
            }
            $errorCode = null;
            $details = null;

            foreach ([$stdout, $stderr] as $candidate) {
                $trimmed = trim($candidate);
                if (str_starts_with($trimmed, '{')) {
                    $decoded = json_decode($trimmed, true);
                    if (is_array($decoded)) {
                        $err = $decoded['error'] ?? null;
                        if (is_array($err)) {
                            $message = isset($err['message']) ? (string) $err['message'] : $message;
                            $errorCode = isset($err['code']) ? (string) $err['code'] : null;
                            $details = $err['details'] ?? $decoded;
                        } elseif (is_string($err)) {
                            $message = $err;
                            $errorCode = isset($decoded['code']) ? (string) $decoded['code'] : null;
                            $details = $decoded['details'] ?? null;
                        } else {
                            $message = (string) ($decoded['message'] ?? $decoded['failure_desc'] ?? $message);
                            $errorCode = isset($decoded['code']) ? (string) $decoded['code'] : null;
                            $details = $decoded;
                        }
                        break;
                    }
                }
            }

            throw UreException::forExitCode($exitCode, $message, $errorCode, null, $details);
        }

        $trimmedOut = trim($stdout);
        if ($trimmedOut === '') {
            return [];
        }

        $decoded = json_decode($trimmedOut, true);
        if (json_last_error() !== JSON_ERROR_NONE) {
            throw new UreException(
                'URE CLI returned invalid JSON for `' . implode(' ', $args) . '`: ' . json_last_error_msg()
            );
        }

        return is_array($decoded) ? $decoded : ['value' => $decoded];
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
        throw new ValidationException("HTTP call {$method} {$path} attempted on CLI transport.");
    }

    public function close(): void
    {
    }

    private function findBinary(string $name): ?string
    {
        // Windows callers often leave out the extension.
        $names = PHP_OS_FAMILY === 'Windows' && pathinfo($name, PATHINFO_EXTENSION) === ''
            ? ["{$name}.exe", $name]
            : [$name];
        foreach ($names as $candidate) {
            if (is_file($candidate)) {
                // A bare "ure" would be looked up on PATH instead of being taken from this directory.
                return realpath($candidate) ?: $candidate;
            }
        }
        return $this->findInPath($names);
    }

    /**
     * @param list<string> $names
     */
    private function findInPath(array $names): ?string
    {
        $pathEnv = getenv('PATH');
        if (!is_string($pathEnv) || $pathEnv === '') {
            return null;
        }
        foreach (explode(PATH_SEPARATOR, $pathEnv) as $dir) {
            if ($dir === '') {
                continue;
            }
            foreach ($names as $name) {
                $candidate = rtrim($dir, '/\\') . DIRECTORY_SEPARATOR . $name;
                if (is_file($candidate)) {
                    return $candidate;
                }
            }
        }
        return null;
    }
}
