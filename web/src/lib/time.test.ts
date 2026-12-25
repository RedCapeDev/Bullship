import assert from 'node:assert/strict'
import test from 'node:test'
import { localInput } from './time.ts'

test('local input next to a daylight saving change', () => {
  process.env.TZ = 'America/New_York'
  assert.equal(localInput(new Date('2026-03-08T08:00:00Z')), '2026-03-08T04:00')
  assert.equal(localInput(new Date('2026-11-01T09:00:00Z')), '2026-11-01T04:00')
})
