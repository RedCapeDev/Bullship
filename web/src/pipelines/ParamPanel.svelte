<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import X from '@lucide/svelte/icons/x'
  import type { GEdge, GNode, Graph, Pipeline } from '../api'
  import { db } from '../store.svelte'
  import { blocks } from './blocks'
  import Rows from './Rows.svelte'

  let {
    graph,
    sel,
    pipelines,
    readonly = false,
    onchange,
  }: {
    graph: Graph
    sel: { node?: string; edge?: string } | null
    pipelines: Pipeline[]
    readonly?: boolean
    onchange: (g: Graph) => void
  } = $props()

  type Entry = { name: string; default?: string }

  const node = $derived(sel?.node ? graph.nodes.find((n) => n.id === sel.node) : undefined)
  const edge = $derived(sel?.edge ? graph.edges.find((e) => e.id === sel.edge) : undefined)
  const startParams = $derived(
    ((graph.nodes.find((n) => n.type === 'start')?.params.params ?? []) as Entry[]).map((p) => p.name).filter(Boolean),
  )

  const setNode = (n: GNode, patch: Partial<GNode>) =>
    onchange({ ...graph, nodes: graph.nodes.map((x) => (x.id === n.id ? { ...x, ...patch } : x)) })
  const setEdge = (e: GEdge, patch: Partial<GEdge>) =>
    onchange({ ...graph, edges: graph.edges.map((x) => (x.id === e.id ? { ...x, ...patch } : x)) })

  function setParam(n: GNode, key: string, value: unknown) {
    const params = { ...n.params }
    if (value === '' || value === undefined) delete params[key]
    else params[key] = value
    setNode(n, { params })
  }

  const entries = (n: GNode) => (n.params.params ?? []) as Entry[]
  function setEntries(n: GNode, list: Entry[]) {
    setParam(n, 'params', list.map((e) => (e.default ? e : { name: e.name })))
  }

  function removeNode(n: GNode) {
    onchange({
      nodes: graph.nodes.filter((x) => x.id !== n.id),
      edges: graph.edges.filter((e) => e.source !== n.id && e.target !== n.id),
    })
  }
</script>

<div class="params fields">
  {#if node}
    {@const def = blocks[node.type]}
    <div class="panel-head"><b>{def?.label ?? node.type}</b><small class="mono">{node.id}</small></div>
    <fieldset disabled={readonly}>
      <label>Label <input name="label" value={node.label} oninput={(e) => setNode(node, { label: e.currentTarget.value })} /></label>

      {#if node.type === 'start'}
        <span class="sub">Run parameters</span>
        {#each entries(node) as p, i}
          <div class="pair">
            <input
              class="mono"
              name="param-name-{i}"
              placeholder="name"
              aria-label="Parameter name"
              value={p.name}
              oninput={(e) => setEntries(node, entries(node).with(i, { ...p, name: e.currentTarget.value }))}
            />
            <input
              name="param-default-{i}"
              placeholder="default (empty: required)"
              aria-label="Default value"
              value={p.default ?? ''}
              oninput={(e) => setEntries(node, entries(node).with(i, { ...p, default: e.currentTarget.value }))}
            />
            <button class="sm" type="button" aria-label="Remove parameter" onclick={() => setEntries(node, entries(node).toSpliced(i, 1))}><X size={14} /></button>
          </div>
        {/each}
        <button class="sm add" type="button" onclick={() => setEntries(node, [...entries(node), { name: '' }])}><Plus size={14} />Add parameter</button>
      {/if}

      {#each def?.params ?? [] as d (d.key)}
        {@const v = node.params[d.key]}
        {#if d.kind === 'list' || d.kind === 'map'}
          {#key node.id}
            <Rows value={v} kind={d.kind} label={d.label} onchange={(x) => setParam(node, d.key, x)} />
          {/key}
        {:else}
          <label class:check={d.kind === 'bool'}>
            <span>{d.label}{d.required ? ' *' : ''}</span>
            {#if d.kind === 'bool'}
              <input type="checkbox" name={d.key} checked={!!v} onchange={(e) => setParam(node, d.key, e.currentTarget.checked)} />
            {:else if d.kind === 'number'}
              <input
                type="number"
                name={d.key}
                value={v ?? ''}
                oninput={(e) => setParam(node, d.key, Number.isNaN(e.currentTarget.valueAsNumber) ? '' : e.currentTarget.valueAsNumber)}
              />
            {:else if d.kind === 'select'}
              <select name={d.key} value={v ?? ''} onchange={(e) => setParam(node, d.key, e.currentTarget.value)}>
                {#if !d.required}<option value="">Default</option>{/if}
                {#each d.options ?? [] as o (o)}<option value={o}>{o}</option>{/each}
              </select>
            {:else if d.kind === 'textarea'}
              <textarea class="mono" name={d.key} rows="4" value={String(v ?? '')} oninput={(e) => setParam(node, d.key, e.currentTarget.value)}></textarea>
            {:else if d.kind === 'env' || d.kind === 'flag' || d.kind === 'pipeline'}
              {@const opts =
                d.kind === 'env'
                  ? db.envs.map((x) => [x.key, x.name || x.key])
                  : d.kind === 'flag'
                    ? db.flags.map((x) => [x.key, x.key])
                    : pipelines.map((x) => [x.id, `${x.project}/${x.name}`])}
              <select name={d.key} value={v ?? ''} onchange={(e) => setParam(node, d.key, e.currentTarget.value)}>
                <option value="">Select</option>
                {#each opts as [key, name] (key)}<option value={key}>{name}</option>{/each}
              </select>
            {:else}
              <input class="mono" name={d.key} value={String(v ?? '')} oninput={(e) => setParam(node, d.key, e.currentTarget.value)} />
            {/if}
          </label>
        {/if}
      {/each}

      <button class="sm quiet" type="button" onclick={() => removeNode(node)}><Trash2 size={14} />Delete block</button>
    </fieldset>
  {:else if edge}
    <div class="panel-head"><b>Edge</b><small class="mono">{edge.source} → {edge.target}</small></div>
    <fieldset disabled={readonly}>
      <label
        >Run on
        <select name="on" value={edge.on || 'success'} onchange={(e) => setEdge(edge, { on: e.currentTarget.value as GEdge['on'] })}>
          <option value="success">success</option>
          <option value="failure">failure</option>
          <option value="always">always</option>
        </select></label
      >
      <label class="check"
        ><span>Condition</span>
        <input
          type="checkbox"
          name="condition"
          checked={!!edge.when}
          onchange={(e) => setEdge(edge, { when: e.currentTarget.checked ? { param: startParams[0] ?? '', op: '==', value: '' } : null })}
        /></label
      >
      {#if edge.when}
        {@const w = edge.when}
        <div class="pair">
          <select name="when-param" aria-label="Parameter" value={w.param} onchange={(e) => setEdge(edge, { when: { ...w, param: e.currentTarget.value } })}>
            {#each startParams as p (p)}<option value={p}>{p}</option>{/each}
          </select>
          <select name="when-op" aria-label="Operator" value={w.op} onchange={(e) => setEdge(edge, { when: { ...w, op: e.currentTarget.value as '==' | '!=' } })}>
            <option value="==">==</option>
            <option value="!=">!=</option>
          </select>
          <input name="when-value" aria-label="Value" value={w.value} oninput={(e) => setEdge(edge, { when: { ...w, value: e.currentTarget.value } })} />
        </div>
      {/if}
      <button class="sm quiet" type="button" onclick={() => onchange({ ...graph, edges: graph.edges.filter((x) => x.id !== edge.id) })}
        ><Trash2 size={14} />Delete edge</button
      >
    </fieldset>
  {:else}
    <p class="dim">Select a block or an edge. Drag from the bottom handle of a block to the top of another to connect them.</p>
  {/if}
</div>

<style>
  .params {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  fieldset {
    display: contents;
  }
  .sub {
    font-size: 12px;
    color: var(--label);
  }
  .check {
    flex-direction: row;
    align-items: center;
    justify-content: space-between;
  }
  .pair {
    display: flex;
    gap: 6px;
  }
  .pair input,
  .pair select {
    min-width: 0;
    flex: 1;
  }
  .add {
    align-self: flex-start;
  }
  textarea {
    padding: 10px 14px;
    border-radius: var(--r-field);
    border: 1px solid var(--input-line);
    background: var(--field);
    color: var(--strong);
    font-size: 12.5px;
    resize: vertical;
    outline: none;
  }
  .pair select {
    height: 36px;
    padding-left: 12px;
    font-size: 12.5px;
  }
  .pair input {
    height: 36px;
    padding: 0 10px;
    border-radius: 10px;
    border: 1px solid var(--input-line);
    background: var(--field);
    color: var(--strong);
    font: inherit;
    font-size: 12.5px;
  }
  .check input {
    accent-color: var(--accent);
  }
  p {
    margin: 0;
  }
</style>
