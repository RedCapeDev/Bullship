<script lang="ts">
  import { onMount } from 'svelte'
  import Plus from '@lucide/svelte/icons/plus'
  import { createUser, deleteUser, getRoles, listUsers, updateUser, type Role, type User } from '../api'
  import { errMsg, focus, notify } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'

  const empty = { email: '', name: '', password: '', root_role: 'viewer' }

  let users = $state<User[]>([])
  let roles = $state<Role[]>([])
  let loaded = $state(false)
  let error = $state('')

  let creating = $state(false)
  let createForm = $state({ ...empty })
  let createError = $state('')

  let openId = $state(0)
  let editForm = $state({ name: '', root_role: '' })
  let password = $state('')
  let panelError = $state('')
  let busy = $state('')

  const user = $derived(users.find((u) => u.id === openId))
  const rootRoles = $derived(roles.filter((r) => r.type === 'root'))

  onMount(() => void load())

  async function load() {
    try {
      ;[users, roles] = await Promise.all([listUsers(), getRoles()])
      error = ''
    } catch (e) {
      error = errMsg(e)
    } finally {
      loaded = true
    }
  }

  function closeCreate() {
    creating = false
    createForm = { ...empty }
    createError = ''
  }

  function closePanel() {
    openId = 0
    password = ''
    panelError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    createError = ''
    busy = 'create'
    try {
      const made = await createUser({ ...createForm, name: createForm.name.trim() })
      notify(`${made.email} created`)
      closeCreate()
      await load()
    } catch (e) {
      createError = errMsg(e)
    } finally {
      busy = ''
    }
  }

  function manage(target: User) {
    openId = target.id
    editForm = { name: target.name, root_role: target.root_role }
    password = ''
    panelError = ''
  }

  async function change(what: string, body: Parameters<typeof updateUser>[1], done: string) {
    panelError = ''
    busy = what
    try {
      await updateUser(openId, body)
      notify(done)
      await load()
      return true
    } catch (e) {
      panelError = errMsg(e)
      return false
    } finally {
      busy = ''
    }
  }

  function save(ev: SubmitEvent, target: User) {
    ev.preventDefault()
    void change('save', { name: editForm.name.trim(), root_role: editForm.root_role }, `${target.email} saved`)
  }

  async function savePassword(ev: SubmitEvent, target: User) {
    ev.preventDefault()
    if (await change('password', { password }, `Password of ${target.email} changed`)) password = ''
  }

  function toggle(target: User) {
    void change('toggle', { disabled: !target.disabled }, `${target.email} ${target.disabled ? 'enabled' : 'disabled'}`)
  }

  async function remove(target: User) {
    try {
      await deleteUser(target.id)
      notify(`${target.email} deleted`, 'off')
      if (openId === target.id) closePanel()
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await load()
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Users</h1>
      <p>People who sign in with a password or SSO</p>
    </div>
    <button class="primary new" type="button" disabled={busy === 'create'} onclick={() => creating ? closeCreate() : (creating = true)}><Plus size={16} strokeWidth={2.2} />New user</button>
  </header>

  {#if error}
    <p class="error" role="alert">{error} <button class="secondary" type="button" onclick={load}>Try again</button></p>
  {/if}

  {#if creating}
    <form class="panel" onsubmit={create}>
      <div class="panel-head"><b>New user</b><small>Without a password the user can sign in only with SSO</small></div>
      <div class="fields">
        <label>Email<input type="email" required {@attach focus} bind:value={createForm.email} /></label>
        <label>Name<input bind:value={createForm.name} /></label>
        <label>Password<input type="password" autocomplete="new-password" minlength="8" bind:value={createForm.password} /></label>
        <label>Root role{@render roleSelect(createForm)}</label>
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{createError}</span>
        <div>
          <button class="secondary" type="button" disabled={busy === 'create'} onclick={closeCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={!!busy} aria-busy={busy === 'create'}>{#if busy === 'create'}<Spinner />{/if}Create</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={!loaded}>
    <div class="grid" style="--cols: minmax(0,1.6fr) 150px 90px 200px; --min: 620px">
      <div class="tr th"><span>User</span><span>Root role</span><span>Status</span><span></span></div>
      {#if !loaded}
        <Skeleton rows={3} cols={3} />
      {:else}
        {#each users as u (u.id)}
          <div class="tr">
            <div class="cell"><b>{u.email}</b><small>{u.name ? `${u.name}, created` : 'Created'} {new Date(u.created_at).toLocaleDateString()}</small></div>
            <div><span class="pill">{u.root_role}</span></div>
            <span class="dim">{u.disabled ? 'Disabled' : 'Enabled'}</span>
            <div class="row-end">
              <button class="sm" type="button" disabled={!!busy} aria-label="Manage {u.email}" aria-expanded={openId === u.id} onclick={() => (openId === u.id ? closePanel() : manage(u))}>Manage</button>
              <RowDelete onconfirm={() => remove(u)} />
            </div>
          </div>
        {:else}
          {#if !error}<div class="empty"><b>No users yet</b>Create one so that people can sign in without an admin key.</div>{/if}
        {/each}
      {/if}
    </div>
  </div>

  {#if user}
    <section class="panel" aria-labelledby="user-title">
      <div class="panel-head">
        <b id="user-title">{user.email}</b>
        <button class="sm" type="button" disabled={!!busy} onclick={closePanel}>Close</button>
      </div>
      <span class="error" role="alert">{panelError}</span>

      <form class="fields" onsubmit={(ev) => save(ev, user)}>
        <label>Name<input bind:value={editForm.name} /></label>
        <label>Root role{@render roleSelect(editForm)}</label>
        <button class="primary end" type="submit" disabled={!!busy} aria-busy={busy === 'save'}>{#if busy === 'save'}<Spinner />{/if}Save</button>
      </form>

      <div class="panel-head"><b>Password</b><small>A new password signs the user out everywhere</small></div>
      <form class="fields" onsubmit={(ev) => savePassword(ev, user)}>
        <label>New password<input type="password" autocomplete="new-password" required minlength="8" disabled={busy === 'password'} bind:value={password} /></label>
        <button class="secondary end" type="submit" disabled={!!busy} aria-busy={busy === 'password'}>{#if busy === 'password'}<Spinner />{/if}Change password</button>
      </form>

      <div class="panel-head">
        <b>{user.disabled ? 'Disabled' : 'Enabled'}</b>
        <small>{user.disabled ? 'The user cannot sign in' : 'Disabling signs the user out and keeps the account'}</small>
        <button class="secondary" type="button" disabled={!!busy} aria-busy={busy === 'toggle'} onclick={() => toggle(user)}>{#if busy === 'toggle'}<Spinner />{/if}{user.disabled ? 'Enable' : 'Disable'} user</button>
      </div>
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
</style>
