<?php

declare(strict_types=1);

namespace Ure\Exception;

/**
 * Post-recovery health probe failed and automatic rollback executed (exit code 6).
 */
final class HealthCheckException extends UreException
{
    public const DEFAULT_EXIT_CODE = 6;
    public const DEFAULT_ERROR_CODE = 'ERR_HEALTH_CHECK_FAILED';
}
