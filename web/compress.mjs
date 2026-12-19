// Store one precompressed copy of each production asset for go:embed.
import { gzipSync } from 'node:zlib'
import { appendFileSync, mkdirSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'

const stage = '.static-build'
appendFileSync('dist/web-licenses.md', '\n\n' + readFileSync('node_modules/echarts/NOTICE', 'utf8') + '\n')
rmSync(stage, {recursive: true, force: true})
for (const file of readdirSync('dist', {recursive: true, withFileTypes: true})) {
  if (!file.isFile() || file.name.endsWith('.map')) continue
  const source = join(file.parentPath, file.name)
  const target = join(stage, source.slice('dist/'.length) + '.gz')
  mkdirSync(dirname(target), {recursive: true})
  writeFileSync(target, gzipSync(readFileSync(source), {level: 9}))
}
rmSync('static', {recursive: true, force: true})
renameSync(stage, 'static')
