// Mock data for the menu pages; replaced by real API calls later.
export type Table = { columns: string[]; rows: (string | { badge: string; tone: 'on' | 'off' | 'warn' })[][] }

const on = (t = 'ON') => ({ badge: t, tone: 'on' as const })
const off = (t = 'OFF') => ({ badge: t, tone: 'off' as const })
const warn = (t: string) => ({ badge: t, tone: 'warn' as const })

export const tables: Record<string, Table> = {
  Flags: {
    columns: ['Name', 'Type', 'Production', 'Staging', 'Strategies', 'Updated'],
    rows: [
      ['new-checkout', 'release', on(), on(), 'gradual rollout 25%', '2 hours ago'],
      ['dark-mode', 'release', on(), off(), 'default', 'yesterday'],
      ['max-upload-mb', 'config', on('50'), on('10'), 'country in [PL, DE]', '3 days ago'],
      ['beta-dashboard', 'experiment', off(), on(), 'segment: beta-testers', '1 week ago'],
      ['legacy-export', 'kill switch', on(), on(), 'default', '2 weeks ago'],
    ],
  },
  Segments: {
    columns: ['Name', 'Constraints', 'Used by', 'Created'],
    rows: [
      ['beta-testers', 'userId in [u1, u2, u3]', '2 flags', '2026-09-02'],
      ['eu-customers', 'country in [PL, DE, FR]', '4 flags', '2026-08-14'],
      ['internal', 'email contains @bullship.dev', '1 flag', '2026-07-30'],
    ],
  },
  Environments: {
    columns: ['Name', 'Type', 'Flags enabled', 'API keys', 'Status'],
    rows: [
      ['production', 'production', '3 / 5', '2', on('active')],
      ['staging', 'development', '3 / 5', '1', on('active')],
      ['sandbox', 'development', '0 / 5', '0', off('disabled')],
    ],
  },
  'API keys': {
    columns: ['Name', 'Type', 'Environment', 'Last used', 'Status'],
    rows: [
      ['backend-prod', 'server', 'production', '1 minute ago', on('active')],
      ['frontend-prod', 'client', 'production', '5 minutes ago', on('active')],
      ['ci-staging', 'server', 'staging', '2 days ago', warn('stale')],
      ['old-integration', 'server', 'staging', '3 months ago', off('revoked')],
    ],
  },
  Settings: {
    columns: ['Setting', 'Value', 'Description'],
    rows: [
      ['Instance name', 'Bullship', 'Shown in the header and emails'],
      ['Default environment', 'production', 'Used when no environment is given'],
      ['Audit log retention', '90 days', 'Older events are deleted'],
      ['Require change approval', off('off'), 'Protect production changes with a review'],
    ],
  },
}

export const playground = {
  flag: 'new-checkout',
  context: '{\n  "userId": "u42",\n  "country": "PL",\n  "plan": "pro"\n}',
  result: { value: true, reason: 'rule:0 (country in [PL, DE])' },
}
