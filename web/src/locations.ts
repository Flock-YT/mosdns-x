import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import { api } from './api'

// Only public client IPs are looked up automatically. AnswerAddress handles explicit clicks.
export function useLocations(addresses: () => string[] | undefined) {
  const locations = shallowRef<Record<string, string>>({})
  watch(addresses, async (values, _, cleanup) => {
    locations.value = {}
    if (!values?.length) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const ips = [...new Set(values)]
      const result = await api<Record<string, string>>('ip-locations', 'POST', {ips}, controller.signal)
      if (!controller.signal.aborted) locations.value = result
    } catch {
      // The list remains usable even when the optional lookup is unavailable.
    }
  }, { immediate: true })
  return locations
}

// Each answer has its own disclosure state. Only the server caches results,
// so reopening a row also respects expiry and the public-address check.
export function useAnswerLocation(ip: string) {
  const pending = ref(false)
  const label = ref('')
  const unavailable = ref(false)
  let controller: AbortController | undefined
  onScopeDispose(() => controller?.abort())

  async function toggle() {
    if (pending.value) return
    if (label.value) {
      label.value = ''
      return
    }
    pending.value = true
    unavailable.value = false
    controller = new AbortController()
    try {
      const result = await api<Record<string, string>>('ip-locations', 'POST', { ips: [ip] }, controller.signal)
      if (!controller.signal.aborted) label.value = result[ip] || ''
    } catch {
      // A failed lookup leaves the DNS answer visible and can be retried.
    } finally {
      unavailable.value = !label.value
      pending.value = false
    }
  }
  return { pending, label, unavailable, toggle }
}
