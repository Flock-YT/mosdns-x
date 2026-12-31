import { test } from 'node:test'
import assert from 'node:assert/strict'
import { reduction } from '../src/runtime.ts'
import { api } from '../preview/mock.mjs'

test('runtime history retention confirms destructive reductions only', () => {
  const policy = {enabled:true, retentionDays:7, maxSizeMiB:64}
  assert.equal(reduction(policy, {...policy,enabled:false}), '')
  assert.equal(reduction(policy, {...policy,retentionDays:9,maxSizeMiB:128}), '')
  assert.match(reduction(policy, {...policy,retentionDays:2,maxSizeMiB:32}), /2 天.*32 MiB/)
})

test('runtime history in the preview is independent from DNS data', async () => {
  const initial = await api('settings/runtime-logs')
  const dns = await api('settings')
  const found = await api('runtime-logs?level=WARN&component=forward&q=Upstream')
  assert.equal(found.items.length,1)
  const saved = await api('settings/runtime-logs','PUT',{...initial.settings,enabled:false,version:initial.version})
  assert.equal(saved.active.enabled,false)
  await assert.rejects(api('settings/runtime-logs','PUT',{...initial.settings,version:initial.version}))
  assert.ok((await api('runtime-logs')).items.length)
  await assert.rejects(api('runtime-logs/clear','POST',{}))
  await api('runtime-logs/clear','POST',{confirm:true})
  assert.equal((await api('runtime-logs')).items.length,0)
  assert.equal((await api('settings/runtime-logs')).active.enabled,false)
  assert.deepEqual(await api('settings'),dns)
})
