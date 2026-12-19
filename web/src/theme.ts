import { ref, watchEffect } from 'vue'

const media = matchMedia('(prefers-color-scheme: dark)')
const key = 'mosdns-x.theme'
function readTheme() {
  try { return localStorage.getItem(key) } catch { return null }
}
const saved = readTheme()
export const dark = ref(saved ? saved === 'dark' : media.matches)
watchEffect(() => { document.documentElement.dataset.theme = dark.value ? 'dark' : 'light' })
media.addEventListener('change', e => { if (!readTheme()) dark.value = e.matches })
export function toggleTheme() {
  dark.value = !dark.value
  try { localStorage.setItem(key, dark.value ? 'dark' : 'light') } catch { /* private browsing */ }
}
