<script lang="ts">
  import {
    createPipeline,
    deletePipeline,
    getPipeline,
    getPipelineVersion,
    listPipelines,
    planPipeline,
    savePipeline,
    startRun,
    type Graph,
    type Pipeline,
    type PlanNode,
  } from '../api'
  import { db, errMsg, focus, leave, notify, ui } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Canvas from '../pipelines/Canvas.svelte'
  import ParamPanel from '../pipelines/ParamPanel.svelte'
  import { blocks, groups } from '../pipelines/blocks'

  let list: Pipeline[] = $state([])
  let creating = $state(false)
  let form = $state({ project: 'default', name: '' })
  let formError = $state('')

  let pipe = $state<Pipeline | null>(null)
  let graph: Graph = $state({ nodes: [], edges: [] })
  let version = $state(0)
  let sel: { node?: string; edge?: string } | null = $state(null)
  let mode: 'edit' | 'plan' = $state('edit')
  let plan: PlanNode[] = $state([])
  let asking: 'preview' | 'run' | null = $state(null)
  let runParams: Record<string, string> = $state({})

  const readonly = $derived(!pipe || version !== pipe.version)
  const declared = $derived(
    (graph.nodes.find((n) => n.type === 'start')?.params.params ?? []) as { name: string; default?: string }[],
  )

  async function attempt<T>(fn: () => Promise<T>): Promise<T | undefined> {
    try {
      return await fn()
    } catch (e) {
      notify(errMsg(e), 'err')
    }
  }

  $effect(() => () => (ui.dirty = false))

  const reload = async () => (list = (await attempt(listPipelines)) ?? list)
  reload()

  $effect(() => {
    const id = ui.pipeline
    pipe = null
    sel = null
    mode = 'edit'
    asking = null
    ui.dirty = false
    if (id) attempt(() => getPipeline(id)).then((p) => p && ui.pipeline === id && show(p))
  })

  function show(p: Pipeline) {
    pipe = p
    version = p.version
    graph = p.graph ?? { nodes: [], edges: [] }
    ui.dirty = false
  }

  function toggleCreate() {
    creating = !creating
    form = { project: ui.project === 'all' ? 'default' : ui.project, name: '' }
    formError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const name = form.name.trim()
    if (!name) return (formError = 'Name is required')
    const start = { id: 'start', type: 'start', label: 'Start', params: {}, position: { x: 0, y: 0 } }
    const p = await attempt(() => createPipeline({ project: form.project, name, graph: { nodes: [start], edges: [] } }))
    if (!p) return
    creating = false
    await reload()
    ui.pipeline = p.id
  }

  async function pickVersion(el: HTMLSelectElement) {
    if (!pipe) return
    const v = Number(el.value)
    const g = v === pipe.version ? pipe.graph : await attempt(() => getPipelineVersion(pipe!.id, v))
    if (!g) return (el.value = String(version))
    version = v
    graph = g
    sel = null
    mode = 'edit'
  }

  function change(g: Graph) {
    graph = g
    ui.dirty = true
  }

  function add(type: string) {
    let n = 1
    while (graph.nodes.some((x) => x.id === `${type}-${n}`)) n++
    const params = Object.fromEntries(blocks[type].params.filter((d) => d.default !== undefined).map((d) => [d.key, d.default]))
    const y = Math.max(-130, ...graph.nodes.map((x) => x.position.y)) + 130
    change({
      ...graph,
      nodes: [...graph.nodes, { id: `${type}-${n}`, type, label: blocks[type].label, params, position: { x: 0, y } }],
    })
    sel = { node: `${type}-${n}` }
  }

  async function save() {
    if (!pipe) return
    const p = await attempt(() => savePipeline(pipe!.id, $state.snapshot(graph)))
    if (!p) return
    notify(`Saved version ${p.version}`)
    const full = await attempt(() => getPipeline(p.id))
    if (ui.pipeline === p.id) show(full ?? (p.graph ? p : { ...p, graph: $state.snapshot(graph) }))
    reload()
  }

  function ask(kind: 'preview' | 'run') {
    runParams = Object.fromEntries(declared.map((d) => [d.name, d.default ?? '']))
    asking = kind
  }

  async function submit(ev: SubmitEvent) {
    ev.preventDefault()
    if (!pipe) return
    const id = pipe.id
    const body = { version, params: Object.fromEntries(Object.entries(runParams).filter(([, v]) => v !== '')) }
    if (asking === 'preview') {
      const res = await attempt(() => planPipeline(id, body))
      if (!res) return
      plan = res.nodes
      mode = 'plan'
      asking = null
    } else {
      const r = await attempt(() => startRun(id, body))
      if (!r) return
      ui.run = r.id
      ui.page = 'runs'
    }
  }
</script>

<svelte:window onbeforeunload={(e) => ui.dirty && e.preventDefault()} />

{#if !ui.pipeline}
  <div class="page">
    <header class="head">
      <div>
        <h1>Pipelines</h1>
        <p>{list.length} pipelines</p>
      </div>
      <button class="primary new" type="button" onclick={toggleCreate}>New pipeline</button>
    </header>

    {#if creating}
      <form class="panel" onsubmit={create}>
        <div class="panel-head"><b>New pipeline</b><small>Starts with a start block</small></div>
        <div class="fields">
          <label>Name <input placeholder="deploy-api" {@attach focus} bind:value={form.name} /></label>
          <label
            >Project
            <select bind:value={form.project}>
              {#each db.projects as p (p.key)}<option value={p.key}>{p.key}</option>{/each}
            </select></label
          >
        </div>
        <div class="panel-foot">
          <span class="error" role="alert">{formError}</span>
          <div>
            <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
            <button class="primary" type="submit">Create pipeline</button>
          </div>
        </div>
      </form>
    {/if}

    <div class="table">
      <div class="grid" style="--cols: minmax(0,2.4fr) minmax(0,1fr) 90px 120px">
        <div class="tr th"><span>Pipeline</span><span>Project</span><span>Version</span><span></span></div>
        {#each list as p (p.id)}
          <div class="tr">
            <div class="cell"><button class="link" type="button" onclick={() => (ui.pipeline = p.id)}>{p.name}</button></div>
            <div><span class="pill">{p.project}</span></div>
            <span class="mono dim">v{p.version}</span>
            <RowDelete onconfirm={() => attempt(() => deletePipeline(p.id)).then(reload)} />
          </div>
        {:else}
          <div class="empty"><b>No pipelines yet</b>Create one to get started.</div>
        {/each}
      </div>
    </div>
  </div>
{:else}
  <div class="page editor-page">
    <header class="head">
      <div>
        <button class="link" type="button" onclick={() => leave() && (ui.pipeline = '')}>Pipelines</button>
        <h1>{pipe?.name ?? 'Loading'}</h1>
        <p>
          {pipe?.project ?? ''} · version {version}{readonly ? ' (read-only)' : ''}{ui.dirty ? ' · unsaved changes' : ''}{mode === 'plan'
            ? ' · preview'
            : ''}
        </p>
      </div>
      <div class="actions">
        {#if pipe}
          <select
            aria-label="Version"
            value={version}
            disabled={ui.dirty}
            title={ui.dirty ? 'Save or reload to switch versions' : undefined}
            onchange={(e) => pickVersion(e.currentTarget)}
          >
            {#each pipe.versions ?? [{ version: pipe.version }] as v (v.version)}<option value={v.version}>v{v.version}</option>{/each}
          </select>
        {/if}
        {#if mode === 'plan'}
          <button class="secondary" type="button" onclick={() => (mode = 'edit')}>Back to editor</button>
        {/if}
        <button class="secondary" type="button" disabled={ui.dirty} title={ui.dirty ? 'Save first' : undefined} onclick={() => ask('preview')}
          >Preview</button
        >
        <button class="secondary" type="button" disabled={ui.dirty} title={ui.dirty ? 'Save first' : undefined} onclick={() => ask('run')}
          >Run</button
        >
        <button class="primary" type="button" disabled={readonly || !ui.dirty} onclick={save}>Save</button>
      </div>
    </header>

    {#if asking}
      <form class="panel" onsubmit={submit}>
        <div class="panel-head">
          <b>{asking === 'preview' ? 'Preview' : 'Run'} version {version}</b><small>Empty fields use no value</small>
        </div>
        {#if declared.length}
          <div class="fields">
            {#each declared as d (d.name)}
              <label class="mono">{d.name} <input bind:value={runParams[d.name]} /></label>
            {/each}
          </div>
        {/if}
        <div class="panel-foot">
          <span></span>
          <div>
            <button class="secondary" type="button" onclick={() => (asking = null)}>Cancel</button>
            <button class="primary" type="submit">{asking === 'preview' ? 'Show plan' : 'Start run'}</button>
          </div>
        </div>
      </form>
    {/if}

    {#if pipe}
      <div class="editor">
        <div class="palette">
          {#each groups as g (g)}
            <h2>{g}</h2>
            {#each Object.entries(blocks).filter(([, b]) => b.group === g) as [type, b] (type)}
              <button class="sm" type="button" disabled={readonly || mode !== 'edit' || (type === 'start' && graph.nodes.some((n) => n.type === 'start'))} onclick={() => add(type)}
                >{b.label}</button
              >
            {/each}
          {/each}
        </div>
        <Canvas
          {graph}
          {mode}
          {plan}
          onchange={readonly || mode !== 'edit' ? undefined : change}
          onselect={(s) => (sel = s)}
        />
        {#key version}
          <ParamPanel {graph} {sel} pipelines={list.filter((p) => p.id !== pipe?.id)} readonly={readonly || mode !== 'edit'} onchange={change} />
        {/key}
      </div>
    {/if}
  </div>
{/if}

<style>
  .editor-page {
    height: 100vh;
  }
  .actions {
    display: flex;
    gap: 8px;
    align-items: center;
  }
  .actions select {
    height: 34px;
    padding: 0 10px;
    border-radius: 8px;
    border: 1px solid var(--input-line);
    background: var(--bg);
    color: var(--strong);
    font: inherit;
    font-size: 13px;
  }
  .actions button:disabled {
    opacity: 0.5;
  }
  .editor {
    flex: 1;
    min-height: 480px;
    display: grid;
    grid-template-columns: 170px minmax(0, 1fr) 300px;
    border: 1px solid var(--line);
    border-radius: 12px;
    overflow: hidden;
    background: var(--surface);
  }
  .palette,
  .editor :global(.params) {
    padding: 14px;
    overflow-y: auto;
    background: var(--panel);
  }
  .palette {
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--line);
  }
  .editor :global(.params) {
    border-left: 1px solid var(--line);
  }
  .palette h2 {
    margin: 10px 0 4px;
    font-size: 11px;
    font-weight: 500;
    color: var(--faint);
  }
  .palette h2:first-child {
    margin-top: 0;
  }
  .palette .sm {
    text-align: left;
    color: var(--soft);
  }
  .palette .sm:hover:not(:disabled) {
    background: var(--hover);
  }
  .palette .sm:disabled {
    color: #3d4452;
  }
  @media (max-width: 960px) {
    .editor-page {
      height: auto;
    }
    .editor {
      grid-template-columns: 1fr;
    }
  }
</style>
