import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { implementation } from './examples.mjs'
import { verifyStatements } from './run.mjs'

const clients = ['raw', 'orm', 'gorm', 'laravel', 'bun', 'ent']
const statements = {
  find: ['SELECT id'], count: ['SELECT count(*)'], list: ['SELECT *'],
  related: ['SELECT posts', 'SELECT comments'],
  nested: ['SELECT blogs', 'SELECT posts', 'SELECT comments'],
  insert: ['INSERT INTO posts'], update: ['UPDATE posts'], delete: ['DELETE FROM posts'],
  mixed: ['SELECT 1', 'SELECT 2', 'SELECT 3', 'SELECT 4', 'UPDATE posts'],
}

test('preflight catches an extra SQL query, a missing child query and incorrect mixed writes', () => {
  const trace = Object.fromEntries(clients.map(c => [c, structuredClone(statements)]))
  verifyStatements('sqlite', trace)
  assert.throws(() => verifyStatements('mysql', trace), /laravel\/insert/)
  trace.laravel.insert.push('select posts')
  verifyStatements('mysql', trace)
  verifyStatements('mariadb', trace)
  assert.throws(() => verifyStatements('postgres', trace), /laravel\/insert/)
  trace.bun.mixed[4] = 'SELECT 5'
  assert.throws(() => verifyStatements('mysql', trace), /bun\/mixed/)
  trace.ent.nested.pop()
  trace.bun.mixed[4] = 'UPDATE posts'
  assert.throws(() => verifyStatements('mysql', trace), /ent\/nested/)
})

test('every displayed implementation comes from its executable workload', () => {
  const read = file => readFileSync(new URL(file, import.meta.url), 'utf8')
  for (const client of clients) {
    for (const op of Object.keys(statements)) {
      const code = implementation(read, client, op)
      assert.match(code, /return /, client + '/' + op)
      assert.doesNotMatch(code, /^case /m)
    }
  }
  assert.match(implementation(read, 'orm', 'nested'), /WithPosts/)
  assert.match(implementation(read, 'ent', 'related'), /WithComments/)
  assert.throws(() => implementation(read, 'gorm', 'missing'), /Missing workload/)
})
