<script lang="ts">
  import type { Condition, Rule, Segment } from '../api'
  import { jsonInput } from '../store.svelte'
  import { keepsTextValue, olderSdkNote, valueForOperator, versionAndRegexOperators } from '../operators'

  let { rules = $bindable<Rule[]>([]), segments = [], project = 'default' }:
    { rules: Rule[]; segments: Segment[]; project: string } = $props()

  function addRule() {
    rules = [...rules, { conditions: [], segments: [], value: false }]
  }

  function addCondition(ruleIndex: number) {
    const rule = rules[ruleIndex]
    rule.conditions = [...rule.conditions, { attr: '', op: 'eq', value: true }]
  }

  const conversions = new WeakMap<Condition, { from: unknown; to: string }>()

  function setOperator(condition: Condition, op: string) {
    const last = conversions.get(condition)
    const entered = last?.to === JSON.stringify(condition.value) ? last.from : $state.snapshot(condition.value)
    condition.op = op
    condition.value = valueForOperator(op, entered)
    conversions.set(condition, { from: entered, to: JSON.stringify(condition.value) })
  }

  function setRollout(rule: Rule, percent: number) {
    rule.rollout = { percent, stickiness: rule.rollout?.stickiness || 'userId' }
  }

  function addVariant(rule: Rule) {
    const variants = rule.variants ?? []
    rule.variants = [...variants, { value: variants.length ? false : rule.value, weight: 500 }]
    rule.value = null
  }

  function removeVariant(rule: Rule, index: number) {
    const variants = rule.variants ?? []
    if (variants.length === 1) rule.value = variants[0].value
    rule.variants = variants.filter((_, n) => n !== index)
  }
</script>

<div class="rule-editor">
  {#each rules as rule, i (i)}
    <div class="rule-card">
      <div class="panel-head"><b>Rule {i + 1}</b>
        <button class="secondary" type="button" onclick={() => rules = rules.filter((_, n) => n !== i)}>Remove</button>
      </div>
      {#each rule.conditions as condition, ci (ci)}
        <div class="fields">
          <label>Attribute<input bind:value={condition.attr} placeholder="country" /></label>
          <label>Operator
            <select value={condition.op} onchange={(e) => setOperator(condition, e.currentTarget.value)}>
              <option value="eq">equals</option><option value="neq">not equals</option>
              <option value="in">in</option><option value="contains">contains</option>
              <option value="gt">greater than</option><option value="lt">less than</option>
              {#each versionAndRegexOperators as o (o.op)}<option value={o.op}>{o.label}</option>{/each}
            </select>
          </label>
          {#if keepsTextValue(condition.op)}
            <label>Value text<input value={String(condition.value ?? '')} oninput={(e) => (condition.value = e.currentTarget.value)} /></label>
          {:else}
            <label>Value JSON<input {@attach jsonInput(condition.value, (value) => (condition.value = value))} /></label>
          {/if}
          <button class="secondary" type="button" onclick={() => rule.conditions = rule.conditions.filter((_, n) => n !== ci)}>Remove</button>
        </div>
      {/each}
      <button class="secondary" type="button" onclick={() => addCondition(i)}>Add condition</button>
      <div class="fields">
        <label>Segments
          <select multiple value={rule.segments ?? []} onchange={(e) => {
            rule.segments = Array.from(e.currentTarget.selectedOptions).map((o) => o.value)
          }}>
            {#each segments.filter((s) => s.project === '' || s.project === project) as segment (segment.key)}
              <option value={segment.key}>{segment.name || segment.key}</option>
            {/each}
          </select>
        </label>
        {#if !rule.variants?.length}
          <label>Value JSON
            <input {@attach jsonInput(rule.value, (value) => (rule.value = value))} />
          </label>
        {/if}
        <label>Rollout
          <input type="range" min="0" max="100" step="0.01" value={rule.rollout?.percent ?? 100} oninput={(e) => setRollout(rule, Number(e.currentTarget.value))} />
          <small>{rule.rollout?.percent ?? 100}%</small>
        </label>
      </div>
      {#if rule.variants?.length}
        <div class="panel-head"><b>Variants</b></div>
        {#each rule.variants as variant, vi (vi)}
          <div class="fields">
            <label>Value JSON<input {@attach jsonInput(variant.value, (value) => (variant.value = value))} /></label>
            <label>Weight<input type="number" min="0" max="1000" bind:value={variant.weight} /></label>
            <button class="secondary" type="button" onclick={() => removeVariant(rule, vi)}>Remove</button>
          </div>
        {/each}
      {/if}
      <button class="secondary" type="button" onclick={() => addVariant(rule)}>Add variant</button>
    </div>
  {/each}
  <button class="secondary" type="button" onclick={addRule}>Add rule</button>
</div>

<style>
  .rule-editor, .rule-card { display: flex; flex-direction: column; gap: 14px; }
  .rule-card { padding: 16px; border: 1px solid var(--line-strong); border-radius: var(--r-field); }
  .rule-editor > button, .rule-card > button { align-self: flex-start; }
  .fields { align-items: start; }
  .fields > button { place-self: end start; }
  select[multiple] { height: 84px; padding: 6px; background-image: none; }
  select[multiple] option { padding: 4px 8px; border-radius: 6px; background: transparent; }
  select[multiple] option:checked { background: var(--accent); color: var(--on-accent); }
  input[type='range'] { padding: 0; accent-color: var(--accent); }
</style>
