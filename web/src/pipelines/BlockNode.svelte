<script lang="ts" module>
  export type BlockData = {
    type: string
    label: string
    params: Record<string, unknown>
    status?: string
    note?: string
    open?: boolean
    toggle?: () => void
  }
</script>

<script lang="ts">
  import { Handle, Position, type Node, type NodeProps } from '@xyflow/svelte'
  import { blocks, groupLook } from './blocks'
  import { fadeIn } from '../motion'

  let { data, selected }: NodeProps<Node<BlockData>> = $props()
  const summary = $derived(blocks[data.type]?.summary(data.params ?? {}) ?? '')
  const look = $derived(groupLook[blocks[data.type]?.group ?? ''] ?? groupLook.Flow)
  const name = $derived(data.label || blocks[data.type]?.label || data.type)
  const state = $derived(data.status === 'run' ? 'will run' : data.status)
</script>

<div class="block" class:selected data-status={data.status} style:--tone={look.tone}>
  {#if data.type !== 'start'}<Handle type="target" position={Position.Top} />{/if}
  <div class="block-head">
    <span class="block-icon" aria-hidden="true">
      <svg viewBox="0 0 16 16" width="14" height="14"><path d={look.icon} /></svg>
    </span>
    <span class="block-title">
      <b title={name}>{name}</b>
      <small class="mono">{data.type}</small>
    </span>
    {#key data.status}
      {#if data.status}
        <span class="state" role="img" aria-label="Status: {state}" title={state} in:fadeIn><i class="dot"></i>{state}</span>
      {/if}
    {/key}
  </div>
  {#if summary}<div class="block-sum mono" title={summary}>{summary}</div>{/if}
  {#if data.note}<div class="block-note" title={data.note}>{data.note}</div>{/if}
  {#if data.toggle}
    <button class="sm nodrag" type="button" onclick={data.toggle}>{data.open ? 'Hide steps' : 'Show steps'}</button>
  {/if}
  <Handle type="source" position={Position.Bottom} />
</div>
