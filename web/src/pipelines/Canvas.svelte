<script lang="ts">
  import { untrack } from 'svelte'
  import { Background, Controls, MarkerType, SvelteFlow, type Connection, type Edge, type Node } from '@xyflow/svelte'
  import '@xyflow/svelte/dist/style.css'
  import type { GEdge, Graph, PlanNode, Step } from '../api'
  import BlockNode, { type BlockData } from './BlockNode.svelte'
  import { missing } from './blocks'

  type Sel = { node?: string; edge?: string } | null
  let {
    graph,
    mode,
    plan,
    steps,
    onchange,
    onselect,
  }: {
    graph: Graph
    mode: 'edit' | 'plan' | 'run'
    plan?: PlanNode[]
    steps?: Step[]
    onchange?: (g: Graph) => void
    onselect?: (sel: Sel) => void
  } = $props()

  const nodeTypes = { block: BlockNode }
  const arrow: Record<string, string> = { success: 'var(--label)', failure: 'var(--danger)', always: 'var(--faint)' }
  const editable = $derived(mode === 'edit' && !!onchange)
  let nodes = $state.raw<Node<BlockData>[]>([])
  let edges = $state.raw<Edge[]>([])
  let open = $state<Record<string, boolean>>({})

  const edgeLabel = (e: GEdge) =>
    [e.on && e.on !== 'success' ? e.on : '', e.when ? `${e.when.param} ${e.when.op} "${e.when.value}"` : '']
      .filter(Boolean)
      .join(', ')

  const jobLine = (j: NonNullable<PlanNode['job']>) =>
    [`${j.image} (${j.namespace})`, [...(j.command ?? []), ...(j.args ?? [])].join(' '), Object.keys(j.env ?? {}).length ? `env: ${Object.keys(j.env ?? {}).join(', ')}` : '']
      .filter(Boolean)
      .join(', ')

  function status(id: string, type: string, params: Record<string, unknown>): Pick<BlockData, 'status' | 'note'> {
    if (mode === 'run') {
      const s = steps?.find((x) => x.node_id === id)
      return { status: s?.status ?? 'pending', note: s?.error }
    }
    if (mode === 'plan') {
      const p = plan?.find((x) => x.id === id)
      if (!p) return {}
      if (p.error) return { status: 'error', note: p.error }
      if (!p.will_run) return { status: 'skipped', note: `skipped: ${p.reason}` }
      return p.job ? { status: 'run', note: jobLine(p.job) } : { status: 'run' }
    }
    const m = missing(type, params)
    return m.length ? { status: 'invalid', note: `missing: ${m.join(', ')}` } : {}
  }

  $effect(() => {
    const selected = new Set(untrack(() => nodes.filter((n) => n.selected).map((n) => n.id)))
    const selectedEdges = new Set(untrack(() => edges.filter((e) => e.selected).map((e) => e.id)))
    const pos = new Map(graph.nodes.map((n) => [n.id, n.position]))
    const resolved = new Map((mode === 'plan' ? (plan ?? []) : []).map((p) => [p.id, p]))
    const hasKids = new Set((mode === 'plan' ? (plan ?? []) : []).map((p) => p.parent).filter(Boolean))
    const block = (id: string, type: string, label: string, params: Record<string, unknown>, position: { x: number; y: number }) => ({
      id,
      type: 'block',
      position,
      selected: selected.has(id),
      data: {
        type,
        label,
        params: resolved.get(id)?.params ?? params,
        ...status(id, type, params),
        ...(hasKids.has(id) && { open: !!open[id], toggle: () => (open[id] = !open[id]) }),
      },
    })
    const next: Node<BlockData>[] = graph.nodes.map((n) => block(n.id, n.type, n.label, n.params, n.position))
    const running = new Set(mode === 'run' ? (steps ?? []).filter((x) => x.status === 'running').map((x) => x.node_id) : [])
    const nextEdges: Edge[] = graph.edges.map((e) => ({
      id: e.id,
      source: e.source,
      target: e.target,
      type: 'smoothstep',
      selected: selectedEdges.has(e.id),
      label: edgeLabel(e) || undefined,
      class: e.on === 'failure' || e.on === 'always' ? e.on : undefined,
      animated: running.has(e.source),
      markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16, color: arrow[e.on] ?? arrow.success },
    }))
    const kids = new Map<string, number>()
    for (const c of mode === 'plan' ? (plan ?? []) : []) {
      const at = c.parent && open[c.parent] && pos.get(c.parent)
      if (!at) continue
      const i = kids.get(c.parent) ?? 0
      kids.set(c.parent, i + 1)
      const p = { x: at.x + 280, y: at.y + i * 120 }
      pos.set(c.id, p)
      next.push(block(c.id, c.type, c.label, c.params, p))
      nextEdges.push({
        id: `sub:${c.id}`,
        source: c.parent,
        target: c.id,
        type: 'smoothstep',
          class: 'sub',
        selectable: false,
      })
    }
    nodes = next
    edges = nextEdges
  })

  const emit = (g: Partial<Graph>) => onchange?.({ ...graph, ...g })

  function dragged() {
    const pos = new Map(nodes.map((n) => [n.id, n.position]))
    emit({ nodes: graph.nodes.map((n) => ({ ...n, position: pos.get(n.id) ?? n.position })) })
  }

  function connect(c: Connection) {
    if (c.source === c.target || graph.edges.some((e) => e.source === c.source && e.target === c.target)) return
    let id = `${c.source}-${c.target}`
    while (graph.edges.some((e) => e.id === id)) id += '_'
    emit({ edges: [...graph.edges, { id, source: c.source, target: c.target, on: 'success' }] })
  }

  function remove(d: { nodes: Node[]; edges: Edge[] }) {
    const gone = new Set([...d.nodes.map((n) => n.id), ...d.edges.map((e) => e.id)])
    emit({
      nodes: graph.nodes.filter((n) => !gone.has(n.id)),
      edges: graph.edges.filter((e) => !gone.has(e.id) && !gone.has(e.source) && !gone.has(e.target)),
    })
    onselect?.(null)
  }
</script>

<div class="canvas">
  <SvelteFlow
    bind:nodes
    bind:edges
    {nodeTypes}
    fitView
    forceColorMode="dark"
    nodesDraggable={editable}
    nodesConnectable={editable}
    deleteKey={editable ? ['Backspace', 'Delete'] : null}
    onnodedragstop={dragged}
    onconnect={connect}
    ondelete={remove}
    onnodeclick={({ node }) => onselect?.({ node: node.id })}
    onedgeclick={({ edge }) => !edge.id.startsWith('sub:') && onselect?.({ edge: edge.id })}
    onpaneclick={() => onselect?.(null)}
  >
    <Background gap={22} size={1.2} />
    <Controls showLock={false} />
  </SvelteFlow>
</div>

<style>
  .canvas {
    height: 100%;
    min-height: 420px;
  }
  .canvas :global(.svelte-flow) {
    --xy-background-color: var(--surface);
    --xy-background-pattern-color: #1c2330;
    --xy-edge-stroke: var(--label);
    --xy-edge-stroke-width: 1.5;
    --xy-edge-stroke-selected: var(--accent);
    --xy-connectionline-stroke: var(--accent);
    --xy-connectionline-stroke-width: 1.5;
    --xy-edge-label-background-color: var(--panel);
    --xy-edge-label-color: var(--soft);
    --xy-controls-button-background-color: var(--panel);
    --xy-controls-button-background-color-hover: var(--hover);
    --xy-controls-button-color: var(--soft);
    --xy-controls-button-color-hover: var(--strong);
    --xy-controls-button-border-color: var(--line-strong);
    --xy-controls-box-shadow: 0 6px 18px rgba(0, 0, 0, 0.35);
    --xy-handle-background-color: var(--panel);
    --xy-handle-border-color: var(--label);
    --xy-attribution-background-color: transparent;
  }

  .canvas :global(.svelte-flow__edge .svelte-flow__edge-path) {
    stroke-linecap: round;
  }
  .canvas :global(.svelte-flow__edge.failure .svelte-flow__edge-path) {
    stroke: var(--danger);
    stroke-dasharray: 6 4;
  }
  .canvas :global(.svelte-flow__edge.always .svelte-flow__edge-path) {
    stroke: var(--faint);
  }
  .canvas :global(.svelte-flow__edge.sub .svelte-flow__edge-path) {
    stroke: var(--faint);
    stroke-dasharray: 3 4;
  }
  .canvas :global(.svelte-flow__edge.selected .svelte-flow__edge-path),
  .canvas :global(.svelte-flow__edge:focus-visible .svelte-flow__edge-path) {
    stroke: var(--accent);
    stroke-width: 2.25;
  }
  .canvas :global(.svelte-flow__edge.animated .svelte-flow__edge-path) {
    stroke: var(--info);
  }

  .canvas :global(.svelte-flow__edge-labels) {
    z-index: 1;
  }
  .canvas :global(.svelte-flow__edge-label) {
    padding: 3px 8px;
    border-radius: 999px;
    border: 1px solid var(--line-strong);
    box-shadow: 0 2px 8px rgba(0, 0, 0, 0.4);
    font-family: var(--mono);
    font-size: 11px;
    line-height: 1.3;
    white-space: nowrap;
  }
  .canvas :global(.svelte-flow__edge-label.selected) {
    border-color: var(--accent);
    color: var(--strong);
  }

  .canvas :global(.svelte-flow__controls) {
    border-radius: 8px;
    overflow: hidden;
    border: 1px solid var(--line-strong);
  }
  .canvas :global(.svelte-flow__controls-button) {
    width: 30px;
    height: 30px;
  }
  .canvas :global(.svelte-flow__controls-button:last-child) {
    border-bottom: 0;
  }
  .canvas :global(.svelte-flow__controls-button:focus-visible) {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }
  .canvas :global(.svelte-flow__attribution) {
    padding: 2px 8px;
    font-size: 10px;
  }
  .canvas :global(.svelte-flow__attribution a) {
    color: var(--faint);
  }

  .canvas :global(.svelte-flow__node:focus-visible) {
    outline: none;
  }
  .canvas :global(.svelte-flow__node:focus-visible .block) {
    outline: 2px solid var(--accent);
    outline-offset: 3px;
  }

  .canvas :global(.svelte-flow__handle) {
    width: 10px;
    height: 10px;
    border-width: 2px;
    transition: transform var(--dur-fast) var(--ease-out), background-color var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out);
  }
  .canvas :global(.svelte-flow__handle::after) {
    content: '';
    position: absolute;
    inset: -8px;
    border-radius: 50%;
  }
  .canvas :global(.svelte-flow__handle.source) {
    background: var(--label);
    border-color: var(--panel);
  }
  .canvas :global(.svelte-flow__handle.connectable:hover),
  .canvas :global(.svelte-flow__handle.connectingfrom),
  .canvas :global(.svelte-flow__handle.connectingto) {
    transform: translate(-50%, var(--lift, -50%)) scale(1.35);
    background: var(--accent);
    border-color: var(--accent);
  }
  .canvas :global(.svelte-flow__handle-top) {
    --lift: -50%;
  }
  .canvas :global(.svelte-flow__handle-bottom) {
    --lift: 50%;
  }
  .canvas :global(.svelte-flow__handle:not(.connectable)) {
    opacity: 0.6;
  }

  .canvas :global(.block) {
    --state: transparent;
    width: 248px;
    padding: 10px 12px 11px;
    border-radius: 10px;
    background: var(--panel);
    border: 1px solid var(--line-strong);
    box-shadow: 0 4px 14px rgba(0, 0, 0, 0.3);
    color: var(--text);
    font-size: 12px;
    display: flex;
    flex-direction: column;
    gap: 6px;
    transition: border-color var(--dur) var(--ease-out), box-shadow var(--dur) var(--ease-out), opacity var(--dur) var(--ease-out);
  }
  .canvas :global(.svelte-flow__node:hover .block) {
    border-color: var(--input-line);
  }
  .canvas :global(.block[data-status]) {
    border-color: color-mix(in srgb, var(--state) 45%, var(--line-strong));
  }
  .canvas :global(.block.selected),
  .canvas :global(.svelte-flow__node:hover .block.selected) {
    border-color: var(--accent);
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent) 22%, transparent), 0 6px 18px rgba(0, 0, 0, 0.4);
  }
  .canvas :global(.block-head) {
    display: flex;
    align-items: center;
    gap: 9px;
    min-width: 0;
  }
  .canvas :global(.block-icon) {
    width: 28px;
    height: 28px;
    flex: none;
    display: grid;
    place-items: center;
    border-radius: 7px;
    background: color-mix(in srgb, var(--tone) 14%, transparent);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--tone) 24%, transparent);
    color: var(--tone);
  }
  .canvas :global(.block-icon path) {
    fill: none;
    stroke: currentColor;
    stroke-width: 1.5;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
  .canvas :global(.block-title) {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .canvas :global(.block-title b) {
    font-size: 13px;
    font-weight: 600;
    color: var(--strong);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .canvas :global(.block-title small) {
    font-size: 10.5px;
    color: var(--faint);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .canvas :global(.block-sum),
  .canvas :global(.block-note) {
    font-size: 11.5px;
    color: var(--muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .canvas :global(.block-sum) {
    padding: 5px 8px;
    border-radius: 6px;
    background: var(--field);
    color: var(--soft);
  }
  .canvas :global(.block-note) {
    white-space: normal;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    color: var(--label);
  }
  .canvas :global(.block .sm) {
    align-self: flex-start;
    padding: 0;
    height: 22px;
  }

  .canvas :global(.state) {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    height: 20px;
    padding: 0 7px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--state) 14%, transparent);
    color: var(--state);
    font-size: 11px;
    font-weight: 500;
    transition: background-color var(--dur) var(--ease-out), color var(--dur) var(--ease-out);
  }
  .canvas :global(.dot) {
    position: relative;
    width: 7px;
    height: 7px;
    flex: none;
    border-radius: 50%;
    background: currentColor;
  }
  .canvas :global([data-status='pending']),
  .canvas :global([data-status='cancelled']) {
    --state: var(--label);
  }
  .canvas :global([data-status='run']),
  .canvas :global([data-status='succeeded']) {
    --state: var(--on);
  }
  .canvas :global([data-status='running']) {
    --state: var(--info);
  }
  .canvas :global([data-status='waiting']) {
    --state: var(--warn);
  }
  .canvas :global([data-status='failed']),
  .canvas :global([data-status='error']),
  .canvas :global([data-status='invalid']) {
    --state: var(--danger);
  }
  .canvas :global([data-status='pending'] .dot),
  .canvas :global([data-status='cancelled'] .dot) {
    background: transparent;
    box-shadow: inset 0 0 0 1.5px currentColor;
  }
  .canvas :global([data-status='skipped']) {
    --state: var(--faint);
    opacity: 0.6;
    border-style: dashed;
  }
  .canvas :global(.block[data-status='skipped']:not(.selected)) {
    box-shadow: none;
  }
  .canvas :global([data-status='skipped'] .block-icon) {
    filter: grayscale(1);
  }
  .canvas :global([data-status='running'] .dot::after) {
    content: '';
    position: absolute;
    inset: 0;
    border-radius: 50%;
    background: currentColor;
    animation: block-pulse 1.6s var(--ease-out) infinite;
  }
  .canvas :global([data-status='failed'] .block-note),
  .canvas :global([data-status='error'] .block-note),
  .canvas :global([data-status='invalid'] .block-note) {
    color: var(--danger);
  }

  @keyframes -global-block-pulse {
    from {
      transform: scale(1);
      opacity: 0.7;
    }
    to {
      transform: scale(2.8);
      opacity: 0;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .canvas :global([data-status='running'] .dot::after),
    .canvas :global(.svelte-flow__edge.animated .svelte-flow__edge-path) {
      animation: none;
    }
    .canvas :global(.svelte-flow__edge.animated .svelte-flow__edge-path) {
      stroke-dasharray: none;
    }
  }
</style>
