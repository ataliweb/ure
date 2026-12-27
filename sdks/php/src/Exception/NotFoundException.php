<?php

declare(strict_types=1);

namespace Ure\Exception;

/**
 * Resource, checkpoint, or transaction not found (exit code 3).
 */
final class NotFoundException extends UreException
{
    public const DEFAULT_EXIT_CODE = 3;
    public const DEFAULT_ERROR_CODE = 'ERR_NOT_FOUND';
}
