<script lang="ts">
  import { onMount } from 'svelte'
  import Canvas from '../pipelines/Canvas.svelte'
  import { flip } from 'svelte/animate'
  import { cancelRun, decideStep, getPipelineVersion, getRun, listPipelines, listRuns, quietly, stepLog, streamRun, type Graph, type Pipeline, type Run } from '../api'
  import { errMsg, notify, ui } from '../store.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { DUR, fadeIn, fadeOut, ms, pop, rise } from '../motion'
  import ArrowLeft from '@lucide/svelte/icons/arrow-left'
  import CircleStop from '@lucide/svelte/icons/circle-stop'
  import ThumbsUp from '@lucide/svelte/icons/thumbs-up'
  import ThumbsDown from '@lucide/svelte/icons/thumbs-down'

  let runs = $state<Run[]>([])
  let pipes = $state<Pipeline[]>([])
  let filter = $state('')
  let open = $state<Run | null>(null)
  let openError = $state('')
  let graph = $state<Graph | null>(null)
  let node = $state('')
  let log = $state('')
  let comment = $state('')
  let logErr = $state('')
  let busy = $state<'' | 'cancel' | 'approve' | 'reject'>('')
  let loading = $state(true)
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
    if (my === loadSeq) loading = false
  }

  onMount(() => {
    listPipelines().then((p) => (pipes = p), (e) => notify(errMsg(e), 'err'))
    const t = setInterval(() => !ui.run && quietly(load), 5000)
    return () => clearInterval(t)
  })

  $effect(() => {
    filter
    loading = true
    load()
  })

  $effect(() => {
    const id = ui.run
    open = null
    openError = ''
    graph = null
    node = ''
    if (!id) return
    let dead = false
    let stop: (() => void) | undefined
    let timer: ReturnType<typeof setTimeout> | undefined
    const poll = async () => {
      if (dead || ['succeeded', 'failed', 'cancelled'].includes(open?.status ?? '')) return
      try {
        const r = await quietly(() => getRun(id))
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
        if (!dead) openError = errMsg(e)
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
    quietly(() => stepLog(id, n)).then(
      (l) => {
        if (my !== seq) return
        log = l
        logErr = ''
      },
      (e) => my === seq && (logErr = errMsg(e)),
    )
  })

  async function act(kind: typeof busy, fn: () => Promise<unknown>) {
    busy = kind
    try {
      await fn()
      comment = ''
      load()
    } catch (e) {
      notify(errMsg(e), 'err')
    } finally {
      busy = ''
    }
  }
</script>

{#if !ui.run}
  <div class="page" in:rise>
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

    <div class="table" aria-busy={loading}>
      <div class="grid" style="--cols: minmax(0,1.6fr) 70px 110px minmax(0,1fr) 170px 90px">
        <div class="tr th"><span>Pipeline</span><span>Version</span><span>Status</span><span>Actor</span><span>Started</span><span>Duration</span></div>
        {#if loading}
          <Skeleton rows={6} cols={6} />
        {:else}
        {#each runs as r (r.id)}
          <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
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
        {/if}
      </div>
    </div>
  </div>
{:else}
  <div class="page run-page" in:rise aria-busy={!openError && !(open && graph)}>
    <header class="head">
      <div>
        <button class="link" type="button" onclick={() => (ui.run = '')}><ArrowLeft size={14} />Runs</button>
        {#if open}
          <h1>{name(open.pipeline_id)}</h1>
          <p>v{open.version}, {open.actor}, <span class="pill st {open.status}">{open.status}</span>{open.error ? `, ${open.error}` : ''}</p>
        {:else if openError}
          <h1>Run {ui.run}</h1>
          <p class="error" role="alert">{openError}</p>
        {:else}
          <h1><Skeleton h="22px" w="200px" /></h1>
          <p><Skeleton w="160px" label="" /></p>
        {/if}
      </div>
      {#if open && live}
        <button class="secondary" type="button" disabled={!!busy} aria-busy={busy === 'cancel'} onclick={() => act('cancel', () => cancelRun(open!.id))}
          >{#if busy === 'cancel'}<Spinner />{/if}<CircleStop size={15} />Cancel run</button
        >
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
              <div class="approve" in:pop out:fadeOut>
                <h3>Approval</h3>
                <input name="comment" placeholder="Comment" aria-label="Comment" bind:value={comment} />
                <div class="row">
                  <button
                    class="primary"
                    type="button"
                    disabled={!!busy}
                    aria-busy={busy === 'approve'}
                    onclick={() => act('approve', () => decideStep(open!.id, step.node_id, true, comment))}
                    >{#if busy === 'approve'}<Spinner />{/if}<ThumbsUp size={15} />Approve</button
                  >
                  <button
                    class="secondary"
                    type="button"
                    disabled={!!busy}
                    aria-busy={busy === 'reject'}
                    onclick={() => act('reject', () => decideStep(open!.id, step.node_id, false, comment))}
                    >{#if busy === 'reject'}<Spinner />{/if}<ThumbsDown size={15} />Reject</button
                  >
                </div>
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
    {:else if !openError}
      <div class="view-skel"><Skeleton h="100%" label="" /></div>
    {/if}
  </div>
{/if}

<style>
  .side input {
    height: 40px;
    padding: 0 14px;
    border-radius: var(--r-field);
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
    background: var(--accent-wash);
    color: var(--accent-text);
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
    border-radius: var(--r-card);
    overflow: hidden;
    background: var(--surface);
  }
  .side {
    padding: 18px;
    overflow-y: auto;
    background: var(--panel);
    border-left: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 8px;
    align-items: flex-start;
  }
  .side h3 {
    margin: 12px 0 0;
    font-size: 10.5px;
    font-weight: 600;
    letter-spacing: 0.08em;
    text-transform: uppercase;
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
    padding: 12px 14px;
    border-radius: 14px;
    background: var(--field);
    box-sizing: border-box;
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
  .approve {
    width: 100%;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
  }
  .view-skel {
    flex: 1;
    min-height: 480px;
    display: flex;
    flex-direction: column;
  }
  .view-skel :global(.skel) {
    flex: 1;
  }
</style>
