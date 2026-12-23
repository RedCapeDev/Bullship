<script lang="ts">
  import { listEvents, type AuditEvent } from '../api'
  import { errMsg, notify } from '../store.svelte'
  import Skeleton from '../Skeleton.svelte'
  import { fadeOut, pop } from '../motion'

  const types = [
    'flag.created', 'flag.updated', 'flag.deleted', 'state.updated',
    'env.created', 'env.updated', 'env.deleted',
    'project.created', 'project.updated', 'project.deleted',
    'segment.created', 'segment.updated', 'segment.deleted',
    'setting.updated', 'apikey.created', 'apikey.revoked',
    'user.created', 'user.updated', 'user.deleted',
    'service_account.created', 'service_account.deleted',
    'role.created', 'role.updated', 'role.deleted',
    'group.created', 'group.updated', 'group.deleted', 'access.updated',
    'pipeline.created', 'pipeline.saved', 'pipeline.deleted', 'run.started', 'run.finished',
    'run.cancelled', 'step.approved', 'step.rejected', 'release.promoted', 'flag.set_by_pipeline',
    'http.POST', 'http.PUT', 'http.PATCH', 'http.DELETE',
  ]
  const pageSize = 50

  type Saved = { before?: { nodes?: { id: string; label?: string; type?: string; params?: unknown }[] }; after?: { nodes?: { id: string; label?: string; type?: string; params?: unknown }[] } }

  let events = $state<AuditEvent[]>([])
  let type = $state('')
  let shown = $state<number | null>(null)
  let loading = $state(true)
  let loadingMore = $state(false)
  let hasMore = $state(false)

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
    loading = true
    loadingMore = false
    hasMore = false
    events = []
    listEvents({ type: t || undefined, limit: pageSize })
      .then(
        (e) => {
          if (t !== type) return
          events = e
          hasMore = e.length === pageSize
        },
        (e) => t === type && notify(errMsg(e), 'err'),
      )
      .finally(() => t === type && (loading = false))
  })

  async function loadMore() {
    const t = type
    const before = events.at(-1)?.id
    if (before === undefined || loadingMore) return
    loadingMore = true
    try {
      const page = await listEvents({ type: t || undefined, limit: pageSize, before })
      if (t !== type) return
      events = [...events, ...page]
      hasMore = page.length === pageSize
    } catch (e) {
      if (t === type) notify(errMsg(e), 'err')
    } finally {
      if (t === type) loadingMore = false
    }
  }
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
  .tr span small {
    display: block;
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
