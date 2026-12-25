<script lang="ts">
  import { flagHistory, type State, type StateVersion } from '../api'
  import { errMsg } from '../store.svelte'

  let { env, flag, current, onload }: {
    env: string
    flag: string
    current: number
    onload: (state: State, source: string) => void
  } = $props()
  const pageSize = 20
  let versions = $state.raw<StateVersion[]>([])
  let loading = $state(false)
  let hasMore = $state(false)
  let loadError = $state('')
  let requestID = 0

  $effect(() => {
    void current
    versions = []
    load(env, flag)
  })

  async function load(env: string, flag: string, cursor?: number) {
    const id = ++requestID
    loading = true
    loadError = ''
    try {
      const page = await flagHistory(env, flag, cursor)
      if (id !== requestID) return
      versions = cursor === undefined ? page : [...versions, ...page]
      hasMore = page.length === pageSize
    } catch (error) {
      if (id === requestID) loadError = errMsg(error)
    } finally {
      if (id === requestID) loading = false
    }
  }

  function summary(state: State) {
    const rules = state.rules.length
    return `${state.enabled ? 'On' : 'Off'}, default ${JSON.stringify(state.default)}, ${rules} ${rules === 1 ? 'rule' : 'rules'}`
  }
</script>

<section aria-label={`Earlier versions of ${flag} in ${env}`} aria-busy={loading}>
  <h3>Versions in {env}</h3>
  {#if versions.length}
    <ol>
      {#each versions as v (v.id)}
        <li>
          <div>
            <b>{v.state ? `Version ${v.state.version}` : 'Cleared'}</b>
            <span class="summary">{v.state ? summary(v.state) : 'Off, default false, 0 rules'}</span>
            <small>{v.actor_name} · <time datetime={v.at}>{new Date(v.at).toLocaleString()}</time></small>
          </div>
          {#if v.state?.version === current}
            <span class="pill">Current</span>
          {:else if v.state}
            {@const state = v.state}
            <button
              class="secondary"
              type="button"
              aria-label={`Load version ${state.version} into the editor`}
              onclick={() => onload(state, `version ${state.version}`)}>Load into editor</button
            >
          {/if}
        </li>
      {/each}
    </ol>
  {/if}
  {#if loadError}
    <p role="alert">{loadError}</p>
  {:else if loading && !versions.length}
    <p role="status">Loading versions…</p>
  {:else if !versions.length}
    <p>No recorded changes in {env}.</p>
  {/if}
  {#if hasMore}
    <button class="secondary" type="button" disabled={loading} onclick={() => load(env, flag, versions.at(-1)?.id)}>
      {loading ? 'Loading…' : 'Load more'}
    </button>
  {/if}
</section>

<style>
  section { margin-top: 16px; }
  h3 { margin: 0 0 10px; }
  p { margin: 0; color: var(--muted); font-size: var(--text-sm); }
  ol { display: grid; gap: 6px; margin: 0 0 10px; padding: 0; list-style: none; }
  li { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px; border: 1px solid var(--line); border-radius: var(--r-field); }
  li > div { display: grid; gap: 3px; min-width: 0; font-size: var(--text-sm); }
  .summary { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--soft); }
  small { color: var(--muted); }
  li button { flex: none; }
</style>
