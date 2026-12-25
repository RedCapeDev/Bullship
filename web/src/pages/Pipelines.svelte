<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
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
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { flip } from 'svelte/animate'
  import { DUR, fadeIn, fadeOut, ms, pop, rise } from '../motion'
  import Canvas from '../pipelines/Canvas.svelte'
  import ParamPanel from '../pipelines/ParamPanel.svelte'
  import { blocks, groupLook, groups } from '../pipelines/blocks'
  import ArrowLeft from '@lucide/svelte/icons/arrow-left'
  import Eye from '@lucide/svelte/icons/eye'
  import Play from '@lucide/svelte/icons/play'
  import Save from '@lucide/svelte/icons/save'

  let list: Pipeline[] = $state([])
  let creating = $state(false)
  let form = $state({ project: 'default', name: '' })
  let formError = $state('')

  let pipe = $state<Pipeline | null>(null)
  let graph: Graph = $state({ nodes: [], edges: [] })
  let pipeError = $state('')
  let version = $state(0)
  let sel: { node?: string; edge?: string } | null = $state(null)
  let mode: 'edit' | 'plan' = $state('edit')
  let plan: PlanNode[] = $state([])
  let asking: 'preview' | 'run' | null = $state(null)
  let runParams: Record<string, string> = $state({})
  let loading = $state(true)
  let busy: 'create' | 'save' | 'submit' | null = $state(null)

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

  const reload = async () => {
    list = (await attempt(listPipelines)) ?? list
    loading = false
  }
  const busyWith = async <T,>(kind: NonNullable<typeof busy>, fn: () => Promise<T>) => {
    busy = kind
    try {
      return await fn()
    } finally {
      busy = null
    }
  }
  reload()

  $effect(() => {
    const id = ui.pipeline
    pipe = null
    pipeError = ''
    sel = null
    mode = 'edit'
    asking = null
    ui.dirty = false
    if (id)
      getPipeline(id).then(
        (p) => ui.pipeline === id && show(p),
        (e) => ui.pipeline === id && (pipeError = errMsg(e)),
      )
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

  if (ui.create === 'pipeline') {
    ui.create = ''
    toggleCreate()
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const name = form.name.trim()
    if (!name) return (formError = 'Name is required')
    const start = { id: 'start', type: 'start', label: 'Start', params: {}, position: { x: 0, y: 0 } }
    const p = await busyWith('create', () => attempt(() => createPipeline({ project: form.project, name, graph: { nodes: [start], edges: [] } })))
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
    const saved = await busyWith('save', async () => {
      const p = await attempt(() => savePipeline(pipe!.id, $state.snapshot(graph)))
      if (!p) return
      notify(`Saved version ${p.version}`)
      const full = await attempt(() => getPipeline(p.id))
      if (ui.pipeline === p.id) show(full ?? (p.graph ? p : { ...p, graph: $state.snapshot(graph) }))
      return p
    })
    if (saved) reload()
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
      const res = await busyWith('submit', () => attempt(() => planPipeline(id, body)))
      if (!res) return
      plan = res.nodes
      mode = 'plan'
      asking = null
    } else {
      const r = await busyWith('submit', () => attempt(() => startRun(id, body)))
      if (!r) return
      ui.run = r.id
      ui.page = 'runs'
    }
  }
</script>

<svelte:window onbeforeunload={(e) => ui.dirty && e.preventDefault()} />

{#if !ui.pipeline}
  <div class="page" in:rise>
    <header class="head">
      <div>
        <h1>Pipelines</h1>
        <p>{list.length} pipelines</p>
      </div>
      <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} strokeWidth={2.2} />New pipeline</button>
    </header>

    {#if creating}
      <form class="panel" onsubmit={create} in:pop out:fadeOut>
        <div class="panel-head"><b>New pipeline</b><small>Starts with a start block</small></div>
        <div class="fields">
          <label>Name <input name="name" placeholder="deploy-api" {@attach focus} bind:value={form.name} /></label>
          <label
            >Project
            <select name="project" bind:value={form.project}>
              {#each db.projects as p (p.key)}<option value={p.key}>{p.key}</option>{/each}
            </select></label
          >
        </div>
        <div class="panel-foot">
          <span class="error" role="alert">{formError}</span>
          <div>
            <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
            <button class="primary" type="submit" disabled={busy === 'create'} aria-busy={busy === 'create'}
              >{#if busy === 'create'}<Spinner />{/if}Create pipeline</button
            >
          </div>
        </div>
      </form>
    {/if}

    <div class="table" aria-busy={loading}>
      <div class="grid" style="--cols: minmax(0,2.4fr) minmax(0,1fr) 90px 120px">
        <div class="tr th"><span>Pipeline</span><span>Project</span><span>Version</span><span></span></div>
        {#if loading}
          <Skeleton rows={4} cols={3} />
        {:else}
        {#each list as p (p.id)}
          <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
            <div class="cell"><button class="link" type="button" onclick={() => (ui.pipeline = p.id)}>{p.name}</button></div>
            <div><span class="pill">{p.project}</span></div>
            <span class="mono dim">v{p.version}</span>
            <RowDelete onconfirm={() => attempt(() => deletePipeline(p.id)).then(reload)} />
          </div>
        {:else}
          <div class="empty"><b>No pipelines yet</b>Create one to get started.</div>
        {/each}
        {/if}
      </div>
    </div>
  </div>
{:else}
  <div class="page editor-page" in:rise aria-busy={!pipe && !pipeError}>
    <header class="head">
      <div>
        <button class="link" type="button" onclick={() => leave() && (ui.pipeline = '')}><ArrowLeft size={14} />Pipelines</button>
        {#if pipe}
        <h1>{pipe.name}</h1>
        <p>
          {pipe.project}, version {version}{readonly ? ' (read-only)' : ''}{ui.dirty ? ', unsaved changes' : ''}{mode === 'plan'
            ? ', preview'
            : ''}
        </p>
        {:else if pipeError}
          <h1>Pipeline {ui.pipeline}</h1>
          <p class="error" role="alert">{pipeError}</p>
        {:else}
          <h1><Skeleton h="22px" w="200px" /></h1>
          <p><Skeleton w="140px" label="" /></p>
        {/if}
      </div>
      <div class="actions">
        {#if pipe}
          <select
            name="version"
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
        <button class="secondary" type="button" disabled={!pipe || ui.dirty} title={ui.dirty ? 'Save first' : undefined} onclick={() => ask('preview')}
          ><Eye size={15} />Preview</button
        >
        <button class="secondary" type="button" disabled={!pipe || ui.dirty} title={ui.dirty ? 'Save first' : undefined} onclick={() => ask('run')}
          ><Play size={15} />Run</button
        >
        <button class="primary" type="button" disabled={readonly || !ui.dirty || busy === 'save'} aria-busy={busy === 'save'} onclick={save}
          >{#if busy === 'save'}<Spinner />{/if}<Save size={15} />Save</button
        >
      </div>
    </header>

    {#if asking}
      <form class="panel" onsubmit={submit} in:pop out:fadeOut>
        <div class="panel-head">
          <b>{asking === 'preview' ? 'Preview' : 'Run'} version {version}</b><small>Empty fields use no value</small>
        </div>
        {#if declared.length}
          <div class="fields">
            {#each declared as d (d.name)}
              <label class="mono">{d.name} <input name={d.name} bind:value={runParams[d.name]} /></label>
            {/each}
          </div>
        {/if}
        <div class="panel-foot">
          <span></span>
          <div>
            <button class="secondary" type="button" onclick={() => (asking = null)}>Cancel</button>
            <button class="primary" type="submit" disabled={busy === 'submit'} aria-busy={busy === 'submit'}
              >{#if busy === 'submit'}<Spinner />{/if}{asking === 'preview' ? 'Show plan' : 'Start run'}</button
            >
          </div>
        </div>
      </form>
    {/if}

    {#if pipe}
      <div class="editor">
        <div class="palette">
          {#each groups as g (g)}
            {@const look = groupLook[g] ?? groupLook.Flow}
            <h2 style:--tone={look.tone}><look.icon size={13} strokeWidth={2} />{g}</h2>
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
    {:else if !pipeError}
      <div class="editor-skel"><Skeleton h="100%" label="" /></div>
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
  .actions button:disabled:not([aria-busy='true']) {
    opacity: 0.5;
  }
  .editor {
    flex: 1;
    min-height: 480px;
    display: grid;
    grid-template-columns: 190px minmax(0, 1fr) 310px;
    border: 1px solid var(--line);
    border-radius: var(--r-card);
    overflow: hidden;
    background: var(--surface);
  }
  .editor-skel {
    flex: 1;
    min-height: 480px;
    display: flex;
    flex-direction: column;
  }
  .editor-skel :global(.skel) {
    flex: 1;
  }
  .palette,
  .editor :global(.params) {
    padding: 18px 14px;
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
    display: flex;
    align-items: center;
    gap: 7px;
    margin: 14px 0 4px;
    padding: 0 10px;
    font-size: 10.5px;
    font-weight: 600;
    letter-spacing: 0.08em;
    text-transform: uppercase;
    color: var(--faint);
  }
  .palette h2 :global(svg) {
    color: var(--tone);
  }
  .palette h2:first-child {
    margin-top: 0;
  }
  .palette .sm {
    height: 32px;
    text-align: left;
    color: var(--soft);
    font-size: 12.5px;
  }
  .palette .sm:hover:not(:disabled) {
    background: var(--hover);
  }
  .palette .sm:disabled {
    color: var(--disabled);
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
