<?php

declare(strict_types=1);

namespace Ure\Exception;

/**
 * Invalid CLI usage, input, or configuration error (exit code 2).
 */
final class ValidationException extends UreException
{
    public const DEFAULT_EXIT_CODE = 2;
    public const DEFAULT_ERROR_CODE = 'ERR_INVALID_INPUT';
}
