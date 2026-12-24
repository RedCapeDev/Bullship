<script lang="ts">
  import { explainFlag, type Explanation } from '../api'
  import RuleTrace from '../components/RuleTrace.svelte'
  import { db, errMsg } from '../store.svelte'

  let env = $state(db.envs[0]?.key ?? '')
  let flag = $state('')
  let context = $state('{}')
  let invalid = $state('')
  let error = $state('')
  let result = $state.raw<Explanation | null>(null)
  let requestID = 0

  const project = $derived(db.flags.find((f) => f.key === flag)?.project)
  const matched = $derived(result?.rules.findIndex((r) => r.outcome === 'matched') ?? -1)
  const summary = $derived.by(() => {
    if (!result) return ''
    if (!result.enabled) return 'The flag is off in this environment. No rule is checked and the default value is served.'
    if (matched >= 0) return `Rule ${matched + 1} matched.`
    return result.rules.length ? 'No rule matched, so the default value is served.' : 'The flag has no rules, so the default value is served.'
  })

  $effect(() => {
    env
    flag
    context
    const timer = setTimeout(run, 300)
    return () => clearTimeout(timer)
  })

  async function run() {
    const id = ++requestID
    invalid = ''
    error = ''
    result = null
    if (!env || !flag) return
    let ctx: unknown
    try {
      ctx = JSON.parse(context)
    } catch {
      invalid = 'Invalid JSON'
      return
    }
    if (typeof ctx !== 'object' || ctx === null || Array.isArray(ctx)) {
      invalid = 'The context must be a JSON object'
      return
    }
    try {
      const next = await explainFlag(env, flag, ctx)
      if (id === requestID) result = next
    } catch (e) {
      if (id === requestID) error = errMsg(e)
    }
  }
</script>

<div class="page">
  <header class="head"><div><h1>Playground</h1><p>See what a flag returns for a context, and why</p></div></header>
  <div class="panel">
    <div class="fields">
      <label>Environment<select bind:value={env}>{#each db.envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}</select></label>
      <label>Flag<select bind:value={flag}><option value="">Select a flag</option>{#each db.flags as f (f.key)}<option value={f.key}>{f.key}</option>{/each}</select></label>
    </div>
    <label class="context">Context JSON<textarea class="mono" bind:value={context} rows="6" spellcheck="false" aria-invalid={!!invalid}></textarea></label>
    {#if invalid}<p class="error" role="alert">{invalid}</p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </div>

  <div aria-live="polite">
    {#if result}
      <section class="panel" aria-labelledby="result-heading">
        <div class="panel-head"><b id="result-heading">Result</b>{#if project}<small>Project {project}</small>{/if}</div>
        <dl>
          <dt>Value</dt>
          <dd><code>{JSON.stringify(result.value)}</code></dd>
          <dt>Reason</dt>
          <dd><code>{result.reason}</code></dd>
        </dl>
        <p class="summary">{summary}</p>
        {#if result.rules.length}
          <ol>
            {#each result.rules as rule, i}
              <RuleTrace {rule} number={i + 1} matchedEarlier={matched >= 0} />
            {/each}
          </ol>
        {/if}
      </section>
    {/if}
  </div>
</div>

<style>
  .context { display: flex; flex-direction: column; gap: 7px; font-size: 12px; font-weight: 500; color: var(--label); }
  textarea {
    width: 100%; resize: vertical; padding: 12px 14px; border-radius: var(--r-field); border: 1px solid var(--input-line);
    background: var(--field); color: var(--strong); font-size: 13px; outline: none;
  }
  textarea[aria-invalid='true'] { border-color: var(--danger); }
  dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 14px; margin: 0; }
  dt { font-size: 12.5px; color: var(--label); }
  dd { margin: 0; min-width: 0; max-height: 160px; overflow: auto; }
  code { font-family: var(--mono); font-size: 13px; color: var(--strong); overflow-wrap: anywhere; }
  .summary { margin: 0; font-size: 13.5px; color: var(--soft); }
  ol { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 12px; }
</style>
