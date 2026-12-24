<?php

declare(strict_types=1);

namespace Bullship\Sdk;

final class RecordedWaits
{
    public static array $seconds = [];
}

function lcg_value(): float
{
    return 1.0;
}

function usleep(int $microseconds): void
{
    RecordedWaits::$seconds[] = $microseconds / 1_000_000;
}
