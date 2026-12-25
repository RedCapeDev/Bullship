import type { State } from '../api'

export type DiffRow = {
  path: string
  kind: 'added' | 'removed' | 'changed'
  before?: unknown
  after?: unknown
}

function isContainer(value: unknown): value is Record<string, unknown> | unknown[] {
  return value !== null && typeof value === 'object'
}

function sameShape(left: unknown, right: unknown): boolean {
  if (Array.isArray(left) !== Array.isArray(right)) return false
  if (isContainer(left) !== isContainer(right)) return false
  return true
}

function appendLeaves(value: unknown, path: string, kind: 'added' | 'removed', rows: DiffRow[]): void {
  if (Array.isArray(value) && value.length > 0) {
    value.forEach((item, index) => appendLeaves(item, `${path}[${index}]`, kind, rows))
    return
  }
  if (value !== null && typeof value === 'object' && Object.keys(value).length > 0) {
    for (const key of Object.keys(value).sort()) {
      appendLeaves((value as Record<string, unknown>)[key], path ? `${path}.${key}` : key, kind, rows)
    }
    return
  }
  rows.push(kind === 'added' ? { path: path || '$', kind, after: value } : { path: path || '$', kind, before: value })
}

function visit(before: unknown, after: unknown, path: string, rows: DiffRow[]): void {
  if (Object.is(before, after)) return

  if (before == null) {
    appendLeaves(after, path, 'added', rows)
    return
  }
  if (after == null) {
    appendLeaves(before, path, 'removed', rows)
    return
  }
  if (!sameShape(before, after)) {
    rows.push({ path: path || '$', kind: 'changed', before, after })
    return
  }
  if (Array.isArray(before) && Array.isArray(after)) {
    const length = Math.max(before.length, after.length)
    for (let index = 0; index < length; index++) {
      const itemPath = `${path}[${index}]`
      if (index >= before.length) appendLeaves(after[index], itemPath, 'added', rows)
      else if (index >= after.length) appendLeaves(before[index], itemPath, 'removed', rows)
      else visit(before[index], after[index], itemPath, rows)
    }
    return
  }
  if (typeof before === 'object' && typeof after === 'object') {
    const left = before as Record<string, unknown>
    const right = after as Record<string, unknown>
    const keys = [...new Set([...Object.keys(left), ...Object.keys(right)])].sort()
    for (const key of keys) {
      const keyPath = path ? `${path}.${key}` : key
      if (!Object.hasOwn(right, key)) appendLeaves(left[key], keyPath, 'removed', rows)
      else if (!Object.hasOwn(left, key)) appendLeaves(right[key], keyPath, 'added', rows)
      else visit(left[key], right[key], keyPath, rows)
    }
    return
  }
  rows.push({ path: path || '$', kind: 'changed', before, after })
}

export function stateContent(state?: State) {
  return state && { enabled: state.enabled, default: state.default, rules: state.rules ?? [] }
}

export function diffJSON(before: unknown, after: unknown): DiffRow[] {
  const rows: DiffRow[] = []
  visit(before, after, '', rows)
  return rows
}
