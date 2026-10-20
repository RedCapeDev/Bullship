<script lang="ts">
  import { playground, tables } from './mock'
  import Flags from './pages/Flags.svelte'
  import Environments from './pages/Environments.svelte'
  import Projects from './pages/Projects.svelte'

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

  let active = $state('Flags')
  let table = $derived(tables[active])
</script>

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
    </header>
    <main>
      {#if active === 'Flags'}
        <Flags />
      {:else if active === 'Projects'}
        <Projects />
      {:else if active === 'Environments'}
        <Environments />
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
