<script lang="ts">
  import { onMount } from 'svelte'
  import { deleteProject, listFlags, listProjects, putProject, type Project } from '../api'

  let projects: Project[] = $state([])
  let counts: Record<string, number> = $state({})
  let error = $state('')
  let key = $state('')
  let name = $state('')
  let description = $state('')

  const msg = (e: unknown) => String(e instanceof Error ? e.message : e)

  async function load() {
    try {
      const [ps, flags] = await Promise.all([listProjects(), listFlags()])
      const c: Record<string, number> = {}
      for (const f of flags) c[f.project] = (c[f.project] ?? 0) + 1
      projects = ps
      counts = c
    } catch (e) {
      error = msg(e)
    }
  }
  onMount(load)

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    error = ''
    try {
      await putProject({ key, name, description })
      key = ''
      name = ''
      description = ''
    } catch (e) {
      error = msg(e)
    }
    await load()
  }

  async function remove(k: string) {
    error = ''
    try {
      await deleteProject(k)
    } catch (e) {
      error = msg(e)
    }
    await load()
  }
</script>

<form class="inline" onsubmit={create}>
  <input placeholder="key" aria-label="Project key" bind:value={key} required pattern="[a-z0-9._\-]{'{1,64}'}" />
  <input placeholder="name" aria-label="Project name" bind:value={name} />
  <input placeholder="description" aria-label="Project description" bind:value={description} />
  <button type="submit">Create</button>
</form>

{#if error}<p role="alert">{error}</p>{/if}

<div class="scroll">
  <table>
    <thead>
      <tr><th>Key</th><th>Name</th><th>Description</th><th>Flags</th><th></th></tr>
    </thead>
    <tbody>
      {#each projects as p (p.key)}
        <tr>
          <td>{p.key}</td>
          <td>{p.name}</td>
          <td>{p.description}</td>
          <td>{counts[p.key] ?? 0}</td>
          <td>
            <button
              onclick={() => remove(p.key)}
              disabled={p.key === 'default'}
              title={p.key === 'default' ? 'The default project cannot be deleted' : undefined}>Delete</button
            >
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
