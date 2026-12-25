<script lang="ts">
  import Check from '@lucide/svelte/icons/check'
  import Minus from '@lucide/svelte/icons/minus'
  import X from '@lucide/svelte/icons/x'
  import type { RuleExplanation } from '../api'
  import { db } from '../store.svelte'

  let { rule, number, matchedEarlier }: { rule: RuleExplanation; number: number; matchedEarlier: boolean } = $props()

  const reached = $derived(rule.outcome !== 'not_reached')
  const firstFailed = $derived(reached ? rule.conditions.findIndex((c) => !c.matched) : -1)
  const statuses = {
    matched: 'Matched, this rule decides the value',
    conditions: 'Not matched: a condition failed',
    rollout: 'Not matched: conditions passed, rollout did not',
    not_reached: 'Not checked',
  }
  const icons = { matched: Check, conditions: X, rollout: X, not_reached: Minus }
  const Icon = $derived(icons[rule.outcome])

  function segmentName(key: string) {
    return db.segments.find((s) => s.key === key)?.name || key
  }

  function show(value: unknown) {
    return JSON.stringify(value)
  }
</script>

<li class={['rule', rule.outcome]}>
  <div class="rule-head">
    <b>Rule {number}</b>
    <span class="status"><Icon size={14} aria-hidden="true" />{statuses[rule.outcome]}</span>
  </div>
  {#if !reached}
    <p class="note">{matchedEarlier ? 'An earlier rule matched.' : 'The flag is off.'}</p>
  {/if}

  {#if rule.conditions.length}
    <ul>
      {#each rule.conditions as c, i}
        <li class={['cond', { first: i === firstFailed }]}>
          <div class="cond-line">
            {#if reached}
              <span class={['verdict', c.matched ? 'pass' : 'fail']}>
                {#if c.matched}<Check size={13} aria-hidden="true" />Passed{:else}<X size={13} aria-hidden="true" />Failed{/if}
              </span>
            {/if}
            <code>{c.attr}</code>
            <code class="op">{c.op}</code>
            {#if i === firstFailed}<span class="pill warm">First failed condition</span>{/if}
            {#if c.segment}<span class="pill">Segment {segmentName(c.segment)}</span>{/if}
          </div>
          <dl>
            <dt>Expected</dt>
            <dd><code>{show(c.expected)}</code></dd>
            {#if reached}
              <dt>Actual</dt>
              <dd>
                {#if c.missing}
                  Missing: <code>{c.attr}</code> is not in the context
                {:else if c.truncated}
                  <code>{c.actual}</code> (shortened)
                {:else}
                  <code>{show(c.actual)}</code>
                {/if}
              </dd>
            {/if}
          </dl>
        </li>
      {/each}
    </ul>
  {:else if !rule.missing_segments}
    <p class="note">No conditions: every context passes.</p>
  {/if}

  {#each rule.missing_segments ?? [] as key}
    <p class="note warn">Segment <code>{key}</code> does not exist, so this rule can never match.</p>
  {/each}

  {#if reached && rule.rollout}
    {@const r = rule.rollout}
    <p class="note">
      {#if r.limit !== undefined}
        <b>Rollout to {r.limit}% by <code>{r.attr}</code>.</b>
        {#if r.missing}
          The context has no usable <code>{r.attr}</code>, so it cannot be placed in the rollout.
        {:else}
          This context is at {r.bucket}%, which is {(r.bucket ?? 0) < r.limit ? 'inside' : 'outside'} the rollout.
        {/if}
      {:else}
        <b>Variant split by <code>{r.attr}</code>.</b>
        {#if r.missing}The context has no usable <code>{r.attr}</code>, so no variant can be chosen.{/if}
      {/if}
    </p>
  {/if}
</li>

<style>
  .rule {
    display: flex; flex-direction: column; gap: 12px; padding: 16px; min-width: 0;
    border: 1px solid var(--line-strong); border-radius: var(--r-tile); background: var(--field);
  }
  .rule.matched { border-color: var(--on); }
  .rule-head { display: flex; align-items: center; justify-content: space-between; gap: 8px 12px; flex-wrap: wrap; }
  .rule-head b { font-family: var(--font-heading); font-size: var(--text-md); color: var(--strong); }
  .status { display: inline-flex; align-items: center; gap: 6px; font-size: var(--text-sm); font-weight: 600; color: var(--muted); }
  .matched .status { color: var(--on); }
  .conditions .status, .rollout .status { color: var(--danger); }
  ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 8px; }
  .cond { padding: 10px 12px; border-radius: var(--r-field); background: var(--surface); border: 1px solid var(--line); min-width: 0; }
  .cond.first { border-color: var(--accent); box-shadow: inset 3px 0 0 var(--accent); }
  .cond-line { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; min-width: 0; }
  .verdict { display: inline-flex; align-items: center; gap: 4px; font-size: var(--text-xs); font-weight: 600; }
  .verdict.pass { color: var(--on); }
  .verdict.fail { color: var(--danger); }
  code { font-family: var(--mono); font-size: var(--text-sm); color: var(--strong); overflow-wrap: anywhere; min-width: 0; }
  .op { color: var(--soft); }
  dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 12px; margin: 8px 0 0; font-size: var(--text-sm); }
  dt { color: var(--label); }
  dd { margin: 0; min-width: 0; max-height: 96px; overflow: auto; color: var(--soft); overflow-wrap: anywhere; }
  .note { margin: 0; font-size: var(--text-sm); color: var(--soft); overflow-wrap: anywhere; }
  .note b { font-weight: 600; }
  .warn { color: var(--warn); }
</style>
