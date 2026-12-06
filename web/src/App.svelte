<script lang="ts">
  import { onMount } from 'svelte'
  import { clearToken, getToken, onUnauthorized } from './api'
  import { db, leave, refresh, toast, ui, type Page } from './store.svelte'
  import Flags from './pages/Flags.svelte'
  import Environments from './pages/Environments.svelte'
  import Projects from './pages/Projects.svelte'
  import ApiKeys from './pages/ApiKeys.svelte'
  import Login from './pages/Login.svelte'
  import Pipelines from './pages/Pipelines.svelte'
  import Runs from './pages/Runs.svelte'
  import Releases from './pages/Releases.svelte'
  import Audit from './pages/Audit.svelte'

  let authed = $state(false)

  const menu: { title: string; items: { id: Page; label: string; count?: () => number }[] }[] = [
    {
      title: 'Feature flags',
      items: [
        { id: 'flags', label: 'Flags', count: () => db.flags.length },
        { id: 'projects', label: 'Projects', count: () => db.projects.length },
        { id: 'environments', label: 'Environments', count: () => db.envs.length },
      ],
    },
    {
      title: 'Pipelines',
      items: [
        { id: 'pipelines', label: 'Pipelines' },
        { id: 'runs', label: 'Runs' },
        { id: 'releases', label: 'Releases' },
        { id: 'audit', label: 'Audit' },
      ],
    },
    { title: 'Monitoring', items: [{ id: 'monitoring', label: 'Dashboard' }] },
    { title: 'Admin', items: [{ id: 'apikeys', label: 'API keys', count: () => db.keys.length }] },
  ]

  onMount(() => {
    authed = !!getToken()
    return onUnauthorized(() => (authed = false))
  })

  $effect(() => {
    if (authed) refresh()
  })

  function go(page: Page) {
    if (!leave()) return
    ui.dirty = false
    ui.page = page
    ui.project = 'all'
    ui.pipeline = ''
    ui.run = ''
  }

  function signOut() {
    clearToken()
    authed = false
  }
</script>

{#if !authed}
  <Login onsuccess={() => (authed = true)} />
{:else}
  <div class="app">
    <aside>
      <div class="brand">
        <div class="mark"><img src="/bullship-mark.png" alt="" /></div>
        <div><b>Bullship</b><small>Flags &amp; deployment</small></div>
      </div>
      <nav>
        {#each menu as section}
          <h2>{section.title}</h2>
          {#each section.items as item}
            <button aria-current={ui.page === item.id ? 'page' : undefined} onclick={() => go(item.id)}>
              <span>{item.label}</span><small>{item.count?.() ?? ''}</small>
            </button>
          {/each}
        {/each}
      </nav>
      <div class="user">
        <div class="avatar">AD</div>
        <span>admin</span>
        <button type="button" onclick={signOut}>Sign out</button>
      </div>
    </aside>

    <main>
      {#if ui.page === 'flags'}
        <Flags />
      {:else if ui.page === 'projects'}
        <Projects />
      {:else if ui.page === 'environments'}
        <Environments />
      {:else if ui.page === 'pipelines'}
        <Pipelines />
      {:else if ui.page === 'runs'}
        <Runs />
      {:else if ui.page === 'releases'}
        <Releases />
      {:else if ui.page === 'audit'}
        <Audit />
      {:else if ui.page === 'monitoring'}
        {#await import('./pages/Monitoring.svelte') then { default: Monitoring }}
          <Monitoring />
        {:catch}
          <div class="page">
            <div class="empty" role="alert">
              <b>Could not load the monitoring page</b>
              The network may be down or Bullship was updated. Reload to try again.
              <button class="secondary" type="button" onclick={() => location.reload()}>Reload</button>
            </div>
          </div>
        {/await}
      {:else if ui.page === 'apikeys'}
        <ApiKeys />
      {/if}
    </main>
  </div>

  {#if toast.msg}
    <div class="toast {toast.tone}" role="status">{toast.msg}</div>
  {/if}
{/if}
