<script lang="ts">
  import type { Rule, Segment } from '../api'
  import { jsonInput } from '../store.svelte'
  import { keepsTextValue, olderSdkNote, versionAndRegexOperators } from '../operators'

  let { rules = $bindable<Rule[]>([]), segments = [], project = 'default' }:
    { rules: Rule[]; segments: Segment[]; project: string } = $props()

  function addRule() {
    rules = [...rules, { conditions: [], segments: [], value: false }]
  }

  function addCondition(ruleIndex: number) {
    const rule = rules[ruleIndex]
    rule.conditions = [...rule.conditions, { attr: '', op: 'eq', value: true }]
  }

  function setRollout(rule: Rule, percent: number) {
    rule.rollout = { percent, stickiness: rule.rollout?.stickiness || 'userId' }
  }

  function addVariant(rule: Rule) {
    rule.variants = [...(rule.variants ?? []), { value: false, weight: 500 }]
  }
</script>

<div class="rule-editor">
  {#each rules as rule, i (i)}
    <div class="rule-card">
      <div class="panel-head"><b>Rule {i + 1}</b>
        <div>
          <button class="secondary" type="button" onclick={() => rules = rules.filter((_, n) => n !== i)}>Remove</button>
        </div>
      </div>
      {#each rule.conditions as condition, ci (ci)}
        <div class="fields">
          <label>Attribute<input bind:value={condition.attr} placeholder="country" /></label>
          <label>Operator
            <select bind:value={condition.op}>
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
      <label>Segments
        <select multiple value={rule.segments ?? []} onchange={(e) => {
          rule.segments = Array.from(e.currentTarget.selectedOptions).map((o) => o.value)
        }}>
          {#each segments.filter((s) => s.project === '' || s.project === project) as segment (segment.key)}
            <option value={segment.key}>{segment.name || segment.key}</option>
          {/each}
        </select>
      </label>
      <label>Value JSON
        <input {@attach jsonInput(rule.value, (value) => (rule.value = value))} />
      </label>
      <label>Rollout
        <input type="range" min="0" max="100" step="0.01" value={rule.rollout?.percent ?? 100} oninput={(e) => setRollout(rule, Number(e.currentTarget.value))} />
        <small>{rule.rollout?.percent ?? 100}%</small>
      </label>
      {#if rule.variants?.length}
        <div class="panel-head"><b>Variants</b></div>
        {#each rule.variants as variant, vi (vi)}
          <div class="fields">
            <label>Value JSON<input {@attach jsonInput(variant.value, (value) => (variant.value = value))} /></label>
            <label>Weight<input type="number" min="0" max="1000" bind:value={variant.weight} /></label>
            <button class="secondary" type="button" onclick={() => rule.variants = rule.variants?.filter((_, n) => n !== vi)}>Remove</button>
          </div>
        {/each}
      {/if}
      <button class="secondary" type="button" onclick={() => addVariant(rule)}>Add variant</button>
    </div>
  {/each}
  <button class="secondary" type="button" onclick={addRule}>Add rule</button>
</div>
