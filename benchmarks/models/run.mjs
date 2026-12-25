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
const rounds = clients.length * 2
const iterations = 1000
const n = iterations
const sum = n * (n + 1) / 2
const updates = Math.floor(n / 5)
const updatedIDs = 5 * updates * (updates + 1) / 2
const last = sum + 38 * n + Math.floor(n / 2)
const unchanged = '2000/2001000/0/0/0'
const expected = {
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

function order(round) {
  const offset = round % clients.length
  const sequence = [...clients.slice(offset), ...clients.slice(0, offset)]
  return round < clients.length ? sequence : sequence.reverse()
}

export function verify(data) {
  assert.equal(data.fingerprint, fingerprint, 'Benchmark sources changed. Rerun the comparison.')
  assert.deepEqual(data.versions, versions)
  assert.equal(data.iterations, iterations)
  assert.equal(data.runs.length, rounds * clients.length)
  assert.ok(databases.includes(data.database))
  assert.match(data.engine, engines[data.database].version)
  for (const key of ['cpu', 'arch', 'sqlite', 'date']) assert.ok(data[key]?.trim())
  verifyStatements(data.database, data.statements)
  data.runs.forEach(verifyRun)
}

function verifyRun({ client, round, results }, i) {
  assert.equal(round, Math.floor(i / clients.length))
  assert.equal(client, order(round)[i % clients.length])
  assert.deepEqual(Object.keys(results).sort(), [...operations].sort())
  for (const [op, { ns, allocs, bytes, sum, state }] of Object.entries(results)) {
    const label = `${client} round ${round} ${op}`
    assert.ok(Number.isSafeInteger(ns) && ns > 0, label)
    assert.ok(Number.isSafeInteger(allocs) && allocs > 0, label + ' allocations')
    assert.ok(Number.isSafeInteger(bytes) && bytes >= allocs, label + ' allocated bytes')
    assert.deepEqual([sum, state], expected[op], label)
  }
}

function collect(image, database, network, smoke) {
  const run = (...args) => JSON.parse(docker('run', '--rm', '--network', network, '-e', 'MODEL_ENGINE=' + database, image, ...args))
  const [sqlite, arch] = run('models', 'version')
  const data = { database, date: new Date().toISOString().slice(0, 10), cpu: cpus()[0].model, arch, sqlite,
    versions, fingerprint, iterations, runs: [] }
  data.statements = Object.fromEntries(clients.map(client => [client, run('models', 'trace', client, ...operations)]))
  verifyStatements(data.database, data.statements)
  if (smoke) {
    for (const client of clients) {
      const results = run('models', client, '5', ...operations)
      assert.match(results.find.engine, engines[database].version)
      assert.equal(results.mixed.state, '2000/2001000/1/5/0')
    }
    console.log(database + ' preflight passed')
    return
  }
  for (let round = 0; round < rounds; round++) {
    const ops = round % 2 ? [...operations].reverse() : operations
    for (const client of order(round)) {
      console.log(`${database} round ${round + 1}/${rounds}  ${client}`)
      const results = run('models', client, String(iterations), ...ops)
      for (const sample of Object.values(results)) {
        data.engine ??= sample.engine
        assert.equal(sample.engine, data.engine, 'Database version mismatch')
        delete sample.engine
      }
      const entry = { round, client, results }
      verifyRun(entry, data.runs.length)
      data.runs.push(entry)
    }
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
  if (database === 'sqlite') return collect(image, database, 'none', smoke)
  const postgres = database === 'postgres'
  const env = postgres
    ? ['-e', 'POSTGRES_HOST_AUTH_METHOD=trust']
    : ['-e', 'MYSQL_DATABASE=models', '-e', 'MYSQL_USER=models', '-e', 'MYSQL_PASSWORD=models', '-e', 'MYSQL_RANDOM_ROOT_PASSWORD=yes']
  // Only clients sharing this private network namespace can reach the disposable server.
  const id = docker('run', '--rm', '-d', '--network', 'none', ...env, engines[database].image)
  const stop = () => docker('stop', '-t', '2', id)
  const interrupt = () => { stop(); process.exit(130) }
  process.once('SIGINT', interrupt)
  process.once('SIGTERM', interrupt)
  try {
    const probe = postgres
      ? 'psql -h 127.0.0.1 -U postgres -Atc "SHOW fsync; SHOW synchronous_commit;"'
      : 'MYSQL_PWD="$MYSQL_PASSWORD" ' + database + ' -h 127.0.0.1 -umodels -Nse "SELECT @@innodb_flush_log_at_trx_commit"'
    const settings = docker('exec', id, 'sh', '-ec', `for i in $(seq 1 60); do ${probe} 2>/dev/null && exit 0; sleep 1; done; exit 1`)
    assert.equal(settings, postgres ? 'on\non' : '1')
    return collect(image, database, 'container:' + id, smoke)
  } finally {
    process.off('SIGINT', interrupt)
    process.off('SIGTERM', interrupt)
    stop()
  }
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
