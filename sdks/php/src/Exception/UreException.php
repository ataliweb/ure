<?php

declare(strict_types=1);

namespace Ure\Exception;

use RuntimeException;
use Throwable;

/**
 * Base exception for all Universal Recovery Engine failures (exit code 1).
 */
class UreException extends RuntimeException
{
    public const DEFAULT_EXIT_CODE = 1;
    public const DEFAULT_ERROR_CODE = 'ERR_INTERNAL';

    public readonly string $errorCode;
    public readonly int $exitCode;
    public readonly ?int $httpStatus;
    public readonly mixed $details;

    public function __construct(
        string $message,
        ?string $errorCode = null,
        ?int $exitCode = null,
        ?int $httpStatus = null,
        mixed $details = null,
        ?Throwable $previous = null,
    ) {
        $resolvedExit = $exitCode ?? static::DEFAULT_EXIT_CODE;
        parent::__construct($message, $resolvedExit, $previous);
        $this->errorCode = $errorCode ?? static::DEFAULT_ERROR_CODE;
        $this->exitCode = $resolvedExit;
        $this->httpStatus = $httpStatus;
        $this->details = $details;
    }

    /**
     * Instantiate the typed subclass matching a URE CLI exit code (1..7).
     */
    public static function forExitCode(
        int $exitCode,
        string $message,
        ?string $errorCode = null,
        ?int $httpStatus = null,
        mixed $details = null,
        ?Throwable $previous = null,
    ): self {
        return match ($exitCode) {
            2 => new ValidationException($message, $errorCode, $exitCode, $httpStatus, $details, $previous),
            3 => new NotFoundException($message, $errorCode, $exitCode, $httpStatus, $details, $previous),
            4 => new IntegrityException($message, $errorCode, $exitCode, $httpStatus, $details, $previous),
            5 => new PolicyException($message, $errorCode, $exitCode, $httpStatus, $details, $previous),
            6 => new HealthCheckException($message, $errorCode, $exitCode, $httpStatus, $details, $previous),
            7 => new LockException($message, $errorCode, $exitCode, $httpStatus, $details, $previous),
            default => self::forErrorCodeOrDefault($errorCode, $message, $exitCode, $httpStatus, $details, $previous),
        };
    }

    /**
     * Map an HTTP REST v1 error status code and JSON body to a typed UreException.
     */
    public static function forHttpResponse(int $status, mixed $payload, string $fallback = ''): self
    {
        $message = $fallback !== '' ? $fallback : "URE HTTP error {$status}";
        $errorCode = null;
        $exitCode = null;
        $details = null;

        if (is_array($payload)) {
            $err = $payload['error'] ?? null;
            if (is_array($err)) {
                if (isset($err['message']) && is_string($err['message'])) {
                    $message = $err['message'];
                }
                if (isset($err['code'])) {
                    $errorCode = (string) $err['code'];
                }
                if (isset($err['exit_code']) && is_int($err['exit_code'])) {
                    $exitCode = $err['exit_code'];
                }
                $details = $err['details'] ?? null;
            } elseif (is_string($err)) {
                $message = $err;
                if (isset($payload['code'])) {
                    $errorCode = (string) $payload['code'];
                }
                if (isset($payload['exit_code']) && is_int($payload['exit_code'])) {
                    $exitCode = $payload['exit_code'];
                }
                $details = $payload['details'] ?? null;
            } else {
                if (isset($payload['message']) && is_string($payload['message'])) {
                    $message = $payload['message'];
                }
                if (isset($payload['code'])) {
                    $errorCode = (string) $payload['code'];
                }
                if (isset($payload['exit_code']) && is_int($payload['exit_code'])) {
                    $exitCode = $payload['exit_code'];
                }
                $details = $payload['details'] ?? null;
            }
        }

        if ($exitCode !== null && $exitCode >= 2 && $exitCode <= 7) {
            return self::forExitCode($exitCode, $message, $errorCode, $status, $details);
        }

        if ($errorCode !== null) {
            $byCode = self::forErrorCodeOrDefault($errorCode, $message, null, $status, $details);
            if ($byCode::class !== self::class) {
                return $byCode;
            }
        }

        return match ($status) {
            400 => new ValidationException($message, $errorCode, null, $status, $details),
            401, 403, 428, 429 => new PolicyException($message, $errorCode, null, $status, $details),
            404 => new NotFoundException($message, $errorCode, null, $status, $details),
            409 => new LockException($message, $errorCode, null, $status, $details),
            422 => new IntegrityException($message, $errorCode, null, $status, $details),
            502 => new HealthCheckException($message, $errorCode, null, $status, $details),
            default => new self($message, $errorCode, 1, $status, $details),
        };
    }

    private static function forErrorCodeOrDefault(
        ?string $errorCode,
        string $message,
        ?int $exitCode,
        ?int $httpStatus,
        mixed $details,
        ?Throwable $previous,
    ): self {
        $upper = strtoupper($errorCode ?? '');
        if ($upper !== '') {
            foreach (['ERR_INVALID', 'ERR_CONFIG', 'ERR_VALIDATION'] as $prefix) {
                if (str_starts_with($upper, $prefix)) {
                    return new ValidationException($message, $errorCode, $exitCode ?? 2, $httpStatus, $details, $previous);
                }
            }
            if (str_starts_with($upper, 'ERR_NOT_FOUND')) {
                return new NotFoundException($message, $errorCode, $exitCode ?? 3, $httpStatus, $details, $previous);
            }
            foreach (['ERR_INTEGRITY', 'ERR_SIGNATURE', 'ERR_CRYPTO', 'ERR_DECRYPT'] as $prefix) {
                if (str_starts_with($upper, $prefix)) {
                    return new IntegrityException($message, $errorCode, $exitCode ?? 4, $httpStatus, $details, $previous);
                }
            }
            foreach (['ERR_POLICY', 'ERR_APPROVAL', 'ERR_WORM', 'ERR_BLAST'] as $prefix) {
                if (str_starts_with($upper, $prefix)) {
                    return new PolicyException($message, $errorCode, $exitCode ?? 5, $httpStatus, $details, $previous);
                }
            }
            if (str_starts_with($upper, 'ERR_HEALTH')) {
                return new HealthCheckException($message, $errorCode, $exitCode ?? 6, $httpStatus, $details, $previous);
            }
            if (str_starts_with($upper, 'ERR_LOCK')) {
                return new LockException($message, $errorCode, $exitCode ?? 7, $httpStatus, $details, $previous);
            }
        }

        return new self($message, $errorCode, $exitCode ?? 1, $httpStatus, $details, $previous);
    }
}
