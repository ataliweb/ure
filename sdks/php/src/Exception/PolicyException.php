<?php

declare(strict_types=1);

namespace Ure\Exception;

/**
 * Policy violation, approval required, WORM retention lock, or blast-radius breach (exit code 5).
 */
final class PolicyException extends UreException
{
    public const DEFAULT_EXIT_CODE = 5;
    public const DEFAULT_ERROR_CODE = 'ERR_POLICY';
}
