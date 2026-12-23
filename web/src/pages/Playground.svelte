<script lang="ts">
  import { evaluateFlag } from '../api'
  import { db } from '../store.svelte'

  let env = $state(db.envs[0]?.key ?? '')
  let flag = $state('')
  let context = $state('{}')
  let invalid = $state('')
  let error = $state('')
  let result = $state<{ value: unknown; reason: string } | null>(null)
  let timer: ReturnType<typeof setTimeout>

  $effect(() => {
    env
    flag
    context
    clearTimeout(timer)
    timer = setTimeout(run, 300)
  })

  async function run() {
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
    try {
      result = await evaluateFlag(env, flag, ctx)
    } catch (e) {
      error = e instanceof Error ? e.message : String(e)
    }
  }
</script>

<div class="page">
  <header class="head"><div><h1>Playground</h1><p>Evaluate a flag with a live context</p></div></header>
  <div class="panel">
    <div class="fields">
      <label>Environment<select bind:value={env}>{#each db.envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}</select></label>
      <label>Flag<select bind:value={flag}><option value="">Select a flag</option>{#each db.flags as f (f.key)}<option value={f.key}>{f.key}</option>{/each}</select></label>
    </div>
    <label>Context JSON<textarea bind:value={context} rows="6" class:invalid={!!invalid}></textarea></label>
    {#if invalid}<p class="error" role="alert">{invalid}</p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    {#if result}
      <div class="panel-head"><b>{typeof result.value === 'boolean' ? String(result.value) : JSON.stringify(result.value)}</b><small>{result.reason}</small></div>
    {/if}
  </div>
</div>
