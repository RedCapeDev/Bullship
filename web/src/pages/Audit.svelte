<script lang="ts">
  import { listEvents, type AuditEvent } from '../api'
  import { errMsg, notify } from '../store.svelte'

  const types = ['pipeline.created', 'pipeline.saved', 'pipeline.deleted', 'run.started', 'run.finished', 'run.cancelled', 'step.approved', 'step.rejected', 'release.promoted', 'flag.set_by_pipeline', 'http.POST', 'http.PUT', 'http.PATCH', 'http.DELETE']

  type Saved = { before?: { nodes?: { id: string; label?: string; type?: string; params?: unknown }[] }; after?: { nodes?: { id: string; label?: string; type?: string; params?: unknown }[] } }

  let events = $state<AuditEvent[]>([])
  let type = $state('')
  let shown = $state<number | null>(null)

  function diff(data: unknown) {
    const d = data as Saved
    const key = (n: { type?: string; label?: string; params?: unknown }) => JSON.stringify([n.type, n.label, n.params])
    const before = new Map((d?.before?.nodes ?? []).map((n) => [n.id, key(n)]))
    const after = new Map((d?.after?.nodes ?? []).map((n) => [n.id, key(n)]))
    return {
      added: [...after.keys()].filter((id) => !before.has(id)),
      removed: [...before.keys()].filter((id) => !after.has(id)),
      changed: [...after.keys()].filter((id) => before.has(id) && before.get(id) !== after.get(id)),
    }
  }

  $effect(() => {
    const t = type
    shown = null
    listEvents({ type: t || undefined, limit: 100 }).then(
      (e) => t === type && (events = e),
      (e) => notify(errMsg(e), 'err'),
    )
  })
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Audit</h1>
      <p>Last {events.length} events</p>
    </div>
    <select aria-label="Event type" bind:value={type}>
      <option value="">all</option>
      {#each types as t (t)}<option value={t}>{t}</option>{/each}
    </select>
  </header>

  <div class="table">
    <div class="grid" style="--cols: 180px minmax(0,1fr) 170px minmax(0,1.4fr)">
      <div class="tr th"><span>Time</span><span>Actor</span><span>Type</span><span>Target</span></div>
      {#each events as e (e.id)}
        <div class="tr">
          <span class="dim">{new Date(e.at).toLocaleString()}</span>
          <span>{e.actor_name}</span>
          <span class="mono dim">{e.type}</span>
          <button class="link mono" type="button" aria-expanded={shown === e.id} onclick={() => (shown = shown === e.id ? null : e.id)}>{e.target}</button>
        </div>
        {#if shown === e.id}
          <div class="detail">
            {#if e.type === 'pipeline.saved'}
              {@const d = diff(e.data)}
              <p class="mono">added: {d.added.join(', ') || 'none'}</p>
              <p class="mono">removed: {d.removed.join(', ') || 'none'}</p>
              <p class="mono">changed: {d.changed.join(', ') || 'none'}</p>
            {:else}
              <pre>{JSON.stringify(e.data, null, 2)}</pre>
            {/if}
          </div>
        {/if}
      {:else}
        <div class="empty"><b>No events</b>Nothing matches this filter.</div>
      {/each}
    </div>
  </div>
</div>

<style>
  select {
    height: 34px;
    padding: 0 10px;
    border-radius: 8px;
    border: 1px solid var(--input-line);
    background: var(--bg);
    color: var(--strong);
    font: inherit;
    font-size: 13px;
  }
  .detail {
    padding: 10px 18px;
    background: var(--panel);
    border-bottom: 1px solid var(--line-soft);
    font-size: 12px;
    color: var(--soft);
  }
  .detail p {
    margin: 2px 0;
  }
  .detail pre {
    margin: 0;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    font: 12px var(--mono);
  }
</style>
