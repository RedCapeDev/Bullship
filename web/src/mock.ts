// Mock data for the menu pages; replaced by real API calls later.
export type Table = { columns: string[]; rows: (string | { badge: string; tone: 'on' | 'off' | 'warn' })[][] }

const off = (t = 'OFF') => ({ badge: t, tone: 'off' as const })

export const tables: Record<string, Table> = {
  Segments: {
    columns: ['Name', 'Constraints', 'Used by', 'Created'],
    rows: [
      ['beta-testers', 'userId in [u1, u2, u3]', '2 flags', '2026-09-02'],
      ['eu-customers', 'country in [PL, DE, FR]', '4 flags', '2026-08-14'],
      ['internal', 'email contains @bullship.dev', '1 flag', '2026-07-30'],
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
