<?php

declare(strict_types=1);

namespace Ure\Exception;

/**
 * Cryptographic integrity, signature, or decryption failure (exit code 4).
 */
final class IntegrityException extends UreException
{
    public const DEFAULT_EXIT_CODE = 4;
    public const DEFAULT_ERROR_CODE = 'ERR_INTEGRITY';
}
