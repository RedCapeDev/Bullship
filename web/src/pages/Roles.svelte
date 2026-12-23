<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import { onMount } from 'svelte'
  import {
    deleteGroup,
    deleteRole,
    getGroups,
    getRoles,
    listUsers,
    putGroup,
    putRole,
    type Group,
    type Permission,
    type Role,
    type User,
  } from '../api'
  import { errMsg, notify, run, slug, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'

  const permissions: Permission[] = [
    'flag.create',
    'flag.update',
    'flag.delete',
    'state.write',
    'project.manage',
    'env.manage',
    'segment.manage',
    'apikey.manage',
    'user.manage',
    'changerequest.approve',
    'audit.read',
  ]
  const globalPermissions = new Set<Permission>(['env.manage', 'apikey.manage', 'user.manage', 'audit.read'])
  const envScoped = new Set<Permission>(['state.write', 'changerequest.approve'])

  let roles = $state<Role[]>([])
  let groups = $state<Group[]>([])
  let users = $state<User[]>([])
  let loaded = $state(false)
  let roleKey = $state('')
  let roleName = $state('')
  let roleType = $state<Role['type']>('project')
  let roleGrants = $state<Permission[]>([])
  let grantEnvs = $state<Record<string, string>>({})
  let editingRole = $state(false)
  let groupKey = $state('')
  let groupName = $state('')
  let claimValue = $state('')
  let groupMembers = $state<string[]>([])
  let editingGroup = $state(false)
  let error = $state('')
  let saving = $state(false)

  onMount(() => {
    void load()
  })

  async function load() {
    try {
      ;[roles, groups, users] = await Promise.all([getRoles(), getGroups(), listUsers()])
    } catch (e) {
      error = errMsg(e)
    } finally {
      loaded = true
    }
  }

  function resetRole() {
    roleKey = ''
    roleName = ''
    roleType = 'project'
    roleGrants = []
    grantEnvs = {}
    editingRole = false
    error = ''
  }

  function editRole(role: Role) {
    roleKey = role.key
    roleName = role.name
    roleType = role.type
    roleGrants = role.grants.map((grant) => grant.perm)
    grantEnvs = Object.fromEntries(role.grants.map((grant) => [grant.perm, (grant.envs ?? []).join(', ')]))
    editingRole = true
    error = ''
  }

  function togglePermission(permission: Permission, checked: boolean) {
    roleGrants = checked ? [...new Set([...roleGrants, permission])] : roleGrants.filter((p) => p !== permission)
  }

  async function saveRole(event: SubmitEvent) {
    event.preventDefault()
    const key = roleKey.trim()
    if (!key || !roleName.trim()) {
      error = 'Role key and name are required'
      return
    }
    const grants = roleGrants
      .filter((permission) => roleType !== 'project' || !globalPermissions.has(permission))
      .map((perm) => ({
        perm,
        ...(envScoped.has(perm)
          ? { envs: (grantEnvs[perm] ?? '').split(',').map((env) => env.trim()).filter(Boolean) }
          : {}),
      }))
    saving = true
    error = ''
    try {
      await putRole({ key, name: roleName.trim(), type: roleType, grants })
      notify(`Role ${key} saved`)
      resetRole()
      await load()
    } catch (e) {
      error = errMsg(e)
    } finally {
      saving = false
    }
  }

  function resetGroup() {
    groupKey = ''
    groupName = ''
    claimValue = ''
    groupMembers = []
    editingGroup = false
    error = ''
  }

  function editGroup(group: Group) {
    groupKey = group.key
    groupName = group.name
    claimValue = group.oidc_claim_value
    groupMembers = group.members.map(String)
    editingGroup = true
    error = ''
  }

  async function saveGroup(event: SubmitEvent) {
    event.preventDefault()
    const key = groupKey.trim()
    if (!key || !groupName.trim()) {
      error = 'Group key and name are required'
      return
    }
    saving = true
    error = ''
    try {
      await putGroup({
        key,
        name: groupName.trim(),
        oidc_claim_value: claimValue.trim(),
        members: groupMembers.map(Number),
      })
      notify(`Group ${key} saved`)
      resetGroup()
      await load()
    } catch (e) {
      error = errMsg(e)
    } finally {
      saving = false
    }
  }

  async function removeRole(key: string) {
    if (!confirm(`Delete role "${key}"?`)) return
    await run(async () => {
      await deleteRole(key)
      await load()
    }, `Role ${key} deleted`)
  }

  async function removeGroup(key: string) {
    if (!confirm(`Delete group "${key}" and its project assignments?`)) return
    await run(async () => {
      await deleteGroup(key)
      await load()
    }, `Group ${key} deleted`)
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Roles &amp; groups</h1>
      <p>Define permission sets and map users into project access groups</p>
    </div>
  </header>

  {#if error}
    <p class="error" role="alert">{error}</p>
  {/if}

  <section class="panel" aria-labelledby="roles-heading" aria-busy={!loaded}>
    <div class="panel-head"><b id="roles-heading">Roles</b><small>Root roles apply globally; project roles are assigned per project</small></div>
    <div class="table">
      {#each roles as role (role.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{role.key}</b><small>{role.name}</small></div>
          <span>{role.type}</span>
          <span>{role.grants.length} permissions</span>
          {#if role.builtin}
            <span class="badge">Built-in</span>
          {:else}
            <button class="secondary" type="button" onclick={() => editRole(role)}>Edit</button>
            <RowDelete locked="" onconfirm={() => removeRole(role.key)} />
          {/if}
        </div>
      {:else}
        {#if loaded}<p class="empty">No roles found</p>{/if}
      {/each}
    </div>
    <form class="panel" onsubmit={saveRole}>
      <div class="panel-head"><b>{editingRole ? `Edit ${roleKey}` : 'New role'}</b><small>Permission changes take effect on the next request</small></div>
      <div class="fields">
        <label
          >Key
          <input
            class="mono"
            placeholder="qa"
            {@attach focus}
            disabled={editingRole}
            value={roleKey}
            oninput={(event) => (roleKey = slug(event.currentTarget.value))}
          /></label
        >
        <label>Name <input placeholder="QA" bind:value={roleName} /></label>
        <label
          >Type
          <select bind:value={roleType}>
            <option value="root">Root</option>
            <option value="project">Project</option>
          </select></label
        >
      </div>
      <fieldset>
        <legend>Permissions</legend>
        <div class="fields">
          {#each permissions as permission (permission)}
            <label>
              <input
                type="checkbox"
                checked={roleGrants.includes(permission)}
                disabled={roleType === 'project' && globalPermissions.has(permission)}
                onchange={(event) => togglePermission(permission, event.currentTarget.checked)}
              />
              {permission}
              {#if envScoped.has(permission)}
                <input
                  aria-label="Environments for {permission}"
                  placeholder="All environments"
                  disabled={!roleGrants.includes(permission)}
                  value={grantEnvs[permission] ?? ''}
                  oninput={(event) => (grantEnvs[permission] = event.currentTarget.value)}
                />
              {/if}
            </label>
          {/each}
        </div>
      </fieldset>
      <div class="panel-foot">
        <span class="error" role="alert">{error}</span>
        <div>
          {#if editingRole}<button class="secondary" type="button" onclick={resetRole}>Cancel edit</button>{/if}
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}><Plus size={15} />{editingRole ? 'Save role' : 'Create role'}</button>
        </div>
      </div>
    </form>
  </section>

  <section class="panel" aria-labelledby="groups-heading">
    <div class="panel-head"><b id="groups-heading">Groups</b><small>OIDC claim values synchronize membership at each login</small></div>
    <div class="table">
      {#each groups as group (group.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{group.key}</b><small>{group.name}</small></div>
          <span>Claim: {group.oidc_claim_value || 'Manual'}</span>
          <span>{group.members.length} members</span>
          <button class="secondary" type="button" onclick={() => editGroup(group)}>Edit</button>
          <RowDelete locked="" onconfirm={() => removeGroup(group.key)} />
        </div>
      {:else}
        {#if loaded}<p class="empty">No groups found</p>{/if}
      {/each}
    </div>
    <form class="panel" onsubmit={saveGroup}>
      <div class="panel-head"><b>{editingGroup ? `Edit ${groupKey}` : 'New group'}</b><small>Groups can receive project roles through project access settings</small></div>
      <div class="fields">
        <label
          >Key
          <input
            class="mono"
            placeholder="engineering"
            disabled={editingGroup}
            value={groupKey}
            oninput={(event) => (groupKey = slug(event.currentTarget.value))}
          /></label
        >
        <label>Name <input placeholder="Engineering" bind:value={groupName} /></label>
        <label>OIDC claim value <input placeholder="engineering" bind:value={claimValue} /></label>
        <label
          >Members
          <select multiple bind:value={groupMembers} aria-label="Group members">
            {#each users as user (user.id)}
              <option value={String(user.id)}>{user.name} ({user.email})</option>
            {/each}
          </select></label
        >
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{error}</span>
        <div>
          {#if editingGroup}<button class="secondary" type="button" onclick={resetGroup}>Cancel edit</button>{/if}
          <button class="primary" type="submit" disabled={saving}><Plus size={15} />{editingGroup ? 'Save group' : 'Create group'}</button>
        </div>
      </div>
    </form>
  </section>
</div>
