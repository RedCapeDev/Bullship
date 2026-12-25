<script lang="ts">
  import FlaskConical from '@lucide/svelte/icons/flask-conical'
  import Plus from '@lucide/svelte/icons/plus'
  import Search from '@lucide/svelte/icons/search'
  import { onMount, tick, untrack } from 'svelte'
  import { deleteFlag, experiments, getCRSettings, listFlags, putFlag, putState, sparklines, type Env, type Experiment, type FlagDetails, type FlagView, type State } from '../api'
  import { db, errMsg, go, hasStatus, jsonInput, notify, onInProduction, refresh, run, slug, ui, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { flip } from 'svelte/animate'
  import { DUR, fadeIn, fadeOut, ms, pop } from '../motion'
  import RuleEditor from '../pipelines/RuleEditor.svelte'
  import Timeline from '../components/Timeline.svelte'
  import Sparkline from '../components/Sparkline.svelte'
  import CRDialog from '../components/CRDialog.svelte'
  import ReleasePanel from '../components/ReleasePanel.svelte'
  import StateHistory from '../components/StateHistory.svelte'
  import JsonDiff from '../components/JsonDiff.svelte'
  import { stateContent } from '../lib/diff'
  import CodeReferences from '../components/CodeReferences.svelte'
  import FlagFields, { purposes } from '../components/FlagFields.svelte'

  let q = $state('')
  let spark = $state<Record<string, number[]> | null>(null)

  let running = $state.raw<Experiment[]>([])
  const runningOn = (flag: string) => running.filter((e) => e.flag === flag)

  function openExperiment(key: string) {
    go('experiments')
    if (ui.page === 'experiments') ui.experiment = key
  }

  onMount(() => {
    experiments.list().then((list) => (running = list.filter((e) => e.state === 'running')), () => {})
    sparklines(7).then((lines) => (spark = lines), () => {})
  })

  const noDetails: FlagDetails = { description: '', owner: '', purpose: '', remove_by: '' }
  let creating = $state(false)
  let form = $state({ key: '', project: 'default', ...noDetails })
  let formError = $state('')
  let saving = $state(false)
  let pending: { flag: FlagView; env: Env; on: boolean } | null = $state(null)
  let dialog: HTMLDialogElement | undefined = $state()
  let detail = $state<FlagView | null>(null)
  let detailPanel: HTMLElement | undefined = $state()
  let showTimeline = $state(false)
  let showVersions = $state(false)
  let draftSource = $state('')
  let detailEnv = $state('')
  let editing = $state<{ opened: FlagDetails; fields: FlagDetails } | null>(null)
  let detailState = $state<State | null>(null)
  let detailError = $state('')
  let detailStale = $state(false)
  let rulesForm: HTMLFormElement | undefined = $state()
  let checking = $state(false)
  let review = $state<{ flag: FlagView; env: string; draft: State } | null>(null)
  let reviewDialog: HTMLDialogElement | undefined = $state()
  let crIntent: { project: string; env: string; flag: string; payload: State; scheduleFrom?: State } | null = $state(null)

  const visible = $derived(
    db.flags.filter(
      (f) =>
        (ui.project === 'all' || f.project === ui.project) &&
        [f.key, f.description, f.owner].some((text) => text.toLowerCase().includes(q.trim().toLowerCase())),
    ),
  )
  const summary = $derived(
    detail
      ? [detail.owner && `Owner: ${detail.owner}`, detail.purpose && purposes[detail.purpose], detail.remove_by && `Remove by ${detail.remove_by}`].filter(Boolean).join(', ')
      : '',
  )
  const hasProd = $derived(db.envs.some((e) => e.production))
  const prodOn = $derived(db.flags.filter(onInProduction).length)
  const cols = $derived(`minmax(0,2.4fr) minmax(0,1fr) repeat(${Math.max(1, db.envs.length)}, minmax(${db.envs.length > 1 ? '110px' : '130px'},0.8fr)) 90px 120px`)
  // Each environment column needs room; below this width the table scrolls instead of squeezing the flag column.
  const minWidth = $derived(Math.max(810, 610 + db.envs.length * 126))

  $effect(() => {
    if (pending) dialog?.showModal()
    else dialog?.close()
  })

  $effect(() => {
    if (review) reviewDialog?.showModal()
    else reviewDialog?.close()
  })

  function toggleCreate() {
    creating = !creating
    form = { key: '', ...noDetails, project: ui.project === 'all' ? 'default' : ui.project }
    formError = ''
  }

  if (ui.create === 'flag') {
    ui.create = ''
    toggleCreate()
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const key = form.key.replace(/-+$/, '')
    if (!key) return (formError = 'Key is required')
    // PUT is an upsert: without this check it would overwrite the existing flag.
    if (db.flags.some((f) => f.key === key)) return (formError = `"${key}" already exists`)
    saving = true
    creating = !(await run(() => putFlag(key, { ...detailsOf(form), project: form.project }), `${key} created`))
    saving = false
  }

  function detailsOf({ description, owner, purpose, remove_by }: FlagDetails): FlagDetails {
    return { description, owner: owner.trim(), purpose, remove_by }
  }

  async function saveDetails(ev: SubmitEvent) {
    ev.preventDefault()
    if (!detail || !editing) return
    const flag = detail
    const form = editing
    const wanted = Object.entries(detailsOf(form.fields))
    const opened: Record<string, string> = { ...form.opened }
    const changed: Partial<FlagDetails> = Object.fromEntries(wanted.filter(([name, value]) => value !== opened[name]))
    saving = true
    const saved = await run(async () => {
      const current = (await listFlags()).find((f) => f.key === flag.key && f.project === flag.project)
      if (!current) throw new Error(`${flag.key} is no longer in project ${flag.project}`)
      await putFlag(flag.key, { description: current.description, ...changed, project: flag.project, move: false })
      Object.assign(flag, detailsOf(current), changed)
    }, `${flag.key} details saved`)
    saving = false
    if (saved && editing === form) editing = null
  }

  async function remove(flag: FlagView) {
    const deleted = await run(() => deleteFlag(flag.key), `${flag.key} deleted`, 'off')
    if (deleted && ui.flag === flag.key) ui.flag = ''
  }

  function toggle(flag: FlagView, env: Env) {
    const on = !flag.environments[env.key]?.enabled
    if (env.production) pending = { flag, env, on }
    else apply(flag, env, on)
  }

  function openDetail(flag: FlagView) {
    detail = flag
    ui.flag = flag.key
    editing = null
    showTimeline = false
    showVersions = false
    detailEnv = db.envs[0]?.key ?? ''
    selectDetailEnv(detailEnv)
  }

  $effect(() => {
    const key = ui.flag
    const flag = db.loaded ? db.flags.find((f) => f.key === key) : undefined
    untrack(() => {
      if (detail?.key === key) return
      detail = null
      if (!flag) return
      openDetail(flag)
      tick().then(() => detailPanel?.scrollIntoView())
    })
  })

  function selectDetailEnv(env: string) {
    detailEnv = env
    detailError = ''
    detailStale = false
    draftSource = ''
    if (!detail) return
    const state = detail.environments[env]
    detailState = state ? JSON.parse(JSON.stringify(state)) as State : { enabled: false, default: false, rules: [] }
  }

  function loadDraft(state: State, source: string) {
    if (!detail) return
    detailState = { ...(JSON.parse(JSON.stringify(state)) as State), version: detail.environments[detailEnv]?.version ?? 0 }
    detailError = ''
    draftSource = source
  }


  async function reloadDetail() {
    await refresh()
    detail = db.flags.find((f) => f.key === detail?.key) ?? null
    selectDetailEnv(detailEnv)
  }

  async function saveDetail() {
    if (!detail || !detailState || checking || !rulesForm?.reportValidity()) return
    detailError = ''
    detailStale = false
    const flag = detail
    const env = detailEnv
    const stillOpen = () => detail === flag && detailEnv === env
    let needsReview = false
    if (db.envs.find((e) => e.key === env)?.production) {
      checking = true
      try {
        needsReview = !(await getCRSettings(flag.project, env)).enabled
      } catch (e) {
        if (stillOpen()) detailError = errMsg(e)
        else notify(`${flag.key} was not saved in ${env}: ${errMsg(e)}`, 'err')
        return
      } finally {
        checking = false
      }
      if (!stillOpen()) return notify(`${flag.key} was not saved in ${env}`, 'err')
      if (!rulesForm?.reportValidity()) return
    }
    const draft = $state.snapshot(detailState)
    if (needsReview) review = { flag, env, draft }
    else await writeState(flag, env, draft)
  }

  async function scheduleDetail() {
    if (!detail || !detailState || checking || !rulesForm?.reportValidity()) return
    detailError = ''
    detailStale = false
    const flag = detail
    const env = detailEnv
    checking = true
    try {
      const { enabled } = await getCRSettings(flag.project, env)
      if (detail !== flag || detailEnv !== env || !rulesForm?.reportValidity()) return
      if (enabled) detailError = `${env} requires approval. Save the rules to create a change request, and schedule it on the Change requests page after the approval.`
      else crIntent = { project: flag.project, env, flag: flag.key, payload: $state.snapshot(detailState), scheduleFrom: flag.environments[env] }
    } catch (e) {
      if (detail === flag && detailEnv === env) detailError = errMsg(e)
    } finally {
      checking = false
    }
  }

  async function writeState(flag: FlagView, env: string, draft: State) {
    review = null
    const stillOpen = () => detail === flag && detailEnv === env
    try {
      const saved = await putState(env, flag.key, draft)
      flag.environments[env] = saved
      if (stillOpen()) selectDetailEnv(env)
      await refresh()
      notify(`${flag.key} rules saved in ${env}`)
    } catch (e) {
      if (isCRRequired(e)) {
        crIntent = { project: flag.project, env, flag: flag.key, payload: draft }
        return
      }
      if (!stillOpen()) notify(`${flag.key} was not saved in ${env}: ${errMsg(e)}`, 'err')
      else if (hasStatus(e, 412)) detailStale = true
      else detailError = errMsg(e)
    }
  }

  function isCRRequired(error: unknown) {
    return typeof error === 'object' && error !== null && 'status' in error && error.status === 409 &&
      errMsg(error).includes('change request required')
  }

  const turnOffAttempts = 5

  async function apply(flag: FlagView, env: Env, on: boolean) {
    pending = null
    const seen = flag.environments[env.key]?.version
    try {
      for (let attempt = 1; ; attempt++) {
        const current = (await listFlags()).find((f) => f.key === flag.key)?.environments[env.key]
        if (!current) throw new Error(`${flag.key} no longer exists in ${env.name}`)
        if (on && current.version !== seen) return await changedSinceSeen(flag, env)
        const payload = { ...current, enabled: on }
        try {
          flag.environments[env.key] = await putState(env.key, flag.key, payload)
          break
        } catch (e) {
          if (isCRRequired(e)) {
            crIntent = { project: flag.project, env: env.key, flag: flag.key, payload }
            return
          }
          if (!hasStatus(e, 412)) throw e
          if (on) return await changedSinceSeen(flag, env)
          if (attempt === turnOffAttempts) throw e
        }
      }
      notify(`${flag.key} turned ${on ? 'on' : 'off'} in ${env.name}`, on ? 'on' : 'off')
    } catch (e) {
      notify(errMsg(e), 'err')
    }
  }

  async function changedSinceSeen(flag: FlagView, env: Env) {
    await refresh()
    notify(`${flag.key} changed in ${env.name}. Check it, then turn it on again.`, 'err')
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Flags</h1>
      <p>{db.flags.length} flags{hasProd ? `, ${prodOn} on in production` : ''}</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} strokeWidth={2.2} />New flag</button>
  </header>

  {#if creating}
    <form class="panel" onsubmit={create} in:pop out:fadeOut>
      <div class="panel-head"><b>New flag</b><small>Created off in every environment</small></div>
      <div class="fields">
        <label
          >Key
          <input
            class="mono"
            placeholder="checkout-v2"
            {@attach focus}
            value={form.key}
            oninput={(e) => (e.currentTarget.value = form.key = slug(e.currentTarget.value))}
          /></label
        >
        <label
          >Project
          <select bind:value={form.project}>
            {#each db.projects as p (p.key)}<option value={p.key}>{p.key}</option>{/each}
          </select></label
        >
        <FlagFields bind:details={form} />
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Create flag</button>
        </div>

      </div>
    </form>
  {/if}

  <div class="toolbar">
    <div class="search"><Search size={16} /><input placeholder="Search flags" aria-label="Search flags" bind:value={q} /></div>
    <div class="tabs">
      {#each ['all', ...db.projects.map((p) => p.key)] as p (p)}
        <button type="button" aria-pressed={ui.project === p} onclick={() => (ui.project = p)}
          >{p === 'all' ? 'All projects' : p}</button
        >
      {/each}
    </div>
  </div>

  <div class="table" aria-busy={!db.loaded}>
    <div class="grid" style="--cols: {cols}; --min: {minWidth}px">
      <div class="tr th">
        <span>Flag</span><span>Project</span>
        {#each db.envs as e (e.key)}<span>{e.name || e.key}</span>{/each}
        <span>7d</span>
        <span></span>
      </div>
      {#if !db.loaded}
        <Skeleton rows={5} cols={3 + db.envs.length} />
      {:else}
      {#each visible as f (f.key)}
        <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
          <div class="cell">
            <button class="cell flag-detail" type="button" onclick={() => openDetail(f)}><b class="mono">{f.key}</b><small>{f.description || 'No description'}</small></button>
            {#each runningOn(f.key) as x (x.key)}
              <button class="pill experiment" type="button" title="Open experiment {x.name}" onclick={() => openExperiment(x.key)}
                ><FlaskConical size={12} /><span>Experiment running in {db.envs.find((e) => e.key === x.env)?.name || x.env}</span></button
              >
            {/each}
          </div>
          <div><span class="pill">{f.project}</span></div>
          {#each db.envs as e (e.key)}
            {@const on = !!f.environments[e.key]?.enabled}
            <button
              class="switch"
              type="button"
              role="switch"
              aria-checked={on}
              aria-label="{f.key} in {e.name || e.key}"
              onclick={() => toggle(f, e)}><i></i>{on ? 'On' : 'Off'}</button
            >
          {/each}
          <div>{#if spark}<Sparkline values={spark[f.key] ?? []} />{/if}</div>
          <RowDelete onconfirm={() => remove(f)} />
        </div>
      {:else}
        <div class="empty">
          {#if db.flags.length}<b>No flags match</b>Try another search or project.{:else}<b>No flags yet</b>Create one to get started.{/if}
        </div>
      {/each}
      {/if}
    </div>
  </div>

  {#if detail && detailState}
    <section class="panel detail" bind:this={detailPanel}>
      <div class="panel-head">
        <div class="name">
          <b class="mono">{detail.key}</b><small>{detail.description || 'No description'}</small>
          {#if summary}<small>{summary}</small>{/if}
        </div>
        <div class="tools">
          <button class="secondary" type="button" aria-expanded={!!editing} onclick={() => (editing = editing || !detail ? null : { opened: detailsOf(detail), fields: detailsOf(detail) })}>Edit details</button>
          <button class="secondary" type="button" onclick={() => (ui.flag = '')}>Close</button>
        </div>
      </div>
      {#if editing}
        <form class="edit" aria-label="Flag details" onsubmit={saveDetails}>
          <fieldset class="fields" disabled={saving}><FlagFields bind:details={editing.fields} /></fieldset>
          <div class="tools">
            <button class="secondary" type="button" onclick={() => (editing = null)}>Cancel</button>
            <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Save details</button>
          </div>
        </form>
      {/if}
      <div class="tabs">
        {#each db.envs as env (env.key)}
          <button type="button" aria-pressed={detailEnv === env.key} onclick={() => selectDetailEnv(env.key)}>{env.name || env.key}</button>
        {/each}
      </div>
      {#key `${detail.key}/${detailEnv}`}
      <form class="rules" bind:this={rulesForm} onsubmit={(ev) => ev.preventDefault()}>
      <label class="enabled"><input type="checkbox" bind:checked={detailState.enabled} /> Enabled</label>
      <div class="fields"><label>Default JSON<input {@attach jsonInput(detailState.default, (value) => { if (detailState) detailState.default = value })} /></label></div>
      <RuleEditor bind:rules={detailState.rules} segments={db.segments} project={detail.project} />
      </form>
      {/key}
      {#if draftSource}
        <div class="draft" role="status">
          <div class="stale">
            <p>Loaded from {draftSource}. Nothing has changed in {detailEnv} yet. Save the rules to apply this:</p>
            <button class="secondary" type="button" onclick={() => selectDetailEnv(detailEnv)}>Discard</button>
          </div>
          <JsonDiff before={stateContent(detail.environments[detailEnv])} after={stateContent(detailState)} />
        </div>
      {/if}
      {#if detailError}<p class="error" role="alert">{detailError}</p>{/if}
      {#if detailStale}
        <div class="stale" role="alert">
          <p class="error">{detail.key} changed in {detailEnv} after you opened it. Nothing was saved. Load the current state, then make your change again.</p>
          <button class="secondary" type="button" onclick={reloadDetail}>Load current state</button>
        </div>
      {/if}
      <div class="panel-foot">
        <div class="tools">
          <button class="secondary" type="button" aria-expanded={showTimeline} onclick={() => showTimeline = !showTimeline}>
            {showTimeline ? 'Hide timeline' : 'View timeline'}
          </button>
          <button class="secondary" type="button" aria-expanded={showVersions} onclick={() => showVersions = !showVersions}>
            {showVersions ? 'Hide versions' : 'View versions'}
          </button>
          {#if db.envs.length > 1}
            <select
              aria-label="Copy the state from another environment into the editor"
              value=""
              onchange={(e) => {
                const source = e.currentTarget.value
                e.currentTarget.value = ''
                const state = detail?.environments[source]
                if (state) loadDraft(state, source)
              }}
            >
              <option value="" disabled>Copy from…</option>
              {#each db.envs.filter((e) => e.key !== detailEnv) as env (env.key)}<option value={env.key}>{env.name || env.key}</option>{/each}
            </select>
          {/if}
        </div>
        <div class="tools">
          <button class="secondary" type="button" disabled={checking} onclick={scheduleDetail}>Schedule</button>
          <button class="primary" type="button" disabled={checking} aria-busy={checking} onclick={saveDetail}>{#if checking}<Spinner />{/if}Save rules</button>
        </div>
      </div>
      {#if showVersions}
        <StateHistory env={detailEnv} flag={detail.key} current={detail.environments[detailEnv]?.version ?? 0} onload={loadDraft} />
      {/if}
      {#key `${detail.key}/${detailEnv}`}
        <ReleasePanel env={detailEnv} flag={detail.key} onchange={reloadDetail} />
      {/key}
      <CodeReferences flag={detail.key} />
      {#if showTimeline && detail}<Timeline flag={detail.key} />{/if}
    </section>
  {:else if ui.flag && db.loaded && !db.failed}
    <p class="error" role="alert">Flag {ui.flag} was not found. It may be deleted or in a project you cannot see.</p>
  {/if}
</div>

<dialog bind:this={dialog} onclose={() => (pending = null)}>
  {#if pending}
    {@const name = pending.env.name || pending.env.key}
    <b>Turn {pending.on ? 'on' : 'off'} {pending.flag.key} in {name}?</b>
    <p>Changes to {name} apply immediately unless approval is required.</p>
    <div>
      <button class="secondary" type="button" onclick={() => (pending = null)}>Cancel</button>
      <button class="primary" type="button" onclick={() => pending && apply(pending.flag, pending.env, pending.on)}
        >{pending.on ? 'Turn on' : 'Turn off'}</button
      >
    </div>
  {/if}
</dialog>

<dialog class="review" bind:this={reviewDialog} aria-labelledby="review-title" onclose={() => (review = null)}>
  {#if review}
    {@const { flag, env, draft } = review}
    <b id="review-title">Save {flag.key} in {env}?</b>
    <p>This applies at once in a production environment.</p>
    <section><JsonDiff before={stateContent(flag.environments[env])} after={stateContent(draft)} /></section>
    <footer>
      <button class="secondary" type="button" onclick={() => (review = null)}>Cancel</button>
      <button class="primary" type="button" onclick={() => writeState(flag, env, draft)}>Save in {env}</button>
    </footer>
  {/if}
</dialog>

{#if crIntent}
  <CRDialog
    project={crIntent.project}
    env={crIntent.env}
    flag={crIntent.flag}
    payload={crIntent.payload}
    scheduleFrom={crIntent.scheduleFrom}
    onclose={() => (crIntent = null)}
  />
{/if}

<style>
  .stale { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
  .stale p { margin: 0; }
  .name { display: grid; gap: 4px; }
  .name b { overflow-wrap: anywhere; text-transform: none; letter-spacing: 0; }
  .detail .tabs { align-self: flex-start; }
  .rules { display: contents; }
  .edit { display: grid; gap: 14px; }
  .edit fieldset { min-width: 0; margin: 0; padding: 0; border: 0; }
  .edit .tools { justify-content: flex-end; }
  .enabled { align-self: flex-start; display: flex; align-items: center; gap: 8px; }
  .enabled input { accent-color: var(--accent); }
  .draft { display: grid; gap: 10px; padding: 14px; border: 1px solid var(--steel-line); border-radius: 14px; font-size: 13px; }
  .tools { display: flex; flex-wrap: wrap; gap: 8px; }
  .experiment { align-self: flex-start; max-width: 100%; margin-top: 3px; border: 1px solid var(--steel-line); background: var(--steel-wash); }
  .experiment span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .experiment:hover { border-color: var(--steel); color: var(--strong); }
</style>
