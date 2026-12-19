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
        return substitute(source, /<form [^>]*@submit\.prevent="ask\('password'\)"[^>]*>[\s\S]*?<\/form>/,
          '<section class="panel"><h2 class="panel-title">管理密码</h2><p>离线预览中无法修改密码。</p></section>')
      case 'src/Login.vue':
        return substitute(source, 'id="login-password"', 'id="login-password" readonly')
          .replace("const password = ref('')", "const password = ref('demo')")
          .replace('输入管理密码，进入控制台。', '离线预览，直接点击下方按钮即可进入。')
      case 'src/components/Wizard.vue':
        return substitute(source, 'await navigator.clipboard.writeText(issued.value.url)', '/* Simulation only. */')
          .replace('已配置，验证连接', '模拟验证连接')
          .replace('已复制', '已模拟复制').replace(" : '复制'", " : '模拟复制'")
          .replace('在「{{ name }}」的加密 DNS 设置中选择 DNS over HTTPS，填入以下完整链接。', '「{{ name }}」的演示链接仅用于预览，不可用于实际解析。')
          .replace('请在「{{ name }}」上打开一个新网站。收到有效查询后，这里会自动更新。', '正在模拟「{{ name }}」的首次查询，请稍候。')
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
.preview {text-align:center;padding:6px 8px;color:var(--teal);background:var(--aqua);font-size:12px;font-weight:550}
</style>
</head>
<body>
<div class="preview">离线预览　·　模拟数据　·　刷新后重置</div>
<div id="app"></div>
<script type="module">${script}</script>
<script type="text/plain" id="licenses">${licenses.source.replace(/<\/script/gi, '<\\/script')}</script>
</body>
</html>
`
await mkdir(dirname(file), {recursive:true})
await writeFile(file, html)
console.log('Offline preview:', file)
