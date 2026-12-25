import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { readFileSync, renameSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cpus } from 'node:os'
import { fileURLToPath } from 'node:url'

const cwd = fileURLToPath(new URL('.', import.meta.url))
const read = file => readFileSync(cwd + file, 'utf8')
const docker = (...args) => execFileSync('docker', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()
const clients = ['raw', 'orm', 'gorm', 'eloquent']
const rounds = 8
const iterations = 1000
const n = iterations
const sum = n * (n + 1) / 2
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
  delete: [n, `${2000-n}/${2001000-sum}/0/0/0`],
}
const operations = Object.keys(expected)
const inputs = ['Dockerfile', 'composer.json', 'composer.lock', 'go.mod', 'go.sum', 'fixture.sql', 'state.sql', 'postgres.sql', 'postgres-state.sql', 'blog/models.go', 'blog/queries_gen.go', 'main.go', 'eloquent.php', 'run.mjs']
const hashInputs = load => createHash('sha256').update(JSON.stringify(inputs.map(load))).digest('hex')
const fingerprint = hashInputs(read)
const version = name => read('go.mod').split('\n').find(line => line.trim().startsWith(name + ' ')).trim().split(' ')[1]
const versions = {
  go: read('Dockerfile').match(/golang:([\d.]+)/)[1],
  orm: version('goforj.dev/orm'),
  gorm: version('gorm.io/gorm'),
  eloquent: JSON.parse(read('composer.lock')).packages.find(p => p.name === 'illuminate/database').version,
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
  if (data.database === 'postgres') assert.match(data.engine, /^16[.]\d+$/)
  else {
    assert.equal(data.database, 'sqlite')
    assert.match(data.engine, / [a-f0-9]{64}$/)
  }
  for (const key of ['cpu', 'php', 'arch', 'sqlite', 'date']) assert.ok(data[key]?.trim())
  data.runs.forEach(verifyRun)
}

function verifyRun({ client, round, results }, i) {
  assert.equal(round, Math.floor(i / clients.length))
  assert.equal(client, order(round)[i % clients.length])
  assert.deepEqual(Object.keys(results).sort(), [...operations].sort())
  for (const [op, { ns, sum, state }] of Object.entries(results)) {
    const label = `${client} round ${round} ${op}`
    assert.ok(Number.isSafeInteger(ns) && ns > 0, label)
    assert.deepEqual([sum, state], expected[op], label)
  }
}

function collect(image, database, network) {
  const run = (...args) => JSON.parse(docker('run', '--rm', '--network', network, '-e', 'MODEL_ENGINE=' + database, image, ...args))
  const [php, sqlite, arch] = run('php', '-r', 'echo json_encode([PHP_VERSION, SQLite3::version()["versionString"], php_uname("m")]);')
  const data = { database, date: new Date().toISOString().slice(0, 10), cpu: cpus()[0].model, arch, php, sqlite,
    versions, fingerprint, iterations, runs: [] }
  for (let round = 0; round < rounds; round++) {
    const ops = round % 2 ? [...operations].reverse() : operations
    for (const client of order(round)) {
      console.log(`${database} round ${round + 1}/${rounds}  ${client}`)
      const command = client === 'eloquent' ? ['php', 'eloquent.php'] : ['models', client]
      const results = run(...command, String(iterations), ...ops)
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

const postgresImage = 'postgres:16-alpine@sha256:38fc304aa5b136f221507ef048367b45c83eb46f171b72bb944de128966a79d6'

function postgres(image) {
  // Only clients sharing this private network namespace can reach the disposable server.
  const id = docker('run', '--rm', '-d', '--network', 'none', '-e', 'POSTGRES_HOST_AUTH_METHOD=trust', postgresImage)
  const stop = () => docker('stop', '-t', '2', id)
  const interrupt = () => { stop(); process.exit(130) }
  process.once('SIGINT', interrupt)
  process.once('SIGTERM', interrupt)
  try {
    docker('exec', id, 'sh', '-ec', 'for i in $(seq 1 60); do pg_isready -h 127.0.0.1 -U postgres && exit 0; sleep 1; done; exit 1')
    const settings = docker('exec', id, 'psql', '-U', 'postgres', '-Atc', 'SHOW fsync; SHOW synchronous_commit;')
    assert.equal(settings, 'on\non')
    return collect(image, 'postgres', 'container:' + id)
  } finally {
    process.off('SIGINT', interrupt)
    process.off('SIGTERM', interrupt)
    stop()
  }
}

function main([mode, path, extra]) {
  const update = mode === '--update'
  assert.ok(!extra && (update || mode === '--check' || (!mode && !path)), 'Usage: node run.mjs [--update [docs-root] | --check [results.json]]')
  if (mode === '--check') {
    const snapshot = JSON.parse(readFileSync(path ?? cwd + 'results.json', 'utf8'))
    for (const database of ['postgres', 'sqlite']) {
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
  const committed = hashInputs(file => git('show', revision + ':benchmarks/models/' + file))
  assert.equal(fingerprint, committed, 'Commit benchmark inputs before recording results.')
  const image = docker('build', '-q', '.')
  const data = { revision, postgres: postgres(image), sqlite: collect(image, 'sqlite', 'none') }
  assert.equal(hashInputs(read), fingerprint, 'Benchmark inputs changed during the run.')
  const temp = output + '.' + process.pid
  writeFileSync(temp, JSON.stringify(data, null, 2) + '\n')
  renameSync(temp, output)
  console.log('Wrote ' + output)
}

if (import.meta.main) {
  main(process.argv.slice(2))
  console.log(`Verified all ${2 * rounds * clients.length * operations.length} samples.`)
}
