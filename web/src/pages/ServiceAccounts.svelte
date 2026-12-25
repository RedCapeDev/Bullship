<script lang="ts">
  import { onMount } from 'svelte'
  import Check from '@lucide/svelte/icons/check'
  import Copy from '@lucide/svelte/icons/copy'
  import Plus from '@lucide/svelte/icons/plus'
  import {
    createServiceAccount,
    createServiceAccountKey,
    deleteServiceAccount,
    getAccess,
    getRoles,
    listServiceAccounts,
    putAccess,
    revokeKey,
    updateServiceAccount,
    type Assignment,
    type Role,
    type ServiceAccount,
  } from '../api'
  import { db, errMsg, focus, notify, refresh } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'

  let accounts = $state<ServiceAccount[]>([])
  let roles = $state<Role[]>([])
  let loaded = $state(false)
  let error = $state('')

  let creating = $state(false)
  let createForm = $state({ name: '', root_role: 'viewer' })
  let createError = $state('')

  let openId = $state(0)
  let editForm = $state({ name: '', root_role: '' })
  let keyName = $state('')
  let access = $state<Assignment[] | null>(null)
  let accessForm = $state({ project: '', role: '' })
  let panelError = $state('')
  let busy = $state('')

  let secret = $state<{ name: string; token: string } | null>(null)
  let copied = $state(false)

  const account = $derived(accounts.find((a) => a.id === openId))
  const rootRoles = $derived(roles.filter((r) => r.type === 'root'))
  const projectRoles = $derived(roles.filter((r) => r.type === 'project'))
  const keysOf = (id: number) => db.keys.filter((k) => k.service_account_id === id)
  const date = (at: string) => new Date(at).toLocaleDateString()

  onMount(() => void load())

  async function load() {
    try {
      ;[accounts, roles] = await Promise.all([listServiceAccounts(), getRoles()])
      error = ''
    } catch (e) {
      error = errMsg(e)
    } finally {
      loaded = true
    }
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const name = createForm.name.trim()
    if (!name) return (createError = 'Name is required')
    createError = ''
    busy = 'create'
    try {
      const made = await createServiceAccount({ name, root_role: createForm.root_role })
      notify(`${name} created`)
      creating = false
      createForm = { name: '', root_role: 'viewer' }
      await load()
      void manage(made)
    } catch (e) {
      createError = errMsg(e)
    } finally {
      busy = ''
    }
  }

  async function manage(target: ServiceAccount) {
    openId = target.id
    editForm = { name: target.name, root_role: target.root_role }
    keyName = ''
    accessForm = { project: '', role: '' }
    panelError = ''
    access = null
    await loadAccess(target.id)
  }

  const isOf = (id: number) => (a: Assignment) => a.principal_type === 'service_account' && a.principal_id === String(id)

  async function loadAccess(id: number) {
    try {
      const all = await Promise.all(db.projects.map((p) => getAccess(p.key)))
      if (openId === id) access = all.flat().filter(isOf(id))
    } catch (e) {
      if (openId === id) panelError = errMsg(e)
    }
  }

  async function change(what: string, action: () => Promise<unknown>, done: string) {
    panelError = ''
    busy = what
    try {
      await action()
      notify(done)
    } catch (e) {
      panelError = errMsg(e)
    } finally {
      busy = ''
    }
  }

  function save(ev: SubmitEvent) {
    ev.preventDefault()
    const id = openId
    const name = editForm.name.trim()
    if (!name) return (panelError = 'Name is required')
    void change('save', async () => {
      await updateServiceAccount(id, { name, root_role: editForm.root_role })
      await load()
    }, `${name} saved`)
  }

  function issueKey(ev: SubmitEvent) {
    ev.preventDefault()
    const id = openId
    const name = keyName.trim()
    if (!name) return (panelError = 'Key name is required')
    void change('key', async () => {
      const { token } = await createServiceAccountKey(id, name)
      secret = { name, token }
      copied = false
      keyName = ''
      await refresh()
    }, `Key ${name} created`)
  }

  function revoke(id: string, name: string) {
    return change('revoke', async () => {
      await revokeKey(id)
      await refresh()
    }, `Key ${name} revoked`)
  }

  function addAccess(ev: SubmitEvent) {
    ev.preventDefault()
    const id = openId
    const { project, role } = accessForm
    if (!project || !role) return (panelError = 'Select a project and a role')
    if (access?.some((a) => a.project === project && a.role === role)) return (panelError = 'The account already has this role')
    void change('access', async () => {
      const current = await getAccess(project)
      await putAccess(project, [...current, { project, principal_type: 'service_account', principal_id: String(id), role }])
      accessForm = { project: '', role: '' }
      await loadAccess(id)
    }, `Access to ${project} added`)
  }

  function removeAccess({ project, role }: Assignment) {
    const id = openId
    return change('access', async () => {
      const current = await getAccess(project)
      await putAccess(project, current.filter((a) => !(isOf(id)(a) && a.role === role)))
      await loadAccess(id)
    }, `Access to ${project} removed`)
  }

  async function remove(target: ServiceAccount) {
    try {
      await deleteServiceAccount(target.id)
      notify(`${target.name} deleted`, 'off')
      if (openId === target.id) openId = 0
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await Promise.all([load(), refresh()])
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(secret?.token ?? '')
      copied = true
    } catch {
      notify('Copy failed. Select the key and copy it by hand.', 'err')
    }
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Service accounts</h1>
      <p>Identities for automation, MCP clients and signal actions</p>
    </div>
    <button class="primary new" type="button" onclick={() => { creating = !creating; createError = '' }}><Plus size={16} strokeWidth={2.2} />New service account</button>
  </header>

  {#if error}
    <p class="error" role="alert">{error} <button class="secondary" type="button" onclick={load}>Try again</button></p>
  {/if}

  {#if secret}
    <div class="secret" role="status">
      <p><b>Key {secret.name} created</b><small>Copy it now. It won't be shown again.</small></p>
      <div>
        <code>{secret.token}</code>
        <button class="primary" type="button" onclick={copy}>{#if copied}<Check size={15} />{:else}<Copy size={15} />{/if}{copied ? 'Copied' : 'Copy'}</button>
        <button class="secondary" type="button" onclick={() => (secret = null)}>Done</button>
      </div>
    </div>
  {/if}

  {#if creating}
    <form class="panel" onsubmit={create}>
      <div class="panel-head"><b>New service account</b><small>The root role applies to every open project</small></div>
      <div class="fields">
        <label>Name<input placeholder="alert-bot" maxlength="64" {@attach focus} bind:value={createForm.name} /></label>
        <label>Root role{@render roleSelect(createForm)}</label>
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{createError}</span>
        <div>
          <button class="secondary" type="button" onclick={() => (creating = false)}>Cancel</button>
          <button class="primary" type="submit" disabled={!!busy} aria-busy={busy === 'create'}>{#if busy === 'create'}<Spinner />{/if}Create</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={!loaded}>
    <div class="grid" style="--cols: minmax(0,1.6fr) 150px 90px 200px; --min: 620px">
      <div class="tr th"><span>Name</span><span>Root role</span><span>Keys</span><span></span></div>
      {#if !loaded}
        <Skeleton rows={3} cols={3} />
      {:else}
        {#each accounts as a (a.id)}
          <div class="tr">
            <div class="cell"><b>{a.name}</b><small>Created {date(a.created_at)}</small></div>
            <div><span class="pill">{a.root_role}</span></div>
            <span class="dim">{db.keysReadable ? keysOf(a.id).length : 'Hidden'}</span>
            <div class="row-end">
              <button class="sm" type="button" aria-label="Manage {a.name}" aria-expanded={openId === a.id} onclick={() => (openId === a.id ? (openId = 0) : manage(a))}>Manage</button>
              <RowDelete onconfirm={() => remove(a)} />
            </div>
          </div>
        {:else}
          {#if !error}<div class="empty"><b>No service accounts yet</b>Create one to give a program its own role and keys.</div>{/if}
        {/each}
      {/if}
    </div>
  </div>

  {#if account}
    <section class="panel" aria-labelledby="account-title">
      <div class="panel-head">
        <b id="account-title">{account.name}</b>
        <button class="sm" type="button" onclick={() => (openId = 0)}>Close</button>
      </div>
      <span class="error" role="alert">{panelError}</span>

      <form class="fields" onsubmit={save}>
        <label>Name<input maxlength="64" bind:value={editForm.name} /></label>
        <label>Root role{@render roleSelect(editForm)}</label>
        <button class="primary end" type="submit" disabled={!!busy} aria-busy={busy === 'save'}>{#if busy === 'save'}<Spinner />{/if}Save</button>
      </form>

      <div class="panel-head"><b>Keys</b><small>A key has the rights of the account</small></div>
      {#if db.keysReadable}
        <ul>
          {#each keysOf(account.id) as k (k.id)}
            <li>
              <div class="cell"><b>{k.name}</b><small><span class="mono">{k.prefix}</span>, created {date(k.created_at)}, {k.last_used_at ? `last used ${date(k.last_used_at)}` : 'never used'}</small></div>
              <RowDelete label="Revoke" onconfirm={() => revoke(k.id, k.name)} />
            </li>
          {:else}
            <li class="dim">No active keys</li>
          {/each}
        </ul>
      {:else}
        <p class="dim">You need the permission apikey.manage to see and revoke keys.</p>
      {/if}
      <form class="fields" onsubmit={issueKey}>
        <label>Key name<input placeholder="alert-bot-2026" maxlength="100" bind:value={keyName} /></label>
        <button class="secondary end" type="submit" disabled={!!busy} aria-busy={busy === 'key'}>{#if busy === 'key'}<Spinner />{/if}Create key</button>
      </form>

      <div class="panel-head"><b>Project access</b><small>Project roles add rights in one project</small></div>
      {#if access}
        <ul>
          {#each access as a (`${a.project}/${a.role}`)}
            <li>
              <div class="cell"><b class="mono">{a.project}</b><small>{projectRoles.find((r) => r.key === a.role)?.name ?? a.role}</small></div>
              <RowDelete label="Remove" onconfirm={() => removeAccess(a)} />
            </li>
          {:else}
            <li class="dim">No project roles</li>
          {/each}
        </ul>
        {#if projectRoles.length}
          <form class="fields" onsubmit={addAccess}>
            <label>Project
              <select bind:value={accessForm.project}>
                <option value="">Select a project</option>
                {#each db.projects as p (p.key)}<option value={p.key}>{p.name || p.key}</option>{/each}
              </select>
            </label>
            <label>Project role
              <select bind:value={accessForm.role}>
                <option value="">Select a role</option>
                {#each projectRoles as r (r.key)}<option value={r.key}>{r.name}</option>{/each}
              </select>
            </label>
            <button class="secondary end" type="submit" disabled={!!busy} aria-busy={busy === 'access'}>{#if busy === 'access'}<Spinner />{/if}Add access</button>
          </form>
        {:else}
          <p class="dim">There are no project roles yet. Create one under Roles &amp; groups.</p>
        {/if}
      {:else if !panelError}
        <Spinner />
      {/if}
    </section>
  {/if}
</div>

{#snippet roleSelect(form: { root_role: string })}
  <select bind:value={form.root_role}>
    {#each rootRoles as r (r.key)}<option value={r.key}>{r.name}</option>{/each}
  </select>
{/snippet}

<style>
  .end { align-self: end; justify-self: start; }
  ul { list-style: none; margin: 0; padding: 0; }
  li { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 0; border-top: 1px solid var(--line-soft); }
</style>
