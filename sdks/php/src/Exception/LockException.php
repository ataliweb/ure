<?php

declare(strict_types=1);

namespace Ure\Exception;

/**
 * Workspace concurrency lock contention (exit code 7).
 */
final class LockException extends UreException
{
    public const DEFAULT_EXIT_CODE = 7;
    public const DEFAULT_ERROR_CODE = 'ERR_LOCKED';
}
