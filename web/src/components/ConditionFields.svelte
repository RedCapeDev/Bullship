<script lang="ts">
  import type { Condition } from '../api'
  import { jsonInput } from '../store.svelte'
  import { keepsTextValue, valueForOperator, versionAndRegexOperators } from '../operators'

  let { condition = $bindable(), onremove }: { condition: Condition; onremove: () => void } = $props()

  const conversions = new WeakMap<Condition, { from: unknown; to: string }>()

  function setOperator(op: string) {
    const last = conversions.get(condition)
    const entered = last?.to === JSON.stringify(condition.value) ? last.from : $state.snapshot(condition.value)
    condition.op = op
    condition.value = valueForOperator(op, entered)
    conversions.set(condition, { from: entered, to: JSON.stringify(condition.value) })
  }
</script>

<div class="fields">
  <label>Attribute<input bind:value={condition.attr} placeholder="country" /></label>
  <label>Operator
    <select value={condition.op} onchange={(e) => setOperator(e.currentTarget.value)}>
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
  <button class="secondary" type="button" onclick={onremove}>Remove</button>
</div>

<style>
  .fields { align-items: start; }
  .fields > button { place-self: end start; }
</style>
