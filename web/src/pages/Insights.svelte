<script lang="ts">
  import { onMount } from 'svelte'
  import { flagInsights, listClients, listStale, type ClientInfo, type FlagInsights, type StaleFlag } from '../api'
  import { db, errMsg } from '../store.svelte'
  import Sparkline from '../components/Sparkline.svelte'
  import CodeReferences from '../components/CodeReferences.svelte'
  import Spinner from '../Spinner.svelte'

  const ranges = [
    { days: 1, label: '24 hours' },
    { days: 7, label: '7 days' },
    { days: 30, label: '30 days' },
    { days: 365, label: '1 year' },
  ]

  let picked = $state('')
  let days = $state(1)
  let version = $state(0)
  let insights = $state<FlagInsights | null>(null)
  let insightsError = $state('')
  let clients = $state<ClientInfo[]>([])
  let stale = $state<StaleFlag[]>([])
  let opened = $state('')
  let error = $state('')
  let loading = $state(true)
  let requestID = 0

  let owner = $state('')
  const owners = $derived([...new Set(stale.map((item) => item.owner ?? ''))].sort())
  const shownStale = $derived(owner && owners.includes(owner) ? stale.filter((item) => item.owner === owner) : stale)

  const flag = $derived(picked || db.flags[0]?.key || '')
  const breakdowns = $derived(
    insights
      ? [
          { title: 'Environment', rows: ranked(insights.envs) },
          { title: 'Reason', rows: ranked(insights.reasons) },
        ]
      : [],
  )

  onMount(() => void load())

  async function load() {
    loading = true
    error = ''
    version++
    try {
      ;[clients, stale] = await Promise.all([listClients(), listStale()])
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  $effect(() => {
    version
    const key = flag
    const span = days
    const id = ++requestID
    insightsError = ''
    if (!key) {
      insights = null
      return
    }
    const to = new Date()
    flagInsights(key, new Date(to.getTime() - span * 86_400_000), to).then(
      (next) => {
        if (id === requestID) insights = next
      },
      (e) => {
        if (id !== requestID) return
        insights = null
        insightsError = errMsg(e)
      },
    )
  })

  function ranked(counts: Record<string, number>) {
    return Object.entries(counts).sort((a, b) => b[1] - a[1])
  }

  function keyName(id: string) {
    return db.keys.find((key) => key.id === id)?.name ?? id
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Insights</h1>
      <p>Flag usage, connected clients and flags that can be removed</p>
    </div>
    <button class="secondary" type="button" onclick={load} disabled={loading} aria-busy={loading}>
      {#if loading}<Spinner />{/if}Refresh
    </button>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  <section class="panel" aria-labelledby="usage-heading">
    <div class="panel-head">
      <b id="usage-heading">Flag evaluations</b>
      <div class="filters">
        <label>Flag
          <select value={flag} onchange={(e) => (picked = e.currentTarget.value)}>
            {#each db.flags as f (f.key)}<option value={f.key}>{f.key}</option>{/each}
          </select>
        </label>
        <label>Range
          <select bind:value={days}>
            {#each ranges as range (range.days)}<option value={range.days}>{range.label}</option>{/each}
          </select>
        </label>
      </div>
    </div>
    {#if insightsError}
      <p class="error" role="alert">{insightsError}</p>
    {:else if insights}
      <p class="total"><b>{insights.total.toLocaleString()}</b> evaluations, per {insights.granularity}</p>
      <div class="chart"><Sparkline values={insights.series.map((point) => point.count)} width={800} height={96} /></div>
      <div class="span">
        <span>{new Date(insights.from).toLocaleString()}</span><span>{new Date(insights.to).toLocaleString()}</span>
      </div>
      {#if insights.total > 0}
        <div class="breakdowns">
          {#each breakdowns as group (group.title)}
            <table>
              <thead><tr><th scope="col">{group.title}</th><th scope="col" class="num">Evaluations</th></tr></thead>
              <tbody>
                {#each group.rows as [name, count] (name)}
                  <tr><td class="mono">{name}</td><td class="num">{count.toLocaleString()}</td></tr>
                {/each}
              </tbody>
            </table>
          {/each}
        </div>
      {/if}
    {:else if !flag}
      <p class="none">No flags yet.</p>
    {/if}
  </section>

  <section class="panel" aria-labelledby="clients-heading" aria-busy={loading}>
    <div class="panel-head"><b id="clients-heading">Connected clients</b><small>Seen in the last 24 hours, since the server started</small></div>
    {#if clients.length}
      <div class="scroll">
        <table>
          <thead>
            <tr>
              <th scope="col">App</th><th scope="col">SDK</th><th scope="col">Key</th><th scope="col">Last seen</th>
              <th scope="col" class="num">Requests/h</th><th scope="col" class="num">Instances</th>
            </tr>
          </thead>
          <tbody>
            {#each clients as client (`${client.key_id}\n${client.app}\n${client.sdk}`)}
              <tr>
                <td>{client.app || 'Not set'}</td><td class="mono">{client.sdk || 'Unknown'}</td><td>{keyName(client.key_id)}</td>
                <td>{new Date(client.last_seen).toLocaleString()}</td>
                <td class="num">{client.requests_last_hour.toLocaleString()}</td><td class="num">{client.instances}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else if !loading}
      <p class="none">No clients connected yet.</p>
    {/if}
  </section>

  <section class="panel" aria-labelledby="stale-heading" aria-busy={loading}>
    <div class="panel-head"><b id="stale-heading">Stale flags</b><small>Candidates for removal. Check your code first: SDKs older than this version do not report local evaluations</small>
      {#if owners.some(Boolean)}
        <div class="filters">
          <label>Owner
            <select bind:value={owner}>
              <option value="">All owners</option>
              {#each owners.filter(Boolean) as name (name)}<option value={name}>{name}</option>{/each}
            </select>
          </label>
        </div>
      {/if}
    </div>
    {#if stale.length}
      <div class="scroll">
        <table>
          <thead><tr><th scope="col">Flag</th><th scope="col">Project</th><th scope="col">Owner</th><th scope="col">Why</th><th scope="col">Remove by</th><th scope="col">Last evaluated</th><th scope="col">Code references</th></tr></thead>
          <tbody>
            {#each shownStale as item (item.flag)}
              <tr>
                <td class="mono">{item.flag}</td><td>{item.project}</td><td>{item.owner || 'Not set'}</td>
                <td>{#if item.kind === 'unused'}Not evaluated{:else if item.kind === 'overdue'}Removal date passed{:else}Constant value <code>{JSON.stringify(item.value)}</code>{/if}</td>
                <td>{item.remove_by || 'Not set'}</td>
                <td>{item.last_evaluated ? new Date(item.last_evaluated).toLocaleString() : 'Never'}</td>
                <td>
                  {#if item.code_references === undefined}
                    Not scanned
                  {:else if item.code_references === 0}
                    No code references
                  {:else}
                    <button class="secondary" type="button" aria-expanded={opened === item.flag} onclick={() => (opened = opened === item.flag ? '' : item.flag)}>
                      {item.code_references} {item.code_references === 1 ? 'place' : 'places'}
                    </button>
                  {/if}
                </td>
              </tr>
              {#if opened === item.flag}
                <tr><td colspan="7"><CodeReferences flag={item.flag} /></td></tr>
              {/if}
            {/each}
          </tbody>
        </table>
      </div>
    {:else if !loading}
      <p class="none">No stale flags.</p>
    {/if}
  </section>
</div>

<style>
  .filters { display: flex; flex-wrap: wrap; gap: 14px; }
  .filters label { display: flex; align-items: center; gap: 8px; color: var(--label); font-size: var(--text-xs); }
  .filters select { min-width: 130px; max-width: 260px; }
  .total { margin: 0; color: var(--muted); font-size: var(--text-sm); }
  .total b { color: var(--strong); font-size: 22px; font-weight: 600; }
  .chart :global(svg) { width: 100%; }
  .span { display: flex; justify-content: space-between; gap: 12px; color: var(--faint); font-size: var(--text-xs); }
  .breakdowns { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 24px; align-items: start; }
  .scroll { overflow-x: auto; }
  .none { margin: 0; color: var(--muted); font-size: var(--text-sm); }
  table { width: 100%; border-collapse: collapse; text-align: left; font-size: var(--text-sm); }
  th { padding: 10px 9px; color: var(--faint); font-size: var(--text-xs); font-weight: 600; white-space: nowrap; }
  td { padding: 10px 9px; color: var(--soft); border-top: 1px solid var(--line-soft); overflow-wrap: anywhere; }
  .num { text-align: right; font-variant-numeric: tabular-nums; }
</style>
