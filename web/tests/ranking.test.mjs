import { test } from 'node:test'
import assert from 'node:assert/strict'
import { failureRate, distribution, rankPage, rankRows, rowsPerPage } from '../src/ranking.ts'

const sample = Array.from({ length: 12 }, (_, i) => ({ name: 'id-' + i, count: 12 - i }))
const rows = rankRows(sample, id => 'Alice ' + id.slice(3))

test('search matches display names without changing ranks or exposing user IDs', () => {
  const match = rankPage(rows, ' alice 10 ', 2)
  assert.equal(match.current, 1)
  assert.deepEqual(match.rows, [{ rank: 11, name: 'id-10', label: 'Alice 10', count: 2 }])
  assert.equal(rankPage(rows,'id-10',1).count,0)
})

test('paging preserves ranks and handles data shrinking on refresh', () => {
  const first = rankPage(rows, '', 1)
  const last = rankPage(rows, '', 2)
  assert.equal(first.rows.length, rowsPerPage)
  assert.equal(last.rows[0].rank, rowsPerPage + 1)
  assert.deepEqual([...first.rows, ...last.rows], rows)
  assert.deepEqual(rankPage(rows, '', 1, 12).rows, rows)
  assert.equal(rankPage(rows.slice(0, 2), '', 2).current, 1)
  assert.deepEqual(rankPage([], '', 4).rows, [])
})

test('the breakdown uses the whole period, including omitted domains', () => {
  const { top, sum, rest } = distribution(rows, 100)
  assert.deepEqual(top, rows.slice(0,3))
  assert.equal(sum, 33)
  assert.equal(rest, 67)
  assert.deepEqual(distribution([], 0), {top: [], sum: 0, rest: 0})
  assert.equal(distribution(rows.slice(0,1),12).rest, 0)
})

test('upstream failure rate excludes cancellations and distinguishes unavailable samples', () => {
  const row = {name:'dns:53', count:100, success:80, failed:10, avgMs:30}
  assert.equal(failureRate(row), '11.11%')
  assert.equal(failureRate({success:0,failed:0}), '—')
  assert.equal(failureRate({success:0,failed:10}), '100.00%')
  assert.equal(failureRate({success:5,failed:0}), '0.00%')
  assert.equal(failureRate({success:100000,failed:1}), '< 0.01%')
  const page = rankPage(rankRows([row]), 'DNS', 1)
  assert.deepEqual(page.rows, [{...row,rank:1,label:row.name}])
})
