import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { implementation } from './examples.mjs'
import { clientOrder, collectRound, verifyStatements, withClientContainer } from './run.mjs'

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

test('each workload balances all positions and all 30 directed neighbors in each six-round cycle', () => {
  for (const op of Object.keys(statements)) {
    for (let start = 0; start < 24; start += clients.length) {
      const orders = clients.map((_, i) => clientOrder(start + i, op))
      const neighbors = new Set()
      for (const order of orders) {
        assert.deepEqual([...order].sort(), [...clients].sort())
        for (let i = 1; i < order.length; i++) neighbors.add(order[i - 1] + '/' + order[i])
      }
      for (let i = 0; i < clients.length; i++) {
        assert.deepEqual(orders.map(order => order[i]).sort(), [...clients].sort())
      }
      assert.equal(neighbors.size, 30)
    }
  }
  assert.throws(() => clientOrder(0, 'unknown'), /Unknown workload/)
})

const unchanged = '2000/2001000/0/0/0'
const smoke = {
  find: [15, unchanged], list: [207, unchanged], related: [217, unchanged],
  nested: [125, unchanged], count: [5000, unchanged],
  insert: [10015, '2005/2011015/0/0/5'], update: [5, '2000/2001000/5/15/0'],
  mixed: [11, '2000/2001000/1/5/0'], delete: [5, '1995/2000985/0/0/0'],
}

function samples(op, sequence) {
  const [sum, state] = smoke[op]
  return sequence.map(client => ({
    client,
    sample: { engine: '16.16', ns: clients.indexOf(client) + 1, allocs: 2, bytes: 8, sum, state },
  }))
}

test('a round compares one workload at a time and records the actual client position', () => {
  const data = { database: 'postgres', iterations: 5, runs: [] }
  const observed = []
  for (let round = 0; round < 24; round++) {
    collectRound(data, round, (op, sequence) => {
      observed.push(op)
      return samples(op, sequence)
    })
  }
  assert.equal(data.runs.length, 144)
  assert.deepEqual(observed.slice(0, 18), [...Object.keys(smoke), ...Object.keys(smoke).reverse()])
  for (const client of clients) {
    const runs = data.runs.filter(entry => entry.client === client)
    for (const op of Object.keys(smoke)) {
      for (let position = 0; position < clients.length; position++) {
        const atPosition = runs.filter(entry => entry.results[op].position === position)
        assert.equal(atPosition.length, 4)
        assert.equal(atPosition.filter(entry => Object.keys(entry.results)[0] === 'find').length, 2)
      }
    }
  }
  for (const { round, client, results } of data.runs) {
    for (const [op, sample] of Object.entries(results)) {
      assert.equal(clientOrder(round, op)[sample.position], client)
      assert.equal(sample.ns, clients.indexOf(client) + 1)
    }
  }
})

test('a partial, misordered or invalid round cannot enter the results', () => {
  for (const corrupt of [
    rows => rows.pop(),
    rows => rows.reverse(),
    rows => { rows[1].client = rows[0].client },
    rows => { rows[1].sample.engine = '16.15' },
    rows => { rows[1].sample.sum++ },
    rows => { rows[1].sample.state = 'wrong' },
    rows => { rows[1].sample.ns = 0 },
  ]) {
    const data = { database: 'postgres', iterations: 5, runs: [] }
    assert.throws(() => collectRound(data, 0, (op, sequence) => {
      const rows = samples(op, sequence)
      if (op === 'delete') corrupt(rows)
      return rows
    }))
    assert.deepEqual(data.runs, [])
  }
})

test('the engine reuses one client container while each command starts a new process', () => {
  const calls = []
  const command = (...args) => {
    calls.push(args)
    return args[0] === 'run' ? 'worker' : 'result'
  }
  const result = withClientContainer('image', 'postgres', 'container:db', exec => {
    exec('models', 'version')
    return exec('models', 'orm', '1000', 'update')
  }, command)
  assert.equal(result, 'result')
  assert.deepEqual(calls, [
    ['run', '--rm', '-d', '--network', 'container:db', '-e', 'MODEL_ENGINE=postgres', 'image', 'sleep', 'infinity'],
    ['exec', 'worker', 'models', 'version'],
    ['exec', 'worker', 'models', 'orm', '1000', 'update'],
    ['stop', '-t', '2', 'worker'],
  ])
})

test('a failed client command cleans up the isolated SQLite worker', () => {
  const calls = []
  const command = (...args) => {
    calls.push(args)
    if (args[0] === 'exec') throw new Error('failed sample')
    return 'worker'
  }
  assert.throws(() => withClientContainer('image', 'sqlite', 'none', exec => exec('models'), command), /failed sample/)
  assert.equal(calls[0][4], 'none')
  assert.deepEqual(calls.at(-1), ['stop', '-t', '2', 'worker'])
})

test('interrupting a nested run stops the client before the server', () => {
  for (const [signal, failed] of [['SIGINT', false], ['SIGTERM', false], ['SIGINT', true]]) {
    const child = spawnSync(process.execPath, ['--input-type=module', '-e', `
      import { withClientContainer } from './run.mjs'
      const command = (...args) => {
        if (args[0] === 'stop') {
          console.log(args.at(-1))
          if (${failed} && args.at(-1) === 'worker') throw new Error('already removed')
        }
        return args[7]
      }
      withClientContainer('server', 'postgres', 'none', () =>
        withClientContainer('worker', 'postgres', 'container:server', () =>
          process.emit('${signal}'), command), command)
    `], { cwd: new URL('.', import.meta.url), encoding: 'utf8' })
    assert.equal(child.status, 130, child.stderr)
    if (failed) assert.match(child.stderr, /worker already removed/)
    else assert.equal(child.stderr, '')
    assert.equal(child.stdout, 'worker\nserver\n')
  }
})
