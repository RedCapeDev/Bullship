<script lang="ts">
  import type { Rule, Segment } from '../api'
  import { keepsTextValue, olderSdkNote, versionAndRegexOperators } from '../operators'

  let { rules = $bindable<Rule[]>([]), segments = [], project = 'default' }:
    { rules: Rule[]; segments: Segment[]; project: string } = $props()

  let invalid = $state<Record<number, boolean>>({})

  function setValue(index: number, text: string) {
    try {
      const value = JSON.parse(text)
      invalid[index] = false
      rules[index] = { ...rules[index], value }
    } catch {
      invalid[index] = true
    }
  }

  function addRule() {
    rules = [...rules, { conditions: [], segments: [], value: false }]
  }

  function addCondition(ruleIndex: number) {
    const rule = rules[ruleIndex]
    rule.conditions = [...rule.conditions, { attr: '', op: 'eq', value: true }]
  }

  function setConditionValue(ruleIndex: number, conditionIndex: number, text: string) {
    const condition = rules[ruleIndex].conditions[conditionIndex]
    if (keepsTextValue(condition.op)) {
      condition.value = text
      return
    }
    try {
      condition.value = JSON.parse(text)
    } catch {}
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
          <label>{keepsTextValue(condition.op) ? 'Value text' : 'Value JSON'}<input value={keepsTextValue(condition.op) ? String(condition.value ?? '') : JSON.stringify(condition.value)} oninput={(e) => setConditionValue(i, ci, e.currentTarget.value)} /></label>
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
        <input class:invalid={invalid[i]} value={JSON.stringify(rule.value)} oninput={(e) => setValue(i, e.currentTarget.value)} />
      </label>
      <label>Rollout
        <input type="range" min="0" max="100" step="0.01" value={rule.rollout?.percent ?? 100} oninput={(e) => setRollout(rule, Number(e.currentTarget.value))} />
        <small>{rule.rollout?.percent ?? 100}%</small>
      </label>
      {#if rule.variants?.length}
        <div class="panel-head"><b>Variants</b></div>
        {#each rule.variants as variant, vi (vi)}
          <div class="fields">
            <label>Value JSON<input value={JSON.stringify(variant.value)} oninput={(e) => {
              try { variant.value = JSON.parse(e.currentTarget.value) } catch {}
            }} /></label>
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
