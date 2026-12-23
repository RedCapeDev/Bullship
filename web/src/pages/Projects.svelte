<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import Search from '@lucide/svelte/icons/search'
  import {
    deleteProject,
    getAccess,
    getGroups,
    getRoles,
    listServiceAccounts,
    listUsers,
    putAccess,
    putProject,
    type Assignment,
    type Group,
    type Project,
    type Role,
    type ServiceAccount,
    type User,
  } from '../api'
  import { db, errMsg, notify, pct, PROD, refresh, run, slug, ui, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { flip } from 'svelte/animate'
  import { DUR, fadeIn, fadeOut, ms, pop } from '../motion'

  let q = $state('')
  let creating = $state(false)
  let form = $state({ key: '', description: '', visibility: 'open' as Project['visibility'] })
  let formError = $state('')
  let saving = $state(false)
  let accessProject = $state<Project | null>(null)
  let accessRows = $state<Assignment[]>([])
  let accessRoles = $state<Role[]>([])
  let accessGroups = $state<Group[]>([])
  let accessUsers = $state<User[]>([])
  let accessServiceAccounts = $state<ServiceAccount[]>([])
  let selectedType = $state<Assignment['principal_type']>('user')
  let selectedPrincipal = $state('')
  let selectedRole = $state('')
  let accessError = $state('')
  let accessLoading = $state(false)
  let accessLoaded = $state(false)
  let accessSaving = $state(false)

  const projectRoles = $derived(accessRoles.filter((role) => role.type === 'project'))
  const principalOptions = $derived(
    selectedType === 'user'
      ? accessUsers.map((user) => ({ id: String(user.id), name: `${user.name} (${user.email})` }))
      : selectedType === 'group'
        ? accessGroups.map((group) => ({ id: group.key, name: group.name }))
        : accessServiceAccounts.map((account) => ({ id: String(account.id), name: account.name })),
  )

  const ql = $derived(q.trim().toLowerCase())
  const visible = $derived(
    db.projects.filter((p) => !ql || p.key.includes(ql) || (p.description || p.name).toLowerCase().includes(ql)),
  )

  function toggleCreate() {
    creating = !creating
    form = { key: '', description: '', visibility: 'open' }
    formError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const key = form.key.replace(/-+$/, '')
    if (!key) return (formError = 'Key is required')
    if (db.projects.some((p) => p.key === key)) return (formError = `"${key}" already exists`)
    saving = true
    await run(
      () => putProject({ key, name: key, description: form.description, visibility: form.visibility }),
      `Project ${key} created`,
    )
    saving = false
    creating = false
  }

  function open(key: string) {
    ui.project = key
    ui.page = 'flags'
  }

  async function openAccess(project: Project) {
    accessProject = project
    accessError = ''
    accessLoaded = false
    accessLoading = true
    try {
      ;[accessRows, accessRoles, accessGroups, accessUsers, accessServiceAccounts] = await Promise.all([
        getAccess(project.key),
        getRoles(),
        getGroups(),
        listUsers(),
        listServiceAccounts(),
      ])
      selectedType = 'user'
      selectedPrincipal = ''
      selectedRole = projectRoles[0]?.key ?? ''
      accessLoaded = true
    } catch (error) {
      accessError = errMsg(error)
    } finally {
      accessLoading = false
    }
  }

  function addAccess() {
    if (!accessProject || !selectedPrincipal || !selectedRole) return
    if (accessRows.some((row) => row.principal_type === selectedType && row.principal_id === selectedPrincipal && row.role === selectedRole)) {
      accessError = 'This assignment already exists'
      return
    }
    accessRows = [...accessRows, {
      project: accessProject.key,
      principal_type: selectedType,
      principal_id: selectedPrincipal,
      role: selectedRole,
    }]
    accessError = ''
  }

  function removeAccess(row: Assignment) {
    accessRows = accessRows.filter((item) =>
      item.principal_type !== row.principal_type || item.principal_id !== row.principal_id || item.role !== row.role,
    )
  }

  async function saveAccess() {
    if (!accessProject || !accessLoaded) return
    accessSaving = true
    try {
      await putAccess(accessProject.key, accessRows)
      notify(`Access updated for ${accessProject.key}`)
      await refresh()
      accessProject = null
    } catch (error) {
      accessError = errMsg(error)
    } finally {
      accessSaving = false
    }
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Projects</h1>
      <p>{db.projects.length} projects</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} strokeWidth={2.2} />New project</button>
  </header>

  {#if creating}
    <form class="panel" onsubmit={create} in:pop out:fadeOut>
      <div class="panel-head"><b>New project</b><small>Projects group flags by app or team</small></div>
      <div class="fields">
        <label
          >Key
          <input
            class="mono"
            placeholder="mobile-app"
            {@attach focus}
            value={form.key}
            oninput={(e) => (e.currentTarget.value = form.key = slug(e.currentTarget.value))}
          /></label
        >
        <label>Description <input placeholder="Who owns it, what it covers" bind:value={form.description} /></label>
        <label
          >Visibility
          <select bind:value={form.visibility}>
            <option value="open">Open</option>
            <option value="protected">Protected</option>
            <option value="private">Private</option>
          </select></label
        >
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Create project</button>
        </div>
      </div>
    </form>
  {/if}

  {#if accessProject}
    <section class="panel" aria-labelledby="access-title" aria-busy={accessLoading}>
      <div class="panel-head">
        <b id="access-title">Access for {accessProject.key}</b>
        <small>Project roles grant additional permissions to users, groups, or service accounts</small>
      </div>
      {#if accessLoading}
        <p role="status">Loading access settings…</p>
      {:else if !accessLoaded}
        <p class="error" role="alert">{accessError || 'Access settings could not be loaded'}</p>
      {:else}
        <div class="fields">
          <label
            >Principal type
            <select bind:value={selectedType} onchange={() => (selectedPrincipal = '')}>
              <option value="user">User</option>
              <option value="group">Group</option>
              <option value="service_account">Service account</option>
            </select></label
          >
          <label
            >Principal
            <select bind:value={selectedPrincipal} {@attach focus}>
              <option value="">Select a principal</option>
              {#each principalOptions as principal (principal.id)}
                <option value={principal.id}>{principal.name}</option>
              {/each}
            </select></label
          >
          <label
            >Project role
            <select bind:value={selectedRole}>
              <option value="">Select a role</option>
              {#each projectRoles as role (role.key)}<option value={role.key}>{role.name} ({role.key})</option>{/each}
            </select></label
          >
          <button class="secondary" type="button" onclick={addAccess}>Add assignment</button>
        </div>
        <div class="table">
          {#each accessRows as row, i (`${row.principal_type}:${row.principal_id}:${row.role}`)}
            <div class="tr">
              <span>{row.principal_type}: {row.principal_id}</span>
              <span>{projectRoles.find((role) => role.key === row.role)?.name ?? row.role}</span>
              <button class="secondary" type="button" aria-label="Remove assignment {i + 1}" onclick={() => removeAccess(row)}>Remove</button>
            </div>
          {:else}
            <p class="empty">No project access assignments</p>
          {/each}
        </div>
      {/if}
      <div class="panel-foot">
        <span class="error" role="alert">{accessError}</span>
        <div>
          <button class="secondary" type="button" onclick={() => (accessProject = null)}>Cancel</button>
          <button class="primary" type="button" disabled={accessSaving} onclick={saveAccess}>Save access</button>
        </div>
      </div>
    </section>
  {/if}

  <div class="toolbar">
    <div class="search"><Search size={16} /><input placeholder="Search projects" aria-label="Search projects" bind:value={q} /></div>
  </div>

  <div class="table" aria-busy={!db.loaded}>
    <div class="grid" style="--cols: minmax(0,2.4fr) 110px 150px 150px 100px 60px">
      <div class="tr th"><span>Project</span><span>Flags</span><span>On in production</span><span>Visibility</span><span>Access</span><span></span></div>
      {#if !db.loaded}
        <Skeleton rows={4} cols={3} />
      {:else}
      {#each visible as p (p.key)}
        {@const flags = db.flags.filter((f) => f.project === p.key)}
        {@const on = flags.filter((f) => f.environments[PROD]?.enabled).length}
        <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
          <div class="cell"><b class="mono">{p.key}</b><small>{p.description || p.name || 'No description'}</small></div>
          <button class="link" type="button" onclick={() => open(p.key)}
            >{flags.length} {flags.length === 1 ? 'flag' : 'flags'}</button
          >
          <span class="bar"><span><i style="width: {pct(on, flags.length)}"></i></span>{on} of {flags.length}</span>
          <select
            aria-label="Visibility for {p.key}"
            value={p.visibility}
            onchange={(e) => run(
              () => putProject({ ...p, visibility: e.currentTarget.value as Project['visibility'] }),
              `Visibility updated for ${p.key}`,
            )}
          >
            <option value="open">Open</option>
            <option value="protected">Protected</option>
            <option value="private">Private</option>
          </select>
          <button class="secondary" type="button" onclick={() => openAccess(p)}>Access</button>
          <RowDelete
            locked={p.key === 'default'
              ? 'The default project cannot be deleted'
              : flags.length
                ? 'Move or delete its flags first'
                : ''}
            onconfirm={() => run(() => deleteProject(p.key), `Project ${p.key} deleted`, 'off')}
          />
        </div>
      {:else}
        <div class="empty"><b>No projects match</b>Try another search.</div>
      {/each}
      {/if}
    </div>
  </div>
</div>
