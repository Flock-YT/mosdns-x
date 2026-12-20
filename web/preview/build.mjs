// Standalone demo only. Never touches dist/, static/ or the Go release bundle.
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { dirname, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build, normalizePath } from 'vite'
import vue from '@vitejs/plugin-vue'

const root = fileURLToPath(new URL('../', import.meta.url))
const file = process.argv[2] ? resolve(process.argv[2]) : resolve(root, '../release/preview.html')
const logo = 'data:image/svg+xml;base64,' + (await readFile(resolve(root, 'public/mark.svg'))).toString('base64')

// Changes to the production UI should fail this build if a safety guard stops matching.
function substitute(source, pattern, replacement) {
  const out = source.replace(pattern, replacement)
  if (out === source) throw Error('Preview guard no longer matches ' + pattern)
  return out
}
const offline = {
  name: 'offline-preview',
  enforce: 'pre',
  transform(source, id) {
    if (id.includes('?')) return
    switch (normalizePath(relative(root, id))) {
      case 'src/api.ts':
        return "export * from '../preview/mock.mjs'"
      case 'src/components/Brand.vue':
        return substitute(source, '/mark.svg', logo)
      case 'src/pages/Settings.vue':
        return substitute(source, /<form [^>]*@submit\.prevent="ask\('password'\)"[^>]*>([\s\S]*?)<\/form>/,
          (_, fields) => '<fieldset class="panel stack" disabled>' +
            fields.replace(/<input [^>]*type="hidden"[^>]*>/g, '')
              .replace(/<input id="(p\d+)" [^>]*>/g, '<input id="$1" disabled/>') +
            '</fieldset>')
      case 'src/Login.vue':
        return substitute(source, 'id="login-password"', 'id="login-password" readonly')
          .replace("const password = ref('')", "const password = ref('demo')")
          .replace('登录控制台', '进入离线预览')
      case 'src/components/Wizard.vue': {
        const wizard = substitute(source, 'await navigator.clipboard.writeText(issued.value.url)', '/* Simulation only. */')
          .replace('已配置，验证连接', '模拟验证连接')
          .replace('已复制', '已模拟复制').replace(" : '复制'", " : '模拟复制'")
        const demo = substitute(wizard, '请在每台设备的加密 DNS 设置中选择 DNS over HTTPS，填入完整链接。', '演示链接仅用于预览，无法实际解析。')
        return substitute(demo, '请在「{{ name }}」已配置的任一设备上打开一个新网站。', '正在模拟「{{ name }}」的首次查询…')
      }
    }
  },
}
const { output } = await build({
  root, configFile: false, publicDir: false, plugins: [offline, vue()],
  build: {
    write: false, modulePreload: false, cssCodeSplit: false,
    target: 'es2022', license: { fileName: 'web-licenses.md' },
    rolldownOptions: {
      input: resolve(root, 'src/main.ts'),
      output: { format: 'esm', codeSplitting: false },
    },
  },
})
const scripts = output.filter(x => x.type === 'chunk')
const css = output.find(x => x.fileName.endsWith('.css'))
const licenses = output.find(x => x.fileName === 'web-licenses.md')
if (scripts.length !== 1 || !css || !licenses || output.length !== 3)
  throw Error('Unexpected assets, preview must be self-contained')
const script = scripts[0].code.replace(/<\/script/gi, '<\\/script')
if (script.includes('/api/v1/') || script.includes('/mark.svg') || script.includes('navigator.clipboard') ||
    !script.includes('dns.example.invalid') || /\bimport\s*\(/.test(script))
  throw Error('Demo is not isolated from production resources')
const html = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>mosdns-x · 离线预览</title>
<link rel="icon" href="${logo}">
<style>
${css.source}
body {--preview-height:30px}
.preview {position:sticky;top:0;z-index:6;text-align:center;line-height:var(--preview-height);color:var(--teal);background:var(--aqua);font-size:12px;font-weight:550}
#app .login-screen, #app .boot {min-height:calc(100dvh - var(--preview-height))}
@media (min-width:921px) {#app aside {top:var(--preview-height);height:calc(100dvh - var(--preview-height))}}
fieldset.panel {margin:0}
</style>
</head>
<body>
<div class="preview" title="刷新后重置">离线预览　·　模拟数据</div>
<div id="app"></div>
<script type="module">${script}</script>
<script type="text/plain" id="licenses">${licenses.source.replace(/<\/script/gi, '<\\/script')}</script>
</body>
</html>
`
await mkdir(dirname(file), {recursive:true})
await writeFile(file, html)
console.log('Offline preview:', file)
