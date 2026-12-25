<script lang="ts">
  import { listEvents, type AuditEvent } from '../api'
  import { errMsg, notify } from '../store.svelte'
  import JsonDiff from './JsonDiff.svelte'

  let { flag }: { flag: string } = $props()
  const pageSize = 20
  let events = $state<AuditEvent[]>([])
  let loading = $state(true)
  let loadingMore = $state(false)
  let hasMore = $state(false)
  let expanded = $state<number | null>(null)
  let loadError = $state('')
  let requestID = 0

  $effect(() => {
    const key = flag
    const id = ++requestID
    events = []
    expanded = null
    loading = true
    hasMore = false
    loadError = ''
    listEvents({ flag: key, limit: pageSize }).then(
      (page) => {
        if (id !== requestID) return
        events = page
        hasMore = page.length === pageSize
      },
      (error) => {
        if (id !== requestID) return
        loadError = errMsg(error)
        notify(loadError, 'err')
      },
    ).finally(() => id === requestID && (loading = false))
  })

  async function loadMore() {
    const id = requestID
    const cursor = events.at(-1)?.id
    if (cursor === undefined || loadingMore) return
    loadingMore = true
    try {
      const page = await listEvents({ flag, limit: pageSize, cursor })
      if (id !== requestID) return
      events = [...events, ...page]
      hasMore = page.length === pageSize
    } catch (error) {
      if (id === requestID) {
        loadError = errMsg(error)
        notify(loadError, 'err')
      }
    } finally {
      if (id === requestID) loadingMore = false
    }
  }
</script>

<section class="timeline" aria-label={`Timeline for ${flag}`} aria-busy={loading}>
  <h3>Timeline <code>{flag}</code></h3>
  {#if loading}
    <p role="status">Loading timeline…</p>
  {:else if loadError}
    <p role="alert">{loadError}</p>
  {:else if events.length === 0}
    <p>No events for this flag.</p>
  {:else}
    <ol>
      {#each events as event (event.id)}
        <li>
          <button type="button" aria-expanded={expanded === event.id} onclick={() => expanded = expanded === event.id ? null : event.id}>
            <span class="type">{event.type}</span>
            <span>{event.env || '—'} · {event.actor_name}</span>
            <time datetime={event.at}>{new Date(event.at).toLocaleString()}</time>
          </button>
          {#if expanded === event.id}
            <div class="details">
              <p>{event.ip || 'Unknown IP'} · {event.user_agent || 'Unknown user agent'}</p>
              <JsonDiff before={event.before} after={event.data} />
            </div>
          {/if}
        </li>
      {/each}
    </ol>
    {#if hasMore}
      <button class="secondary" type="button" disabled={loadingMore} onclick={loadMore}>
        {loadingMore ? 'Loading…' : 'Load more'}
      </button>
    {/if}
    {#if loadError}<p role="alert">{loadError}</p>{/if}
  {/if}
</section>

<style>
  .timeline { margin-top: 16px; }
  .timeline h3 { margin: 0 0 10px; }
  .timeline ol { display: grid; gap: 6px; margin: 0; padding: 0; list-style: none; }
  .timeline li { border: 1px solid var(--line); border-radius: var(--r-field); overflow: hidden; }
  .timeline li > button { display: flex; width: 100%; justify-content: space-between; gap: 12px; padding: 10px; border: 0; background: var(--surface); color: var(--text); text-align: left; }
  .timeline li > button:hover { background: var(--hover); }
  .type { font-family: var(--mono); }
  time { color: var(--muted); }
  .details { padding: 10px; background: var(--panel); }
  .details p { margin: 0 0 8px; color: var(--muted); font-size: var(--text-xs); }
  @media (max-width: 640px) { .timeline li > button { flex-direction: column; } }
</style>
