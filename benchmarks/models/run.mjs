import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { implementation } from './examples.mjs'
import { readdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cpus } from 'node:os'
import { fileURLToPath } from 'node:url'

const cwd = fileURLToPath(new URL('.', import.meta.url))
const read = file => readFileSync(cwd + file, 'utf8')
const docker = (...args) => execFileSync('docker', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()
const clients = ['raw', 'orm', 'gorm', 'laravel', 'bun', 'ent']
const rounds = clients.length * 4
const schedule = 'workload-first-v1'
const iterations = 1000

function expectedResults(n) {
  const sum = n * (n + 1) / 2
  const updates = Math.floor(n / 5)
  const updatedIDs = 5 * updates * (updates + 1) / 2
  const last = sum + 38 * n + Math.floor(n / 2)
  const unchanged = '2000/2001000/0/0/0'
  return {
    find: [sum, unchanged],
    list: [last, unchanged],
    related: [last + 2 * n, unchanged],
    nested: [Array.from({ length: n }, (_, i) => i % 100 + 1 + 20 + 2).reduce((a, b) => a + b, 0), unchanged],
    count: [1000 * n, unchanged],
    insert: [2000 * n + sum, `${2000+n}/${2001000+2000*n+sum}/0/0/${n}`],
    update: [n, `2000/2001000/${n}/${sum}/0`],
    mixed: [sum - updatedIDs + updates, `2000/2001000/${updates}/${updatedIDs}/0`],
    delete: [n, `${2000-n}/${2001000-sum}/0/0/0`],
  }
}

const expected = expectedResults(iterations)
const operations = Object.keys(expected)
const inputs = ['Dockerfile', 'go.mod', 'go.sum', 'fixture.sql', 'state.sql', 'postgres.sql', 'postgres-state.sql', 'mysql.sql', 'mysql-state.sql', 'blog/models.go', 'blog/queries_gen.go', 'main.go', 'laravel.go', 'bun.go', 'ent.go', 'trace.go', 'examples.mjs', 'run.mjs',
  ...readdirSync(cwd + 'ent', { recursive: true }).filter(name => name.endsWith('.go')).sort().map(name => 'ent/' + name),
]
const hashInputs = load => createHash('sha256').update(JSON.stringify(inputs.map(load))).digest('hex')
const fingerprint = hashInputs(read)
const version = name => read('go.mod').split('\n').find(line => line.trim().startsWith(name + ' ')).trim().split(' ')[1]
const versions = {
  go: read('Dockerfile').match(/golang:([\d.]+)/)[1],
  orm: version('goforj.dev/orm'),
  gorm: version('gorm.io/gorm'),
  laravel: version('go.laravel.com'),
  bun: version('github.com/uptrace/bun'),
  ent: version('entgo.io/ent'),
}

const examples = Object.fromEntries(clients.map(client => [client,
  Object.fromEntries(operations.map(op => [op, implementation(read, client, op)])),
]))

export function verifyStatements(database, statements) {
  for (const client of clients) {
    for (const op of operations) {
      const queries = statements[client][op]
      const readBack = client === 'laravel' && op === 'insert' && ['mysql', 'mariadb'].includes(database)
      const count = readBack ? 2 : ({ related: 2, nested: 3, mixed: 5 }[op] ?? 1)
      assert.equal(queries.length, count, client + '/' + op + ' statement count')
      queries.forEach((sql, index) => {
        const verb = readBack && index === 1 ? 'SELECT'
          : op === 'mixed' && index === 4 ? 'UPDATE'
          : ['insert', 'update', 'delete'].includes(op) ? op.toUpperCase() : 'SELECT'
        assert.match(sql, new RegExp('^' + verb + '\\b', 'i'), client + '/' + op + ' SQL')
      })
    }
  }
}

// The five successive differences modulo six are 1, 4, 3, 2 and 5.
// Shifting this row puts each client after every other client once per six rounds.
export function clientOrder(round, op) {
  const workload = operations.indexOf(op)
  assert.ok(workload >= 0, 'Unknown workload ' + op)
  const offset = round + workload
  return [0, 1, 5, 2, 4, 3].map(index => clients[(index + offset) % clients.length])
}

function workloadOrder(round) {
  // Flip the starting direction each cycle so every position sees both directions.
  const cycle = Math.floor(round / clients.length)
  return (round + cycle) % 2 ? [...operations].reverse() : operations
}

export function verify(data) {
  assert.equal(data.fingerprint, fingerprint, 'Benchmark sources changed. Rerun the comparison.')
  assert.deepEqual(data.versions, versions)
  assert.equal(data.iterations, iterations)
  assert.equal(data.schedule, schedule)
  assert.equal(data.runs.length, rounds * clients.length)
  assert.ok(databases.includes(data.database))
  assert.match(data.engine, engines[data.database].version)
  for (const key of ['cpu', 'arch', 'sqlite', 'date']) assert.ok(data[key]?.trim())
  verifyStatements(data.database, data.statements)
  data.runs.forEach((entry, index) => verifyRun(entry, index, expected))
}

function verifyRun({ client, round, results }, i, checks) {
  assert.equal(round, Math.floor(i / clients.length))
  assert.equal(client, clients[i % clients.length])
  assert.deepEqual(Object.keys(results), workloadOrder(round))
  for (const [op, { ns, allocs, bytes, sum, state }] of Object.entries(results)) {
    const label = `${client} round ${round} ${op}`
    assert.equal(results[op].position, clientOrder(round, op).indexOf(client), label + ' client order')
    assert.ok(Number.isSafeInteger(ns) && ns > 0, label)
    assert.ok(Number.isSafeInteger(allocs) && allocs > 0, label + ' allocations')
    assert.ok(Number.isSafeInteger(bytes) && bytes >= allocs, label + ' allocated bytes')
    assert.deepEqual([sum, state], checks[op], label)
  }
}

// Run a separate process per sample inside the engine’s shared client container.
// Positional arguments keep client names out of the shell program.
function measureWorkload(exec, op, sequence, count) {
  const lines = exec(
    'sh', '-ec', 'op=$1; n=$2; shift 2; for client do printf "%s " "$client"; models "$client" "$n" "$op"; done',
    'measure', op, String(count), ...sequence).split('\n')
  assert.equal(lines.length, sequence.length, op + ' sample count')
  return lines.map(line => {
    const boundary = line.indexOf(' ')
    const result = JSON.parse(line.slice(boundary + 1))
    assert.deepEqual(Object.keys(result), [op])
    return { client: line.slice(0, boundary), sample: result[op] }
  })
}

export function collectRound(data, round, measure) {
  const entries = new Map(clients.map(client => [client, { round, client, results: {} }]))
  for (const op of workloadOrder(round)) {
    const sequence = clientOrder(round, op)
    const samples = measure(op, [...sequence])
    assert.deepEqual(samples.map(row => row.client), sequence, op + ' client order')
    samples.forEach(({ client, sample }, position) => {
      const { engine, ...metrics } = sample
      assert.match(engine, engines[data.database].version)
      data.engine ??= engine
      assert.equal(engine, data.engine, 'Database version mismatch')
      entries.get(client).results[op] = { ...metrics, position }
    })
  }
  const runs = [...entries.values()]
  const checks = expectedResults(data.iterations)
  runs.forEach((entry, index) => verifyRun(entry, data.runs.length + index, checks))
  data.runs.push(...runs)
}

// Nested containers must stop in reverse order, including on process.exit.
function withContainer(args, work, command) {
  const id = command('run', '--rm', '-d', '--network', ...args)
  const stop = () => command('stop', '-t', '2', id)
  const stopOnExit = () => {
    try {
      stop()
    } catch (error) {
      // An unavailable client must not prevent the server's exit listener.
      console.error('Could not stop benchmark container', id, error.message)
    }
  }
  const interrupt = () => process.exit(130)
  process.prependOnceListener('exit', stopOnExit)
  process.once('SIGINT', interrupt)
  process.once('SIGTERM', interrupt)
  try {
    return work(id)
  } finally {
    process.off('SIGINT', interrupt)
    process.off('SIGTERM', interrupt)
    process.off('exit', stopOnExit)
    stop()
  }
}

// Keep container filesystem setup out of the workload rotation. Each exec
// still starts fresh processes, so clients share no Go state or connections.
export function withClientContainer(image, database, network, collect, command = docker) {
  const args = [network, '-e', 'MODEL_ENGINE=' + database, image, 'sleep', 'infinity']
  return withContainer(args, id => collect((...args) => command('exec', id, ...args)), command)
}

function collect(exec, database, smoke) {
  const run = (...args) => JSON.parse(exec(...args))
  const [sqlite, arch] = run('models', 'version')
  const data = { database, date: new Date().toISOString().slice(0, 10), cpu: cpus()[0].model, arch, sqlite,
    versions, fingerprint, schedule, iterations: smoke ? 5 : iterations, runs: [] }
  data.statements = Object.fromEntries(clients.map(client => [client, run('models', 'trace', client, ...operations)]))
  verifyStatements(data.database, data.statements)
  for (let round = 0; round < (smoke ? 1 : rounds); round++) {
    collectRound(data, round, (op, sequence) => {
      if (!smoke) console.log(`${database} round ${round + 1}/${rounds}  ${op}`)
      return measureWorkload(exec, op, sequence, data.iterations)
    })
  }
  if (smoke) {
    console.log(database + ' preflight passed')
    return
  }
  verify(data)
  return data
}

const engines = {
  postgres: {
    image: 'postgres:16-alpine@sha256:38fc304aa5b136f221507ef048367b45c83eb46f171b72bb944de128966a79d6',
    version: /^16[.]\d+$/,
  },
  mysql: {
    image: 'mysql:8.4@sha256:32e5836cf9530d670b55a27114f647c7d6bca27efacb87b47f83b41e7362c378',
    version: /^8[.]4[.]\d+$/,
  },
  mariadb: {
    image: 'mariadb:11.8@sha256:f9c8e1499321d4fef75cd16828bfa6e64a108710ab50c27a27e27812f22afc24',
    version: /^11[.]8[.]\d+-MariaDB/,
  },
  sqlite: { version: / [a-f0-9]{64}$/ },
}
const databases = Object.keys(engines)

function measure(image, database, smoke) {
  const run = network => withClientContainer(image, database, network, exec => collect(exec, database, smoke))
  if (database === 'sqlite') return run('none')
  const postgres = database === 'postgres'
  const env = postgres
    ? ['-e', 'POSTGRES_HOST_AUTH_METHOD=trust']
    : ['-e', 'MYSQL_DATABASE=models', '-e', 'MYSQL_USER=models', '-e', 'MYSQL_PASSWORD=models', '-e', 'MYSQL_RANDOM_ROOT_PASSWORD=yes']
  // Only clients sharing this private network namespace can reach the disposable server.
  return withContainer(['none', ...env, engines[database].image], id => {
    const probe = postgres
      ? 'psql -h 127.0.0.1 -U postgres -Atc "SHOW fsync; SHOW synchronous_commit;"'
      : 'MYSQL_PWD="$MYSQL_PASSWORD" ' + database + ' -h 127.0.0.1 -umodels -Nse "SELECT @@innodb_flush_log_at_trx_commit"'
    const settings = docker('exec', id, 'sh', '-ec', `for i in $(seq 1 60); do ${probe} 2>/dev/null && exit 0; sleep 1; done; exit 1`)
    assert.equal(settings, postgres ? 'on\non' : '1')
    return run('container:' + id)
  }, docker)
}

function main([mode, path, extra]) {
  if (mode === '--smoke') {
    assert.ok(!path && !extra, 'Usage: node run.mjs --smoke')
    const image = docker('build', '-q', '.')
    for (const database of databases) measure(image, database, true)
    return
  }
  const update = mode === '--update'
  assert.ok(!extra && (update || mode === '--check' || (!mode && !path)), 'Usage: node run.mjs [--smoke | --update [docs-root] | --check [results.json]]')
  if (mode === '--check') {
    const snapshot = JSON.parse(readFileSync(path ?? cwd + 'results.json', 'utf8'))
    assert.deepEqual(snapshot.examples, examples)
    for (const database of databases) {
      assert.equal(snapshot[database].database, database)
      verify(snapshot[database])
    }
    return
  }
  const docs = path ?? resolve(cwd, '../../../goforj-docs')
  const output = update ? resolve(docs, 'benchmarks/models/results.json') : cwd + 'results.json'
  if (update) readFileSync(resolve(docs, 'benchmarks/models/charts.mjs'))
  const git = (...args) => execFileSync('git', args, { cwd, encoding: 'utf8' })
  const revision = git('rev-parse', 'HEAD').trim()
  const generated = git('ls-tree', '-r', '--name-only', revision, '--', 'ent').trim().split('\n').filter(name => name.endsWith('.go')).sort()
  assert.deepEqual(inputs.filter(name => name.startsWith('ent/')), generated)
  const committed = hashInputs(file => git('show', revision + ':benchmarks/models/' + file))
  assert.equal(fingerprint, committed, 'Commit benchmark inputs before recording results.')
  const image = docker('build', '-q', '.')
  const data = { revision, examples }
  for (const database of databases) data[database] = measure(image, database)
  assert.equal(hashInputs(read), fingerprint, 'Benchmark inputs changed during the run.')
  const temp = output + '.' + process.pid
  writeFileSync(temp, JSON.stringify(data, null, 2) + '\n')
  renameSync(temp, output)
  console.log('Wrote ' + output)
}

if (import.meta.main) {
  main(process.argv.slice(2))
  if (process.argv[2] !== '--smoke') console.log(`Verified all ${databases.length * rounds * clients.length * operations.length} samples.`)
}
