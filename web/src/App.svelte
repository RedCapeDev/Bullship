<script lang="ts">
  import { onMount } from 'svelte'
  import { clearToken, getToken, onUnauthorized } from './api'
  import { playground, tables } from './mock'
  import Flags from './pages/Flags.svelte'
  import Environments from './pages/Environments.svelte'
  import Projects from './pages/Projects.svelte'
  import ApiKeys from './pages/ApiKeys.svelte'
  import Login from './pages/Login.svelte'

  const menu = [
    {
      title: 'Feature flags',
      items: ['Flags', 'Projects', 'Segments', 'Environments', 'Playground'],
    },
    {
      title: 'Admin',
      items: ['API keys', 'Settings'],
    },
  ]

  let authed = $state(false)
  let active = $state('Flags')
  let table = $derived(tables[active])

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
        {:else if table}
          <div class="scroll">
            <table>
              <thead>
                <tr>{#each table.columns as c}<th>{c}</th>{/each}</tr>
              </thead>
              <tbody>
                {#each table.rows as row}
                  <tr>
                    {#each row as cell}
                      <td>
                        {#if typeof cell === 'string'}{cell}{:else}<span class="badge {cell.tone}">{cell.badge}</span>{/if}
                      </td>
                    {/each}
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {:else if active === 'Playground'}
          <div class="play">
            <label>Flag <input value={playground.flag} readonly /></label>
            <label>Context (JSON) <textarea readonly>{playground.context}</textarea></label>
            <div class="result">
              Result: <span class="badge on">{String(playground.result.value)}</span>
              <small>{playground.result.reason}</small>
            </div>
          </div>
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
