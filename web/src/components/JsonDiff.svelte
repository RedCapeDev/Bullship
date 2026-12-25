<script lang="ts">
  import { diffJSON } from '../lib/diff'

  let { before, after }: { before: unknown; after: unknown } = $props()
  const rows = $derived(diffJSON(before, after))

  function format(value: unknown): string {
    const text = JSON.stringify(value, null, 2)
    return text === undefined ? 'undefined' : text
  }
</script>

{#if rows.length === 0}
  <p class="empty-diff">No differences</p>
{:else}
  <div class="diff-wrap">
    <table class="diff">
      <thead><tr><th>Path</th><th>Change</th><th>Before</th><th>After</th></tr></thead>
      <tbody>
        {#each rows as row, index (`${row.path}:${index}`)}
          <tr class={row.kind}>
            <td><code class="path">{row.path}</code></td>
            <td class="kind">{row.kind}</td>
            <td><pre>{row.kind === 'added' ? '' : format(row.before)}</pre></td>
            <td><pre>{row.kind === 'removed' ? '' : format(row.after)}</pre></td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

<style>
  .empty-diff { margin: 0; color: var(--muted); }
  .diff-wrap { max-width: 100%; overflow-x: auto; }
  .diff { width: 100%; border-collapse: separate; border-spacing: 0 5px; text-align: left; }
  .diff th { padding: 0 8px 3px; color: var(--muted); font-size: var(--text-xs); font-weight: 500; }
  .diff td { padding: 7px 8px; background: var(--surface); vertical-align: top; }
  .diff td:first-child { border-radius: 8px 0 0 8px; }
  .diff td:last-child { border-radius: 0 8px 8px 0; }
  .path { overflow-wrap: anywhere; color: var(--soft); }
  .kind { text-transform: capitalize; }
  .added .kind { color: var(--on); }
  .removed .kind { color: var(--danger); }
  .changed .kind { color: var(--warn); }
  pre { max-width: 30vw; margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; font: var(--text-xs) var(--mono); }
</style>
