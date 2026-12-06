<script lang="ts">
  import Spinner from './Spinner.svelte'

  // Two-step delete: the first click asks, the second confirms. `locked` is the reason the action is blocked.
  let { label = 'Delete', locked = '', onconfirm }: { label?: string; locked?: string; onconfirm: () => unknown } = $props()
  let asking = $state(false)
  let busy = $state(false)

  async function confirm() {
    busy = true
    try {
      await onconfirm()
    } finally {
      busy = false
      asking = false
    }
  }
</script>

<div class="row-end">
  {#if asking}
    <button class="sm" type="button" disabled={busy} onclick={() => (asking = false)}>Keep</button>
    <button class="sm danger" type="button" disabled={busy} aria-busy={busy} onclick={confirm}
      >{#if busy}<Spinner size={12} />{/if}{label}</button
    >
  {:else}
    <button class="sm quiet" type="button" disabled={!!locked} title={locked || undefined} onclick={() => (asking = true)}
      >{label}</button
    >
  {/if}
</div>
