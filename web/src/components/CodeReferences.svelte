<script lang="ts">
  import { flagCodeReferences, type FlagCodeReferences } from '../api'
  import { errMsg } from '../store.svelte'

  let { flag }: { flag: string } = $props()
  let refs = $state<FlagCodeReferences | null>(null)
  let loadError = $state('')
  let requestID = 0

  $effect(() => {
    const id = ++requestID
    refs = null
    loadError = ''
    flagCodeReferences(flag).then(
      (next) => {
        if (id === requestID) refs = next
      },
      (error) => {
        if (id === requestID) loadError = errMsg(error)
      },
    )
  })
</script>

<section class="code-refs" aria-label={`Code references for ${flag}`} aria-busy={!refs && !loadError}>
  <h3>Code references <code>{flag}</code></h3>
  {#if loadError}
    <p role="alert">{loadError}</p>
  {:else if !refs}
    <p role="status">Loading code references…</p>
  {:else if !refs.covered}
    <p>No repository scan covers this flag.</p>
  {:else}
    {#if refs.places === 0}<p>No code references.</p>{/if}
    <ul>
      {#each refs.repos as repo (repo.repo)}
        <li>
          <p>
            <b>{repo.repo}</b>
            <small>
              {repo.branch || 'no branch'} · <code>{repo.commit.slice(0, 12) || 'no commit'}</code> ·
              scanned <time datetime={repo.scanned_at}>{new Date(repo.scanned_at).toLocaleString()}</time> ·
              {repo.places.length} {repo.places.length === 1 ? 'place' : 'places'}
            </small>
          </p>
          {#if repo.places.length}
            <ol>
              {#each repo.places as place (`${place.line}\n${place.path}`)}
                <li><code>{place.path}:{place.line}</code></li>
              {/each}
            </ol>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</section>

<style>
  .code-refs { margin-top: 16px; font-size: var(--text-sm); }
  h3 { margin: 0 0 8px; }
  ul, ol { margin: 0; padding: 0; list-style: none; }
  ul { display: grid; gap: 10px; }
  ul > li { border: 1px solid var(--line); border-radius: var(--r-field); padding: 10px; }
  p { margin: 0 0 6px; }
  small { margin-left: 8px; color: var(--muted); }
  ol { max-height: 240px; overflow: auto; color: var(--soft); }
  code { overflow-wrap: anywhere; }
</style>
