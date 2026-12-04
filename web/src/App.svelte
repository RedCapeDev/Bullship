<script lang="ts">
  import { onMount } from 'svelte'
  import { clearToken, getToken, onUnauthorized } from './api'
  import Flags from './pages/Flags.svelte'
  import Environments from './pages/Environments.svelte'
  import Projects from './pages/Projects.svelte'
  import ApiKeys from './pages/ApiKeys.svelte'
  import Login from './pages/Login.svelte'

  const menu = [
    {
      title: 'Feature flags',
      items: ['Flags', 'Projects', 'Environments'],
    },
    {
      title: 'Admin',
      items: ['API keys'],
    },
  ]

  let authed = $state(false)
  let active = $state('Flags')

  onMount(() => {
    authed = !!getToken()
    return onUnauthorized(() => {
      authed = false
    })
  })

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
      <div class="brand"><img src="/logo-full.svg" alt="Bullship" /></div>
      <nav>
        {#each menu as section}
          <h2>{section.title}</h2>
          {#each section.items as item}
            <button aria-current={active === item ? 'page' : undefined} onclick={() => (active = item)}>{item}</button>
          {/each}
        {/each}
      </nav>
    </aside>

    <div class="main">
      <header>
        <h1>{active}</h1>
        <button class="sign-out" type="button" onclick={signOut}>Sign out</button>
      </header>
      <main>
        {#if active === 'Flags'}
          <Flags />
        {:else if active === 'Projects'}
          <Projects />
        {:else if active === 'Environments'}
          <Environments />
        {:else if active === 'API keys'}
          <ApiKeys />
        {/if}
      </main>
    </div>
  </div>
{/if}

<style>
  header {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }
  .sign-out {
    font-size: 0.875rem;
    padding: 0.35rem 0.75rem;
  }
</style>
