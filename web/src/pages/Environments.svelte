<script lang="ts">
  import { onMount } from 'svelte'
  import { deleteEnv, listEnvs, putEnv, type Env } from '../api'

  let envs: Env[] = $state([])
  let error = $state('')
  let key = $state('')
  let name = $state('')

  async function load() {
    try {
      envs = await listEnvs()
    } catch (e) {
      error = String(e instanceof Error ? e.message : e)
    }
  }
  onMount(load)

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    error = ''
    try {
      await putEnv(key, name)
      key = ''
      name = ''
    } catch (e) {
      error = String(e instanceof Error ? e.message : e)
    }
    await load()
  }

  async function remove(k: string) {
    error = ''
    try {
      await deleteEnv(k)
    } catch (e) {
      error = String(e instanceof Error ? e.message : e)
    }
    await load()
  }
</script>

<form class="inline" onsubmit={create}>
  <input placeholder="key" aria-label="Environment key" bind:value={key} required pattern="[a-z0-9._\-]{'{1,64}'}" />
  <input placeholder="name" aria-label="Environment name" bind:value={name} />
  <button type="submit">Create</button>
</form>

{#if error}<p role="alert">{error}</p>{/if}

<div class="scroll">
  <table>
    <thead>
      <tr><th>Key</th><th>Name</th><th></th></tr>
    </thead>
    <tbody>
      {#each envs as e (e.key)}
        <tr>
          <td>{e.key}</td>
          <td>{e.name}</td>
          <td>
            <button
              onclick={() => remove(e.key)}
              disabled={envs.length === 1}
              title={envs.length === 1 ? 'Last environment cannot be deleted' : undefined}>Delete</button
            >
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
