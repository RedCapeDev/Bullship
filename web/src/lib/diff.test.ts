import assert from 'node:assert/strict'
import test from 'node:test'
import { diffJSON } from './diff.ts'

test('changed leaf', () => assert.deepStrictEqual(
  diffJSON({ a: 1, b: { c: 2 } }, { a: 1, b: { c: 3 } }),
  [{ path: 'b.c', kind: 'changed', before: 2, after: 3 }],
))

test('added and removed keys are sorted', () => assert.deepStrictEqual(
  diffJSON({ a: 1 }, { b: 2 }),
  [{ path: 'a', kind: 'removed', before: 1 }, { path: 'b', kind: 'added', after: 2 }],
))

test('array growth', () => assert.deepStrictEqual(
  diffJSON({ r: [1, 2] }, { r: [1, 2, 3] }),
  [{ path: 'r[2]', kind: 'added', after: 3 }],
))

test('null before expands to leaves', () => assert.deepStrictEqual(
  diffJSON(null, { a: { b: 1 } }),
  [{ path: 'a.b', kind: 'added', after: 1 }],
))

test('null after removes leaves', () => assert.deepStrictEqual(
  diffJSON({ a: 1 }, null),
  [{ path: 'a', kind: 'removed', before: 1 }],
))

test('equal values', () => assert.deepStrictEqual(
  diffJSON({ a: [1, { b: 2 }] }, { a: [1, { b: 2 }] }),
  [],
))

test('type change is one row', () => assert.deepStrictEqual(
  diffJSON({ a: { b: 1 } }, { a: 5 }),
  [{ path: 'a', kind: 'changed', before: { b: 1 }, after: 5 }],
))

test('empty containers are not hidden', () => {
  assert.deepStrictEqual(diffJSON({ rules: [] }, { rules: [{ conditions: [], value: {} }] }), [
    { path: 'rules[0].conditions', kind: 'added', after: [] },
    { path: 'rules[0].value', kind: 'added', after: {} },
  ])
  assert.deepStrictEqual(diffJSON({ a: null }, { a: [] }), [{ path: 'a', kind: 'added', after: [] }])
  assert.deepStrictEqual(diffJSON({ a: {} }, { a: null }), [{ path: 'a', kind: 'removed', before: {} }])
})
