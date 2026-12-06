<script lang="ts">
  import { untrack } from 'svelte'

  let {
    value,
    kind,
    label,
    onchange,
  }: { value: unknown; kind: 'list' | 'map'; label: string; onchange: (v: unknown) => void } = $props()

  let rows = $state<string[][]>(
    untrack(() =>
      kind === 'list'
        ? (Array.isArray(value) ? value : []).map((x) => [String(x)])
        : Object.entries((value ?? {}) as Record<string, unknown>).map(([k, v]) => [k, String(v ?? '')]),
    ),
  )

  function write() {
    const kept = rows.filter((r) => r[0] !== '')
    if (!kept.length) return onchange(undefined)
    onchange(kind === 'list' ? kept.map((r) => r[0]) : Object.fromEntries(kept.map((r) => [r[0], r[1]])))
  }

  const dup = (i: number) => kind === 'map' && rows[i][0] !== '' && rows.some((r, j) => j !== i && r[0] === rows[i][0])
</script>

<span class="sub">{label}</span>
{#each rows as r, i}
  <div class="pair">
    <input
      class="mono"
      name="{label}-key-{i}"
      placeholder={kind === 'list' ? 'value' : 'name'}
      aria-label="{label} {kind === 'list' ? 'value' : 'name'} {i + 1}"
      aria-invalid={dup(i) || undefined}
      title={dup(i) ? 'Duplicate name: the last row wins' : undefined}
      value={r[0]}
      oninput={(e) => {
        r[0] = e.currentTarget.value
        write()
      }}
    />
    {#if kind === 'map'}
      <input name="{label}-value-{i}" placeholder="value" aria-label="{label} value {i + 1}" value={r[1]}
        oninput={(e) => {
          r[1] = e.currentTarget.value
          write()
        }}
      />
    {/if}
    <button
      class="sm"
      type="button"
      aria-label="Remove row {i + 1}"
      onclick={() => {
        rows.splice(i, 1)
        write()
      }}>×</button
    >
  </div>
{/each}
<button class="sm add" type="button" onclick={() => rows.push(kind === 'list' ? [''] : ['', ''])}>Add</button>

<style>
  .sub {
    font-size: 12px;
    color: var(--label);
  }
  .pair {
    display: flex;
    gap: 6px;
  }
  .pair input {
    min-width: 0;
    flex: 1;
    height: 32px;
    padding: 0 8px;
    border-radius: 8px;
    border: 1px solid var(--input-line);
    background: var(--bg);
    color: var(--strong);
    font: inherit;
    font-size: 12.5px;
  }
  .pair input[aria-invalid='true'] {
    border-color: var(--danger);
  }
  .add {
    align-self: flex-start;
  }
</style>
