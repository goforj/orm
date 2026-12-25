// Extract the executed switch branches so examples change with the benchmark clients.
export function implementation(read, client, op) {
  if (op === 'mixed') {
    const cycle = read('main.go').split('func mixed(fn run) run {')[1].split('\n}')[0]
    return [dedent(cycle), ...['find', 'update'].map(key => '// ' + key + '\n' + implementation(read, client, key))].join('\n\n')
  }
  const [file, name] = {
    raw: ['main', 'raw'], orm: ['main', 'native'], gorm: ['main', 'gormClient'],
    bun: ['bun', 'bunClient'], ent: ['ent', 'entClient'], laravel: ['laravel', 'laravelClient'],
  }[client]
  const source = read(file + '.go').split('func ' + name + '(')[1].split('\n}')[0]
  if (client === 'orm' && op === 'nested') {
    return dedent(source.split('if op == "nested" {')[1].split('\n\t\t}')[0])
  }
  const lines = source.split('\n')
  const start = lines.findIndex(line => line.startsWith('\t\tcase ') && line.includes('"' + op + '"'))
  if (start < 0) throw new Error('Missing workload ' + client + '/' + op)
  const end = lines.findIndex((line, i) => i > start && /^\t\t(case |})/.test(line))
  if (end < 0) throw new Error('Unterminated workload ' + client + '/' + op)
  const body = dedent(lines.slice(start + 1, end).join('\n'))
  if (client !== 'orm') return body
  const setup = lines.filter(line => line.startsWith('\t\tq := ') || (line.startsWith('\t\tp := ') && body.includes('p.')))
  return dedent(setup.join('\n')) + '\n' + body
}

function dedent(code) {
  const lines = code.replace(/^\n/, '').trimEnd().split('\n')
  const indent = lines[0].match(/^\s*/)[0]
  return lines.map(line => line.slice(indent.length)).join('\n')
}
