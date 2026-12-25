<?php

declare(strict_types=1);

namespace Bullship\Sdk;

final class RecordedWaits
{
    public static array $seconds = [];
    public static int $skipped = 0;
}

function lcg_value(): float
{
    return 1.0;
}

function usleep(int $microseconds): void
{
    RecordedWaits::$seconds[] = $microseconds / 1_000_000;
    RecordedWaits::$skipped += $microseconds * 1000;
}

function hrtime(bool $asNumber): int
{
    return \hrtime($asNumber) + RecordedWaits::$skipped;
}
