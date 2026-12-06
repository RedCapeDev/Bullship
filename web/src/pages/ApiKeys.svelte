<script lang="ts">
  import { onMount } from 'svelte'
  import { createKey, listEnvs, listKeys, revokeKey, type ApiKey, type Env, type KeyType } from '../api'

  let keys: ApiKey[] = $state([])
  let envs: Env[] = $state([])
  let error = $state('')
  let newKeyToken = $state<string | null>(null)
  let copied = $state(false)

  let formName = $state('')
  let formType = $state<KeyType>('server')
  let formEnv = $state('production')
  let formProjects = $state('*')

  async function load() {
    try {
      const [k, e] = await Promise.all([listKeys(), listEnvs()])
      keys = k
      envs = e
      if (envs.length > 0 && !envs.some((env) => env.key === formEnv)) {
        formEnv = envs[0].key
      }
    } catch (e) {
      error = String(e instanceof Error ? e.message : e)
    }
  }

  onMount(load)

  async function submit(ev: SubmitEvent) {
    ev.preventDefault()
    error = ''
    try {
      const proj = formProjects
        .split(',')
        .map((p) => p.trim())
        .filter(Boolean)
      const res = await createKey({
        name: formName.trim(),
        type: formType,
        env: formType === 'admin' ? undefined : formEnv,
        projects: proj.length > 0 ? proj : ['*'],
      })
      newKeyToken = res.token
      copied = false
      formName = ''
      formProjects = '*'
      await load()
    } catch (e) {
      error = String(e instanceof Error ? e.message : e)
    }
  }

  async function revoke(id: string) {
    error = ''
    try {
      await revokeKey(id)
      await load()
    } catch (e) {
      error = String(e instanceof Error ? e.message : e)
    }
  }

  async function copyToken() {
    if (!newKeyToken) return
    try {
      await navigator.clipboard.writeText(newKeyToken)
      copied = true
    } catch {
      // Ignore clipboard write failures.
    }
  }

  function formatDate(d: string | null): string {
    if (!d) return '—'
    const date = new Date(d)
    return Number.isNaN(date.getTime()) ? d : date.toLocaleString()
  }
</script>

{#if newKeyToken}
  <div class="banner">
    <div>
      <strong>Shown once. Store it now.</strong>
      <code class="token-display">{newKeyToken}</code>
    </div>
    <div class="banner-actions">
      <button type="button" onclick={copyToken}>{copied ? 'Copied' : 'Copy'}</button>
      <button type="button" onclick={() => (newKeyToken = null)}>Dismiss</button>
    </div>
  </div>
{/if}

<form class="inline" onsubmit={submit}>
  <input placeholder="Name" aria-label="Key name" bind:value={formName} required />
  <select aria-label="Key type" bind:value={formType}>
    <option value="server">Server</option>
    <option value="client">Client</option>
    <option value="admin">Admin</option>
  </select>
  <select aria-label="Environment" bind:value={formEnv} disabled={formType === 'admin'}>
    {#each envs as e}
      <option value={e.key}>{e.name || e.key}</option>
    {/each}
  </select>
  <input placeholder="Projects (comma-separated, default *)" aria-label="Projects" bind:value={formProjects} />
  <button type="submit">Create key</button>
</form>

{#if error}<p role="alert" class="error">{error}</p>{/if}

<div class="scroll">
  <table>
    <thead>
      <tr>
        <th>Name</th>
        <th>Type</th>
        <th>Env</th>
        <th>Projects</th>
        <th>Prefix</th>
        <th>Created</th>
        <th>Last used</th>
        <th>Status</th>
        <th></th>
      </tr>
    </thead>
    <tbody>
      {#each keys as k (k.id)}
        <tr>
          <td>{k.name}</td>
          <td><span class="badge">{k.type}</span></td>
          <td>{k.env || '—'}</td>
          <td>{k.projects?.join(', ') || '*'}</td>
          <td><code>{k.prefix}</code></td>
          <td>{formatDate(k.created_at)}</td>
          <td>{formatDate(k.last_used_at)}</td>
          <td>
            {#if k.revoked_at}
              <span class="badge off">Revoked</span>
            {:else}
              <span class="badge on">Active</span>
            {/if}
            {#if k.static}
              <span class="badge" title="From BULLSHIP_KEYS. Remove it there and restart the server to revoke it.">Static</span>
            {/if}
          </td>
          <td>
            {#if !k.revoked_at && !k.static}
              <button onclick={() => revoke(k.id)}>Revoke</button>
            {/if}
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>

<style>
  .banner {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 1rem;
    padding: 1rem;
    margin-bottom: 1rem;
    border: 1px solid var(--accent, #3b82f6);
    border-radius: 6px;
    background: color-mix(in srgb, var(--accent, #3b82f6) 15%, transparent);
  }
  .banner-actions {
    display: flex;
    gap: 0.5rem;
  }
  .token-display {
    display: block;
    margin-top: 0.25rem;
    font-size: 0.95rem;
    word-break: break-all;
  }
  .error {
    color: var(--danger, #f87171);
  }
</style>
