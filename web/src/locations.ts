import { shallowRef, watch } from 'vue'
import { api } from './api'

// The server selects public clients from this page, never ECS or answer IPs.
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
