<script lang="ts">
  let { h, w, rows = 0, cols = 1, label = 'Loading' }: { h?: string; w?: string; rows?: number; cols?: number; label?: string } = $props()
</script>

{#if label}<span class="sr">{label}</span>{/if}
{#if rows}
  {#each Array(rows) as _, r (r)}
    <div class="tr skel-row" aria-hidden="true">
      {#each Array(cols) as _, c (c)}
        <span class="skel line" style:width="{c === 0 ? 70 - (r % 3) * 12 : 55 - ((r + c) % 3) * 10}%"></span>
      {/each}
    </div>
  {/each}
{:else}
  <span class="skel {w ? 'line' : 'block'}" style:height={h} style:width={w} aria-hidden="true"></span>
{/if}
