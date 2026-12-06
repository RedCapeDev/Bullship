<script lang="ts">
  import { onMount } from 'svelte'
  import Canvas from '../pipelines/Canvas.svelte'
  import { cancelRun, decideStep, getPipelineVersion, getRun, listPipelines, listRuns, stepLog, streamRun, type Graph, type Pipeline, type Run } from '../api'
  import { errMsg, notify, ui } from '../store.svelte'

  let runs = $state<Run[]>([])
  let pipes = $state<Pipeline[]>([])
  let filter = $state('')
  let open = $state<Run | null>(null)
  let graph = $state<Graph | null>(null)
  let node = $state('')
  let log = $state('')
  let comment = $state('')
  let logErr = $state('')
  let busy = $state(false)
  let seq = 0
  let logKey = ''

  const name = (id: string) => pipes.find((p) => p.id === id)?.name ?? id
  const step = $derived(open?.steps?.find((s) => s.node_id === node))
  const approvable = $derived(step?.status === 'waiting' && graph?.nodes.find((n) => n.id === node)?.type === 'approval')
  const live = $derived(open?.status === 'running' || open?.status === 'waiting' || open?.status === 'pending')

  const when = (t: string | null) => (t ? new Date(t).toLocaleString() : '')
  function duration(r: Run) {
    if (!r.started_at) return ''
    const s = Math.round(((r.finished_at ? Date.parse(r.finished_at) : Date.now()) - Date.parse(r.started_at)) / 1000)
    return s >= 60 ? `${Math.floor(s / 60)}m ${s % 60}s` : `${s}s`
  }

  let loadSeq = 0
  async function load() {
    const my = ++loadSeq
    try {
      const r = await listRuns(filter || undefined, 100)
      if (my === loadSeq) runs = r
    } catch (e) {
      notify(errMsg(e), 'err')
    }
  }

  onMount(() => {
    listPipelines().then((p) => (pipes = p), (e) => notify(errMsg(e), 'err'))
    const t = setInterval(() => !ui.run && load(), 5000)
    return () => clearInterval(t)
  })

  $effect(() => {
    filter
    load()
  })

  $effect(() => {
    const id = ui.run
    open = null
    graph = null
    node = ''
    if (!id) return
    let dead = false
    let stop: (() => void) | undefined
    let timer: ReturnType<typeof setTimeout> | undefined
    const poll = async () => {
      if (dead || ['succeeded', 'failed', 'cancelled'].includes(open?.status ?? '')) return
      try {
        const r = await getRun(id)
        if (!dead) open = r
      } catch (e) {
        notify(errMsg(e), 'err')
      }
      timer = setTimeout(poll, 3000)
    }
    ;(async () => {
      try {
        const r = await getRun(id)
        const g = await getPipelineVersion(r.pipeline_id, r.version)
        if (dead) return
        open = r
        graph = g
        stop = streamRun(id, (x) => !dead && (open = x), () => poll())
      } catch (e) {
        notify(errMsg(e), 'err')
      }
    })()
    return () => {
      dead = true
      stop?.()
      clearTimeout(timer)
    }
  })

  $effect(() => {
    const id = open?.id
    const n = node
    open?.steps
    const key = `${id}/${n}`
    if (key !== logKey) {
      logKey = key
      log = ''
      logErr = ''
      comment = ''
    }
    if (!id || !n) return
    const my = ++seq
    stepLog(id, n).then(
      (l) => {
        if (my !== seq) return
        log = l
        logErr = ''
      },
      (e) => my === seq && (logErr = errMsg(e)),
    )
  })

  async function act(fn: () => Promise<unknown>) {
    busy = true
    try {
      await fn()
      comment = ''
      load()
    } catch (e) {
      notify(errMsg(e), 'err')
    } finally {
      busy = false
    }
  }
</script>

{#if !ui.run}
  <div class="page">
    <header class="head">
      <div>
        <h1>Runs</h1>
        <p>{runs.length} runs</p>
      </div>
      <select name="pipeline" aria-label="Pipeline" bind:value={filter}>
        <option value="">All pipelines</option>
        {#each pipes as p (p.id)}<option value={p.id}>{p.name}</option>{/each}
      </select>
    </header>

    <div class="table">
      <div class="grid" style="--cols: minmax(0,1.6fr) 70px 110px minmax(0,1fr) 170px 90px">
        <div class="tr th"><span>Pipeline</span><span>Version</span><span>Status</span><span>Actor</span><span>Started</span><span>Duration</span></div>
        {#each runs as r (r.id)}
          <div class="tr">
            <div class="cell"><button class="link" type="button" onclick={() => (ui.run = r.id)}>{name(r.pipeline_id)}</button></div>
            <span class="mono dim">v{r.version}</span>
            <div><span class="pill st {r.status}">{r.status}</span></div>
            <span class="dim">{r.actor}</span>
            <span class="dim">{when(r.started_at ?? r.created_at)}</span>
            <span class="dim">{duration(r)}</span>
          </div>
        {:else}
          <div class="empty"><b>No runs yet</b>Start one from a pipeline.</div>
        {/each}
      </div>
    </div>
  </div>
{:else}
  <div class="page run-page">
    <header class="head">
      <div>
        <button class="link" type="button" onclick={() => (ui.run = '')}>Runs</button>
        <h1>{open ? name(open.pipeline_id) : 'Loading'}</h1>
        <p>
          {#if open}v{open.version}, {open.actor}, <span class="pill st {open.status}">{open.status}</span>{open.error ? `, ${open.error}` : ''}{/if}
        </p>
      </div>
      {#if open && live}
        <button class="secondary" type="button" disabled={busy} onclick={() => act(() => cancelRun(open!.id))}>Cancel run</button>
      {/if}
    </header>

    {#if open && graph}
      <div class="view">
        <Canvas {graph} mode="run" steps={open.steps} onselect={(s) => (node = s?.node ?? '')} />
        <div class="side">
          {#if step}
            <b class="mono">{step.node_id}</b>
            <span class="pill st {step.status}">{step.status}</span>
            {#if step.error}<p class="err">{step.error}</p>{/if}
            {#if Object.keys(step.output ?? {}).length}
              <h3>Outputs</h3>
              <dl>
                {#each Object.entries(step.output) as [k, v] (k)}<dt class="mono">{k}</dt><dd class="mono">{v}</dd>{/each}
              </dl>
            {/if}
            {#if approvable}
              <h3>Approval</h3>
              <input name="comment" placeholder="Comment" aria-label="Comment" bind:value={comment} />
              <div class="row">
                <button class="primary" type="button" disabled={busy} onclick={() => act(() => decideStep(open!.id, step.node_id, true, comment))}>Approve</button>
                <button class="secondary" type="button" disabled={busy} onclick={() => act(() => decideStep(open!.id, step.node_id, false, comment))}>Reject</button>
              </div>
            {/if}
            <h3>Log</h3>
            {#if logErr}<p class="err">{logErr}</p>{/if}
            <pre>{log || (logErr ? '' : 'No log')}</pre>
          {:else}
            <p class="dim">Select a block to see its status, outputs and log.</p>
          {/if}
        </div>
      </div>
    {/if}
  </div>
{/if}

<style>
  .side input {
    height: 34px;
    padding: 0 10px;
    border-radius: 8px;
    border: 1px solid var(--input-line);
    background: var(--bg);
    color: var(--strong);
    font: inherit;
    font-size: 13px;
  }
  .st.succeeded {
    background: color-mix(in srgb, var(--on) 15%, transparent);
    color: var(--on);
  }
  .st.failed,
  .st.cancelled {
    background: color-mix(in srgb, var(--danger) 15%, transparent);
    color: var(--danger);
  }
  .st.running,
  .st.waiting {
    background: color-mix(in srgb, var(--accent) 15%, transparent);
    color: var(--accent-hover);
  }
  .run-page {
    height: 100vh;
  }
  .view {
    flex: 1;
    min-height: 480px;
    display: grid;
    grid-template-columns: minmax(0, 1fr) 320px;
    border: 1px solid var(--line);
    border-radius: 12px;
    overflow: hidden;
    background: var(--surface);
  }
  .side {
    padding: 14px;
    overflow-y: auto;
    background: var(--panel);
    border-left: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 8px;
    align-items: flex-start;
  }
  .side h3 {
    margin: 10px 0 0;
    font-size: 11px;
    font-weight: 500;
    color: var(--faint);
  }
  .side .err {
    margin: 0;
    color: var(--danger);
    font-size: 12.5px;
  }
  .side dl {
    margin: 0;
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 4px 10px;
    font-size: 12px;
    max-width: 100%;
  }
  .side dd {
    margin: 0;
    overflow-wrap: anywhere;
    color: var(--strong);
  }
  .side pre {
    margin: 0;
    width: 100%;
    max-height: 340px;
    overflow: auto;
    font: 12px var(--mono);
    color: var(--soft);
    white-space: pre-wrap;
  }
  .side input {
    width: 100%;
  }
  .row {
    display: flex;
    gap: 8px;
  }
</style>
