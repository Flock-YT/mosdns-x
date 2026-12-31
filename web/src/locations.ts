import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import { api, session } from './api'

export const customSource = ref(false)
export const locationRevision = ref(0)
const channel = typeof window !== 'undefined' && window.BroadcastChannel
  ? new window.BroadcastChannel('mosdns-location-source') : undefined

let serverRevision: number | undefined

function invalidate(custom: boolean, revision?: number) {
  serverRevision = revision
  customSource.value = custom
  locationRevision.value++
}
watch(session, value => invalidate(value?.locationSource === 'custom'), { immediate: true, flush: 'sync' })
if (channel) channel.onmessage = e => {
  if (typeof e.data === 'boolean') invalidate(e.data)
}
export function sourceChanged(custom: boolean) {
  invalidate(custom)
  channel?.postMessage(custom)
}

// A change made in another browser may not trigger BroadcastChannel. Accept
// the first result from the new source and invalidate every older label.
async function lookup(ips: string[], signal: AbortSignal) {
  const revision = locationRevision.value
  let headers: Headers | undefined
  const result = await api<Record<string, string>>('ip-locations', 'POST', {ips}, signal, h => { headers = h })
  if (signal.aborted || revision !== locationRevision.value) return
  const source = headers?.get('X-Location-Source')
  if (source) {
    const custom = source === 'custom'
    const generation = Number(headers!.get('X-Location-Revision') || 0)
    if (serverRevision !== undefined && generation < serverRevision) return
    if (custom !== customSource.value || (serverRevision !== undefined && generation !== serverRevision)) {
      invalidate(custom, generation)
    } else {
      serverRevision = generation
    }
  }
  return { result, accepted: locationRevision.value }
}

// Only public client IPs are looked up automatically. AnswerAddress handles explicit clicks.
export function useLocations(addresses: () => string[] | undefined) {
  const locations = shallowRef<Record<string, string>>({})
  watch(locationRevision, () => { locations.value = {} }, { flush: 'sync' })
  watch(addresses, async (values, _, cleanup) => {
    locations.value = {}
    if (!values?.length) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const ips = [...new Set(values)]
      const data = await lookup(ips, controller.signal)
      if (data?.accepted === locationRevision.value && !controller.signal.aborted) locations.value = data.result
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
  watch(locationRevision, () => {
    controller?.abort()
    controller = undefined
    label.value = ''
    pending.value = unavailable.value = false
  }, { flush: 'sync' })

  async function toggle() {
    if (pending.value) return
    if (label.value) {
      label.value = ''
      return
    }
    pending.value = true
    unavailable.value = false
    const current = controller = new AbortController()
    try {
      const data = await lookup([ip], current.signal)
      if (data?.accepted === locationRevision.value) {
        label.value = data.result[ip] || ''
        unavailable.value = !label.value
      }
    } catch {
      // A failed lookup leaves the DNS answer visible and can be retried.
    } finally {
      if (current === controller) {
        unavailable.value = !label.value
        pending.value = false
      }
    }
  }
  return { pending, label, unavailable, toggle }
}
