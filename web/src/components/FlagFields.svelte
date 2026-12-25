<script module lang="ts">
  export const purposes = { release: 'Release', experiment: 'Experiment', operational: 'Operational', permission: 'Permission' }
</script>

<script lang="ts">
  import type { FlagDetails } from '../api'

  let { details = $bindable() }: { details: FlagDetails } = $props()
</script>

<label>Description <input placeholder="What does this flag control?" bind:value={details.description} /></label>
<label>Owner <input placeholder="Person or team" maxlength="200" bind:value={details.owner} /></label>
<label>Purpose
  <select bind:value={details.purpose}>
    <option value="">Not set</option>
    {#each Object.entries(purposes) as [value, label] (value)}<option {value}>{label}</option>{/each}
  </select>
</label>
<label>Remove by <input type="date" bind:value={details.remove_by} /></label>
