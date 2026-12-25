<script lang="ts">
  import { exportEvents, listEvents, type AuditEvent, type AuditQuery } from '../api'
  import { db, errMsg, notify, ui } from '../store.svelte'
  import Skeleton from '../Skeleton.svelte'
  import { fadeOut, pop } from '../motion'
  import JsonDiff from '../components/JsonDiff.svelte'

  const types = [
    'flag.created', 'flag.updated', 'flag.deleted', 'state.updated',
    'env.created', 'env.updated', 'env.deleted',
    'project.created', 'project.updated', 'project.deleted',
    'segment.created', 'segment.updated', 'segment.deleted',
    'setting.updated', 'apikey.created', 'apikey.revoked',
    'user.created', 'user.updated', 'user.deleted',
    'service_account.created', 'service_account.updated', 'service_account.deleted',
    'role.created', 'role.updated', 'role.deleted',
    'group.created', 'group.updated', 'group.deleted', 'access.updated',
    'pipeline.created', 'pipeline.saved', 'pipeline.deleted', 'run.started', 'run.finished',
    'run.cancelled', 'step.approved', 'step.rejected', 'release.promoted', 'flag.set_by_pipeline',
    'webhook.created', 'webhook.updated', 'webhook.rotated', 'webhook.deleted', 'webhook.disabled',
    'http.POST', 'http.PUT', 'http.PATCH', 'http.DELETE',
  ]
  const pageSize = 50

  type Saved = { before?: { nodes?: { id: string; label?: string; type?: string; params?: unknown }[] }; after?: { nodes?: { id: string; label?: string; type?: string; params?: unknown }[] } }

  let events = $state<AuditEvent[]>([])
  let type = $state('')
  let project = $state('')
  let env = $state('')
  let flag = $state(ui.auditFlag)
  let actor = $state('')
  let from = $state('')
  let to = $state('')
  let shown = $state<number | null>(null)
  let loading = $state(true)
  let loadingMore = $state(false)
  let exporting = $state(false)
  let hasMore = $state(false)
  let requestID = 0

  function iso(value: string) {
    if (!value) return undefined
    const date = new Date(value)
    return Number.isNaN(date.getTime()) ? undefined : date.toISOString()
  }

  function query(): AuditQuery {
    return {
      type: type || undefined,
      project: project || undefined,
      env: env || undefined,
      flag: flag.trim() || undefined,
      actor: actor.trim() || undefined,
      from: iso(from),
      to: iso(to),
    }
  }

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
    const filters = query()
    const id = ++requestID
    shown = null
    loading = true
    loadingMore = false
    hasMore = false
    events = []
    listEvents({ ...filters, limit: pageSize })
      .then(
        (page) => {
          if (id !== requestID) return
          events = page
          hasMore = page.length === pageSize
        },
        (e) => id === requestID && notify(errMsg(e), 'err'),
      )
      .finally(() => id === requestID && (loading = false))
  })

  async function loadMore() {
    const filters = query()
    const id = requestID
    const cursor = events.at(-1)?.id
    if (cursor === undefined || loadingMore) return
    loadingMore = true
    try {
      const page = await listEvents({ ...filters, limit: pageSize, cursor })
      if (id !== requestID) return
      events = [...events, ...page]
      hasMore = page.length === pageSize
    } catch (e) {
      if (id === requestID) notify(errMsg(e), 'err')
    } finally {
      if (id === requestID) loadingMore = false
    }
  }

  async function download() {
    exporting = true
    try {
      const blob = await exportEvents(query())
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = 'bullship-audit.ndjson'
      link.click()
      URL.revokeObjectURL(url)
    } catch (e) {
      notify(errMsg(e), 'err')
    } finally {
      exporting = false
    }
  }

  function clearFilters() {
    type = ''
    project = ''
    env = ''
    flag = ''
    actor = ''
    from = ''
    to = ''
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Audit</h1>
      <p>{events.length} events in this view</p>
    </div>
    <div class="head-actions">
      <button class="secondary" type="button" disabled={exporting} onclick={download}>
        {exporting ? 'Exporting…' : 'Export NDJSON'}
      </button>
      <button class="secondary" type="button" onclick={clearFilters}>Clear filters</button>
    </div>
  </header>

  <div class="filters">
    <label>Event type
      <select aria-label="Event type" bind:value={type}>
        <option value="">All types</option>
        {#each types as t (t)}<option value={t}>{t}</option>{/each}
      </select>
    </label>
    <label>Project
      <select bind:value={project}>
        <option value="">All projects</option>
        {#each db.projects as p (p.key)}<option value={p.key}>{p.key}</option>{/each}
      </select>
    </label>
    <label>Environment
      <select bind:value={env}>
        <option value="">All environments</option>
        {#each db.envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}
      </select>
    </label>
    <label>Flag
      <input class="mono" placeholder="Flag key" bind:value={flag} />
    </label>
    <label>Actor
      <input placeholder="ID, name, or type" bind:value={actor} />
    </label>
    <label>From
      <input type="datetime-local" bind:value={from} />
    </label>
    <label>To
      <input type="datetime-local" bind:value={to} />
    </label>
  </div>

  <div class="table" aria-busy={loading}>
    <div class="grid" style="--cols: 180px minmax(0,1fr) 170px minmax(0,1.4fr)">
      <div class="tr th"><span>Time</span><span>Actor</span><span>Type</span><span>Target</span></div>
      {#if loading}
        <Skeleton rows={8} cols={4} />
      {:else}
        {#each events as e (e.id)}
          <div class="tr">
            <span class="dim">{new Date(e.at).toLocaleString()}</span>
            <span>{e.actor_name}<small class="dim">{e.actor_type}</small></span>
            <span class="mono dim">{e.type}</span>
            <button class="link mono" type="button" aria-expanded={shown === e.id} onclick={() => (shown = shown === e.id ? null : e.id)}>{e.target}</button>
          </div>
          {#if shown === e.id}
            <div class="detail" in:pop out:fadeOut>
              <p>{e.ip || 'Unknown IP'} · {e.user_agent || 'Unknown user agent'}</p>
              {#if e.type === 'pipeline.saved'}
                {@const d = diff(e.data)}
                <p class="mono">added: {d.added.join(', ') || 'none'}</p>
                <p class="mono">removed: {d.removed.join(', ') || 'none'}</p>
                <p class="mono">changed: {d.changed.join(', ') || 'none'}</p>
              {:else if e.before !== null && e.before !== undefined}
                <JsonDiff before={e.before} after={e.data} />
              {:else if e.type === 'state.updated'}
                <JsonDiff before={e.before} after={e.data} />
              {:else}
                <pre>{JSON.stringify(e.data, null, 2)}</pre>
              {/if}
            </div>
          {/if}
        {:else}
          <div class="empty"><b>No events</b>Nothing matches this filter.</div>
        {/each}
      {/if}
    </div>
  </div>
  {#if hasMore && !loading}
    <button class="secondary" type="button" disabled={loadingMore} onclick={loadMore}>
      {loadingMore ? 'Loading…' : 'Load more'}
    </button>
  {/if}
</div>

<style>
  .head-actions {
    display: flex;
    gap: 8px;
  }
  .filters {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
    gap: 10px;
    margin-bottom: 14px;
  }
  .filters label {
    display: grid;
    gap: 5px;
    color: var(--soft);
    font-size: var(--text-xs);
  }
  .filters input,
  .filters select {
    min-width: 0;
  }
  .tr span small {
    display: block;
  }
  .detail {
    padding: 10px 18px;
    background: var(--panel);
    border-bottom: 1px solid var(--line-soft);
    font-size: var(--text-xs);
    color: var(--soft);
  }
  .detail p {
    margin: 2px 0 8px;
  }
  .detail pre {
    margin: 0;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    font: var(--text-xs) var(--mono);
  }
  @media (max-width: 640px) {
    .head-actions {
      grid-template-columns: 1fr;
      flex-wrap: wrap;
    }
  }
</style>
