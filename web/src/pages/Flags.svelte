<script lang="ts">
  import { onMount } from 'svelte'
  import { deleteFlag, listEnvs, listFlags, listProjects, putFlag, putState, type Env, type FlagView, type Project } from '../api'

  let flags: FlagView[] = $state([])
  let envs: Env[] = $state([])
  let projects: Project[] = $state([])
  let filter = $state('')
  let project = $state('default')
  let error = $state('')
  let key = $state('')
  let description = $state('')

  const msg = (e: unknown) => String(e instanceof Error ? e.message : e)

  async function load() {
    try {
      ;[flags, envs, projects] = await Promise.all([listFlags(filter || undefined), listEnvs(), listProjects()])
    } catch (e) {
      error = msg(e)
    }
  }
  onMount(load)

  function changeFilter() {
    error = ''
    project = filter || 'default'
    load()
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    error = ''
    try {
      await putFlag(key, description, project)
      key = ''
      description = ''
    } catch (e) {
      error = msg(e)
    }
    await load()
  }

  async function remove(k: string) {
    error = ''
    try {
      await deleteFlag(k)
    } catch (e) {
      error = msg(e)
    }
    await load()
  }

  // Only place that builds a state body: spread keeps default and rules set through the API.
  // The spread uses state fetched right before the PUT, not the page snapshot, which may be stale.
  // ponytail: still a read-modify-write window between the fetch and the PUT; closing it needs a server-side partial update.
  async function setEnabled(flag: FlagView, env: string, enabled: boolean) {
    error = ''
    try {
      const current = (await listFlags(filter || undefined)).find((f) => f.key === flag.key)?.environments[env]
      if (!current) {
        await load()
        return
      }
      const st = await putState(env, flag.key, { ...current, enabled })
      flag.environments[env] = st
    } catch (e) {
      error = msg(e)
    }
  }
</script>

<form class="inline" onsubmit={create}>
  <input placeholder="key" aria-label="Flag key" bind:value={key} required pattern="[a-z0-9._\-]{'{1,64}'}" />
  <input placeholder="description" aria-label="Flag description" bind:value={description} />
  <select aria-label="Flag project" bind:value={project}>
    {#each projects as p (p.key)}<option value={p.key}>{p.key}</option>{/each}
  </select>
  <button type="submit">Create</button>
</form>

<label class="inline">
  Project
  <select aria-label="Project filter" bind:value={filter} onchange={changeFilter}>
    <option value="">All projects</option>
    {#each projects as p (p.key)}<option value={p.key}>{p.key}</option>{/each}
  </select>
</label>

{#if error}<p role="alert">{error}</p>{/if}

<div class="scroll">
  <table>
    <thead>
      <tr>
        <th>Name</th>
        <th>Project</th>
        {#each envs as e (e.key)}<th>{e.name}</th>{/each}
        <th></th>
      </tr>
    </thead>
    <tbody>
      {#each flags as f (f.key)}
        <tr>
          <td title={f.description}>{f.key}</td>
          <td>{f.project}</td>
          {#each envs as e (e.key)}
            {@const st = f.environments[e.key]}
            <td>
              <button
                role="switch"
                aria-checked={st?.enabled ?? false}
                aria-label="{f.key} in {e.name}"
                class="badge {st?.enabled ? 'on' : 'off'}"
                onclick={() => setEnabled(f, e.key, !st?.enabled)}>{st?.enabled ? 'ON' : 'OFF'}</button
              >
            </td>
          {/each}
          <td><button onclick={() => remove(f.key)}>Delete</button></td>
        </tr>
      {:else}
        <tr><td colspan={envs.length + 3}>No flags yet</td></tr>
      {/each}
    </tbody>
  </table>
</div>
