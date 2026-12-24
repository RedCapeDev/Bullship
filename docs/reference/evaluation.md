---
title: Flag evaluation
description: How Bullship picks a flag value from rules, operators, segments, rollouts and variants, and what each reason string means.
---
# Flag evaluation

Flag evaluation takes a flag state and a context and returns a value and a reason. The server and the Go SDK use the same code, in the `eval/` package. Evaluation reads memory only. For the HTTP endpoints see [flags](../guides/flags.md#evaluate-flags) and the [SDK protocol](../sdks/protocol.md).

## Evaluation order of a flag

A flag evaluation runs these steps:

1. If the flag state has `enabled: false`, the value is `default` and the reason is `disabled`.
2. Otherwise the rules are tried in list order. The first rule that matches and passes its rollout and variant selection gives the value.
3. If no rule gives a value, the value is `default` and the reason is `default`.

A flag without a stored state in an environment is disabled and has the default `false`.

## Context attributes

The context is a JSON object, for example `{"userId":"user-42","country":"PL","age":31}`. A condition reads one top-level key of the context. The attribute name is not a path: `user.plan` means a key with a dot in its name, not a nested field.

A context value keeps its JSON type. The string `"31"` and the number `31` are different values.

The Go SDK converts context numbers to JSON numbers before it evaluates. Go code that calls the `eval` package directly must pass the types that `encoding/json` produces (`string`, `float64`, `bool`, `nil`, `[]any`, `map[string]any`). An `int` never equals a number in a condition.

## Rule fields

| Field | Type | Meaning |
|---|---|---|
| `conditions` | array of conditions | All conditions must match. An empty array matches every context |
| `segments` | array of segment keys | The context must also match every listed segment |
| `value` | any JSON | The value the rule serves. Omitted means `null`. Must be omitted or `null` when `variants` is set |
| `rollout` | object `{"percent", "stickiness"}` | Limits the rule to a share of units. See [rollouts](#rollouts) |
| `variants` | array of `{"value", "weight"}` | Splits matching units between values. See [variants](#variants) |

A rule with no conditions, no segments, no rollout and no variants matches every context.

## Condition operators

A condition is `{"attr": "country", "op": "eq", "value": "PL"}`.

| `op` | Matches when | Types |
|---|---|---|
| `eq` | The attribute equals `value` | Any JSON type. Both sides must have the same type and content |
| `neq` | The attribute does not equal `value` | Any JSON type |
| `in` | The attribute equals one item of `value` | `value` must be an array. A non-array `value` never matches |
| `contains` | The attribute contains `value` as a substring | Both must be strings. Case sensitive. An empty `value` matches any string |
| `gt` | The attribute is greater than `value` | Both must be numbers |
| `lt` | The attribute is less than `value` | Both must be numbers |

Equality rules for `eq`, `neq` and `in`:

- Strings compare byte for byte. Case matters.
- Numbers compare as 64-bit floating point, so `1` equals `1.0`.
- Arrays compare item by item in order. Objects compare key by key.

A condition on a missing attribute is false for every operator, including `neq`. An attribute that is present with the value `null` is not missing: it equals `null`.

A type mismatch makes `gt`, `lt` and `contains` false. It does not raise an error. There are no regular expression, version or date operators.

The API does not check the `op` or `attr` of a condition in a flag rule. A condition with an unknown `op` is accepted and never matches. Segment conditions are checked when you save the segment.

[Signal filters](../guides/signals.md) use the same operators.

## Segments

A segment is a named list of conditions that rules share. A rule matches a segment when the context matches all of the segment conditions. A rule with several segments must match all of them, and its own `conditions` too. There is no OR and no negation of a segment. To express OR, write several rules.

A rule that names a segment the configuration does not hold never matches. The API rejects an unknown segment key when you save a flag state. For how to create segments see [flags](../guides/flags.md#segments).

## Rollouts

A rule with `rollout` serves only a share of the units that match its conditions and segments.

| Field | Type | Default | Limits |
|---|---|---|---|
| `percent` | number | `0` | 0 to 100 with at most 2 decimals |
| `stickiness` | string | `userId` | Name of the context attribute that identifies the unit |

A unit is inside the rollout when its bucket (0 to 9999) is lower than `percent` times 100. A `rollout` object without `percent` means 0, so the rule never matches.

A unit that falls outside the rollout does not get the default at once. Evaluation continues with the next rule.

Raising `percent` keeps every unit that was already inside, because the bucket of a unit does not change.

## Missing stickiness attribute

A rule with a rollout or variants needs a unit value from the context. The accepted forms are:

| Context value | Unit string |
|---|---|
| Non-empty string | The string itself |
| Number | Shortest decimal form without exponent: `42`, `1.5` |
| Boolean | `true` or `false` |
| Missing, empty string, `null`, array, object | No unit |

A rule that needs a unit and finds none is skipped, and evaluation continues with the next rule. This also happens at `percent: 100`. A rule without rollout and variants needs no unit.

## Variants

A rule with `variants` splits the matching units between several values.

- Each variant has a `value` (any JSON, required) and an integer `weight`.
- Weights are 0 or more and add up to exactly 1000, so a weight of 500 means 50 percent.
- A variant with weight 0 is never served.

The unit attribute for variants is the rule's `rollout.stickiness`, or `userId` when the rule has no rollout. To split by another attribute without limiting the share, set `"rollout": {"percent": 100, "stickiness": "accountId"}`.

A rule with both a rollout and variants first checks the rollout, then picks the variant. The two use separate buckets.

Changing weights or the variant order can move units to another variant. An [experiment](../guides/experiments.md) locks the rules while it runs.

## Bucketing hash

A bucket depends on the flag key and the unit string. It does not depend on the environment, the project or the rule position. The same unit therefore lands in the same bucket in every environment, and two rules of one flag share rollout buckets.

The hash is:

1. FNV-1a, 32 bit (offset `2166136261`, prime `16777619`), over the bytes of the seed, then the byte `:`, then the bytes of the unit string.
2. The MurmurHash3 32-bit finalizer: `h ^= h >> 16; h *= 0x85ebca6b; h ^= h >> 13; h *= 0xc2b2ae35; h ^= h >> 16`.
3. The result modulo the number of buckets.

| Use | Seed | Buckets | Selected when |
|---|---|---|---|
| Rollout | flag key | 10000 | bucket is lower than `round(percent * 100)` |
| Variant | flag key plus `:variant` | 1000 | the first variant whose running weight total is higher than the bucket |

Test values for another implementation:

| Flag key | Unit | Rollout bucket | Variant bucket |
|---|---|---|---|
| `new-checkout` | `user-1` | 849 | 422 |
| `new-checkout` | `user-4` | 760 | 194 |
| `new-checkout` | `user-42` | 9209 | 396 |
| `new-checkout` | `42` | 2801 | 130 |

## Reason strings

The server returns a reason with each single-flag evaluation. Rule and variant numbers start at 0.

| Reason | Meaning |
|---|---|
| `disabled` | The flag state is disabled. The value is `default` |
| `default` | The flag is enabled and no rule gave a value |
| `rule:N` | Rule `N` gave the value, for example `rule:0` |
| `rule:N:variant:M` | Variant `M` of rule `N` gave the value |

The Go SDK adds two reasons of its own:

| Reason | Meaning |
|---|---|
| `not_ready` | The client has no configuration yet |
| `not_found` | The configuration has no flag with this key |

The server answers 404 for an unknown flag instead of a reason. [Insights](../guides/insights.md) counts evaluations by reason and also uses `stream` and `other` as counter names. Evaluation never returns those two.

## Worked example

A flag state with a segment rule and a 25 percent rollout:

```json
{
  "enabled": true,
  "default": false,
  "rules": [
    {
      "conditions": [{"attr": "country", "op": "eq", "value": "PL"}],
      "segments": ["beta-testers"],
      "value": true
    },
    {
      "conditions": [],
      "rollout": {"percent": 25, "stickiness": "userId"},
      "value": true
    }
  ]
}
```

With the flag key `new-checkout` and a segment `beta-testers` that requires `plan` in `["beta","internal"]`:

| Context | Value | Reason |
|---|---|---|
| `{"userId":"user-42","country":"PL","plan":"beta"}` | `true` | `rule:0` |
| `{"userId":"user-1"}` | `true` | `rule:1` |
| `{"userId":"user-42"}` | `false` | `default` |
| `{}` | `false` | `default` |
