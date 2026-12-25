<script lang="ts">
  import { onMount, untrack } from 'svelte'
  import {
    crAction,
    getCRSettings,
    listCRs,
    listEnvs,
    listFlags,
    listProjects,
    listUsers,
    me,
    putCRSettings,
    type ChangeRequest,
    type Change,
    type CRSettings,
    type Env,
    type Project,
    type User,
  } from '../api'
  import { db, errMsg, notify, ui } from '../store.svelte'
  import Spinner from '../Spinner.svelte'
  import JsonDiff from '../components/JsonDiff.svelte'
  import { stateContent } from '../lib/diff'
  import { localInput } from '../lib/time'

  type SettingRow = CRSettings & { error: string; saving: boolean; loaded: boolean }

  let projects = $state<Project[]>([])
  let envs = $state<Env[]>([])
  let users = $state<User[]>([])
  let requests = $state<ChangeRequest[]>([])
  let settings = $state<Record<string, SettingRow>>({})
  let stateFilter = $state('')
  const selectedID = $derived(Number(ui.cr))
  let currentUserID = $state(0)
  let loading = $state(true)
  let error = $state('')
  let actionError = $state('')
  let actionPending = $state(false)
  let scheduleAt = $state('')

  const settingKey = (project: string, env: string) => `${project}/${env}`
  const selected = $derived(requests.find((cr) => cr.id === selectedID) ?? null)
  const terminal = (state: ChangeRequest['state']) =>
    ['applied', 'rejected', 'cancelled', 'conflict', 'failed'].includes(state)
  const clearedState = { enabled: false, default: false, rules: [] }
  const targetState = (change: Change) => (change.op === 'clear_state' ? clearedState : change.payload)
  const liveState = (cr: ChangeRequest, change: Change) =>
    db.flags.find((flag) => flag.key === change.flag && flag.project === cr.project)?.environments[cr.env]
  const isForbidden = (e: unknown) =>
    typeof e === 'object' && e !== null && 'status' in e && e.status === 403

  onMount(() => {
    scheduleAt = localInput(new Date(Date.now() + 60_000))
    void load()
  })

  $effect(() => {
    ui.cr
    untrack(() => {
      actionError = ''
      if (ui.cr && !selected && !loading) void load()
    })
  })

  async function load() {
    loading = true
    error = ''
    try {
      const [nextProjects, nextEnvs, nextRequests, nextUsers, current, nextFlags] = await Promise.all([
        listProjects(),
        listEnvs(),
        listCRs({ state: stateFilter }),
        listUsers().catch((e) => {
          if (isForbidden(e)) return [] as User[]
          throw e
        }),
        me(),
        listFlags(),
      ])
      projects = nextProjects
      envs = nextEnvs
      requests = nextRequests
      users = nextUsers
      db.projects = nextProjects
      db.envs = nextEnvs
      db.flags = nextFlags
      const id = Number(current.id)
      currentUserID = Number.isSafeInteger(id) ? id : 0
      const rows = await Promise.all(
        projects.flatMap((project) =>
          envs.map(async (env) => {
            const key = settingKey(project.key, env.key)
            try {
              const setting = await getCRSettings(project.key, env.key)
              return [key, { ...setting, error: '', saving: false, loaded: true }] as const
            } catch (e) {
              return [
                key,
                {
                  project: project.key,
                  env: env.key,
                  enabled: false,
                  required_approvals: 1,
                  error: errMsg(e),
                  saving: false,
                  loaded: false,
                },
              ] as const
            }
          }),
        ),
      )
      settings = Object.fromEntries(rows)
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  function setSetting(key: string, patch: Partial<CRSettings>) {
    const row = settings[key]
    if (row) settings[key] = { ...row, ...patch, error: '' }
  }

  async function saveSetting(key: string) {
    const row = settings[key]
    if (!row) return
    settings[key] = { ...row, saving: true, error: '' }
    try {
      const saved = await putCRSettings(row)
      settings[key] = { ...saved, error: '', saving: false, loaded: true }
      notify(`Approval policy saved for ${row.project} / ${row.env}`)
    } catch (e) {
      settings[key] = { ...row, saving: false, error: errMsg(e) }
    }
  }

  function authorName(id: number) {
    return id === 0 ? 'API / service account' : users.find((user) => user.id === id)?.name || `User #${id}`
  }

  function isAuthor(cr: ChangeRequest) {
    return currentUserID > 0 ? cr.author_id === currentUserID : cr.author_id === 0
  }

  function alreadyApproved(cr: ChangeRequest) {
    return currentUserID > 0 && cr.approvals.some((approval) => approval.user_id === currentUserID)
  }

  async function act(action: string) {
    if (!selected) return
    actionPending = true
    actionError = ''
    try {
      const body =
        action === 'schedule'
          ? { scheduled_at: new Date(scheduleAt).toISOString() }
          : action === 'approve'
            ? { revision: selected.revision }
            : undefined
      await crAction(selected.id, action, body)
      notify(`Change request #${selected.id} updated`)
      await load()
    } catch (e) {
      actionError = errMsg(e)
      await load()
    } finally {
      actionPending = false
    }
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Change requests</h1>
      <p>Review, apply and schedule flag changes</p>
    </div>
    <button class="secondary" type="button" onclick={() => load()} disabled={loading} aria-busy={loading}>
      {#if loading}<Spinner />{/if}Refresh
    </button>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  <section class="panel" aria-labelledby="protected-heading" aria-busy={loading}>
    <div class="panel-head">
      <b id="protected-heading">Protected environments</b>
      <small>Changes require the configured number of distinct approvals</small>
    </div>
    {#if !loading && projects.length && envs.length}
      <div class="settings-grid">
        <div class="settings-head"><span>Project</span><span>Environment</span><span>Approval policy</span><span></span></div>
        {#each projects as project (project.key)}
          {#each envs as env (env.key)}
            {@const key = settingKey(project.key, env.key)}
            {@const row = settings[key]}
            {#if row}
              <div class="settings-row">
                <span class="mono">{project.key}</span>
                <span>{env.name || env.key}</span>
                <div class="policy">
                  {#if row.loaded}
                    <label><input type="checkbox" checked={row.enabled} onchange={(event) => setSetting(key, { enabled: event.currentTarget.checked })} />Require change approval</label>
                    <label>Approvals
                      <input
                        type="number"
                        min="1"
                        max="100"
                        aria-label="Required approvals for {project.key} / {env.key}"
                        value={row.required_approvals}
                        onchange={(event) => setSetting(key, { required_approvals: Math.max(1, Number(event.currentTarget.value) || 1) })}
                      />
                    </label>
                  {:else}
                    <span class="error" role="alert">{row.error}</span>
                  {/if}
                </div>
                <button class="sm quiet" type="button" disabled={!row.loaded || row.saving} aria-busy={row.saving} onclick={() => saveSetting(key)}>
                  {#if row.saving}<Spinner />{/if}Save
                </button>
                {#if row.loaded && row.error}<span class="error settings-error" role="alert">{row.error}</span>{/if}
              </div>
            {/if}
          {/each}
        {/each}
      </div>
    {:else if !loading}
      <p class="empty">No projects or environments are available.</p>
    {:else}
      <p class="dim" aria-live="polite">Loading approval policies…</p>
    {/if}
  </section>

  <section class="panel requests" aria-labelledby="requests-heading" aria-busy={loading}>
    <div class="panel-head">
      <b id="requests-heading">Requests</b>
      <label class="filter">Filter by state
        <select bind:value={stateFilter} onchange={() => load()}>
          <option value="">All states</option>
          <option value="draft">Draft</option>
          <option value="in_review">In review</option>
          <option value="approved">Approved</option>
          <option value="scheduled">Scheduled</option>
          <option value="applied">Applied</option>
          <option value="rejected">Rejected</option>
          <option value="cancelled">Cancelled</option>
          <option value="conflict">Conflict</option>
          <option value="failed">Failed</option>
        </select>
      </label>
    </div>
    {#if !loading}
      <div class="request-layout">
        <div class="request-table-wrap">
          <table>
            <thead>
              <tr><th scope="col">Request</th><th scope="col">Project / env</th><th scope="col">State</th><th scope="col">Author</th><th scope="col">Approvals</th></tr>
            </thead>
            <tbody>
              {#each requests as cr (cr.id)}
                {@const policy = settings[settingKey(cr.project, cr.env)]}
                <tr class:selected-row={selectedID === cr.id}>
                  <td><button class="request-link" type="button" aria-current={selectedID === cr.id ? 'true' : undefined} onclick={() => (ui.cr = String(cr.id))}>{cr.title}<small>#{cr.id}</small></button></td>
                  <td>{cr.project} / {cr.env}</td>
                  <td><span class="state-badge {cr.state}">{cr.state.replace('_', ' ')}</span></td>
                  <td>{authorName(cr.author_id)}</td>
                  <td>{cr.scheduled_at && !cr.approvals.length && !policy?.enabled ? 'Not required' : `${cr.approvals.length} / ${policy?.required_approvals ?? 1}`}</td>
                </tr>
              {:else}
                <tr><td class="empty-cell" colspan="5">No change requests match this filter.</td></tr>
              {/each}
            </tbody>
          </table>
        </div>

        {#if selected}
          <section class="detail" aria-labelledby="detail-heading">
            <div class="detail-head">
              <div><h2 id="detail-heading">{selected.title}</h2><p>#{selected.id} · {selected.project} / {selected.env}</p></div>
              <span class="state-badge {selected.state}">{selected.state.replace('_', ' ')}</span>
            </div>
            <p class="dim">Created by {authorName(selected.author_id)} · {new Date(selected.created_at).toLocaleString()}</p>
            {#if selected.scheduled_at}<p class="dim">Scheduled for {new Date(selected.scheduled_at).toLocaleString()}</p>{/if}
            {#if selected.state === 'scheduled' && !selected.approvals.length && settings[settingKey(selected.project, selected.env)]?.enabled}
              <p class="error" role="alert">{selected.env} requires approval now, so this request will fail at its time. Cancel it and create a request that can be approved.</p>
            {/if}
            <h3>{terminal(selected.state) ? 'Requested state' : 'Changes to the live state'}</h3>
            {#each selected.changes as change (change.flag)}
              {@const live = liveState(selected, change)}
              <article class="change">
                <div><b class="mono">{change.flag}</b><span class="pill">{change.op.replace('_', ' ')}</span></div>
                {#if terminal(selected.state) || !live}
                  {#if !terminal(selected.state)}
                    <p class="error" role="alert">{change.flag} is no longer in {selected.project}. This request cannot be applied.</p>
                  {/if}
                  {#if change.payload}<pre>{JSON.stringify(change.payload, null, 2)}</pre>{/if}
                {:else}
                  {#if live.version !== change.base_version}
                    <p class="error" role="alert">{change.flag} changed after this request was written (version {change.base_version}, now {live.version}). Applying the request will end in a conflict.</p>
                  {/if}
                  <JsonDiff before={stateContent(live)} after={stateContent(targetState(change))} />
                {/if}
              </article>
            {/each}
            {#if selected.error}<p class="error" role="alert">{selected.error}</p>{/if}
            {#if actionError}<p class="error" role="alert">{actionError}</p>{/if}
            <div class="actions">
              {#if selected.state === 'draft' && isAuthor(selected)}
                <button class="primary" type="button" onclick={() => act('submit')} disabled={actionPending} aria-busy={actionPending}>Submit</button>
              {/if}
              {#if selected.state === 'in_review' && !isAuthor(selected) && currentUserID > 0 && !alreadyApproved(selected)}
                <button class="primary" type="button" onclick={() => act('approve')} disabled={actionPending} aria-busy={actionPending}>Approve</button>
                <button class="secondary" type="button" onclick={() => act('reject')} disabled={actionPending}>Reject</button>
              {/if}
              {#if selected.state === 'approved'}
                <button class="primary" type="button" onclick={() => act('apply')} disabled={actionPending} aria-busy={actionPending}>Apply</button>
                <label class="schedule-label">Schedule at
                  <input type="datetime-local" bind:value={scheduleAt} />
                </label>
                <button class="secondary" type="button" onclick={() => act('schedule')} disabled={actionPending || !scheduleAt}>Schedule</button>
              {/if}
              {#if !terminal(selected.state)}
                <button class="secondary" type="button" onclick={() => act('cancel')} disabled={actionPending}>Cancel request</button>
              {/if}
            </div>
          </section>
        {:else if ui.cr && !error}
          <div class="empty detail-empty" role="alert"><b>Change request {ui.cr} is not in this list</b>It may not match the filter, or be in a project you cannot see.</div>
        {:else}
          <div class="empty detail-empty"><b>Select a request</b>Choose a row to inspect its changes and available actions.</div>
        {/if}
      </div>
    {/if}
  </section>
</div>

<style>
  .settings-grid { display: flex; flex-direction: column; }
  .settings-head, .settings-row {
    display: grid; grid-template-columns: minmax(100px, .7fr) minmax(110px, .8fr) minmax(260px, 2fr) 70px;
    align-items: center; gap: 14px; padding: 12px 10px; border-bottom: 1px solid var(--line-soft);
  }
  .settings-head { color: var(--faint); font-size: 11px; font-weight: 600; letter-spacing: .07em; text-transform: uppercase; }
  .settings-row:last-child { border-bottom: 0; }
  .policy { display: flex; align-items: center; gap: 18px; flex-wrap: wrap; }
  .policy label, .schedule-label { display: inline-flex; align-items: center; gap: 8px; color: var(--soft); font-size: 12.5px; }
  .policy input[type='number'] { width: 72px; height: 34px; padding: 0 8px; border-radius: 9px; border: 1px solid var(--input-line); background: var(--field); color: var(--text); }
  .settings-error { grid-column: 3 / -1; }
  .requests { min-width: 0; }
  .filter { display: flex; align-items: center; gap: 8px; color: var(--label); font-size: 12px; }
  .filter select { min-width: 150px; }
  .request-layout { display: grid; grid-template-columns: minmax(0, 1fr) minmax(290px, .9fr); gap: 18px; align-items: start; }
  .request-table-wrap { min-width: 0; overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; text-align: left; font-size: 12px; }
  th { padding: 12px 9px; color: var(--faint); font-size: 10px; font-weight: 600; letter-spacing: .06em; text-transform: uppercase; white-space: nowrap; }
  td { padding: 12px 9px; color: var(--soft); border-top: 1px solid var(--line-soft); }
  tr.selected-row { background: var(--row-hover); }
  .request-link { display: flex; flex-direction: column; align-items: flex-start; gap: 3px; border: 0; padding: 0; background: none; color: var(--strong); text-align: left; font-size: 12px; font-weight: 600; }
  .request-link:hover { color: var(--link); }
  .request-link small { color: var(--muted); font: 10px var(--mono); }
  .state-badge { display: inline-flex; padding: 4px 8px; border-radius: 999px; background: var(--chip); color: var(--chip-text); font-size: 10.5px; text-transform: capitalize; white-space: nowrap; }
  .state-badge.approved, .state-badge.applied { background: var(--steel-wash); color: var(--sky); }
  .state-badge.in_review, .state-badge.scheduled { background: var(--accent-wash); color: var(--accent-hover); }
  .state-badge.conflict, .state-badge.failed, .state-badge.rejected { background: var(--danger-wash); color: var(--danger-text-soft); }
  .detail { min-width: 0; padding: 18px; border: 1px solid var(--line); border-radius: 18px; background: var(--field); }
  .detail-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; }
  .detail-head h2 { margin: 0; color: var(--strong); font-size: 16px; }
  .detail-head p { margin: 4px 0 0; color: var(--muted); font: 11px var(--mono); }
  .detail h3 { margin: 18px 0 10px; color: var(--label); font-size: 11px; text-transform: uppercase; letter-spacing: .07em; }
  .change { padding: 10px 0; border-top: 1px solid var(--line-soft); }
  .change > div { display: flex; align-items: center; gap: 8px; }
  pre { margin: 8px 0 0; padding: 10px; overflow-x: auto; border-radius: 10px; background: var(--surface); color: var(--soft); font: 11px/1.5 var(--mono); }
  .actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 18px; }
  .schedule-label { flex-wrap: wrap; }
  .schedule-label input { height: 36px; max-width: 190px; padding: 0 8px; border-radius: 9px; border: 1px solid var(--input-line); background: var(--surface); color: var(--text); }
  .detail-empty { min-height: 200px; border: 1px dashed var(--line-strong); border-radius: 18px; }
  .empty-cell { text-align: center; padding: 34px 12px; color: var(--muted); }
  @media (max-width: 960px) { .request-layout { grid-template-columns: 1fr; } }
  @media (max-width: 720px) {
    .settings-head { display: none; }
    .settings-row { grid-template-columns: 1fr auto; gap: 8px; }
    .policy { grid-column: 1 / -1; }
    .settings-error { grid-column: 1 / -1; }
  }
</style>
