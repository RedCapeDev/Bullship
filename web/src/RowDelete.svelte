<script lang="ts">
  // Two-step delete: the first click asks, the second confirms. `locked` is the reason the action is blocked.
  let { label = 'Delete', locked = '', onconfirm }: { label?: string; locked?: string; onconfirm: () => void } = $props()
  let asking = $state(false)
</script>

<div class="row-end">
  {#if asking}
    <button class="sm" type="button" onclick={() => (asking = false)}>Keep</button>
    <button
      class="sm danger"
      type="button"
      onclick={() => {
        asking = false
        onconfirm()
      }}>{label}</button
    >
  {:else}
    <button class="sm quiet" type="button" disabled={!!locked} title={locked || undefined} onclick={() => (asking = true)}
      >{label}</button
    >
  {/if}
</div>
