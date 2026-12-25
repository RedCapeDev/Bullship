export const versionAndRegexOperators = [
  { op: 'semver_eq', label: 'version equals' },
  { op: 'semver_gt', label: 'version greater than' },
  { op: 'semver_gte', label: 'version at least' },
  { op: 'semver_lt', label: 'version less than' },
  { op: 'semver_lte', label: 'version at most' },
  { op: 'regex', label: 'matches regex' },
]

export const olderSdkNote =
  'Version and regex operators need the Go SDK of this release; older Go SDKs treat these conditions as not matched.'

export function valueForOperator(op: string, value: unknown): unknown {
  if (op === 'in') return Array.isArray(value) ? value : [value]
  if (keepsTextValue(op) && typeof value !== 'string') return JSON.stringify(value) ?? ''
  return value
}

export function keepsTextValue(op: string): boolean {
  return op === 'contains' || op === 'regex' || op.startsWith('semver_')
}
