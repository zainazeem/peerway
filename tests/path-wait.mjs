import assert from 'node:assert/strict'
import { mock } from 'node:test'
import { waitForPath } from '../sidecar/path-wait.mjs'

mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 1000 })
async function scenario (timing, action, expected) {
  let release
  const leader = { timing: {}, done: new Promise(resolve => { release = resolve }) }
  const pending = {}
  const start = Date.now()
  const wait = waitForPath(leader, pending, start + 29000)
  mock.timers.tick(3000)
  Object.assign(leader.timing, timing)
  mock.timers.tick(11000)
  if (expected > 14000) {
    assert.ok(pending.wake)
    mock.timers.tick(expected - 14000)
  }
  if (action === 'complete') release()
  if (action === 'cancel') pending.wake()
  await wait
  assert.equal(Date.now() - start, expected)
  assert.equal(pending.wake, null)
  release()
}
await scenario({ remoteRandom: true, punch: 1 }, 'complete', 14809)
await scenario({ localRandom: true, punch: 1 }, 'cancel', 15000)
await scenario({ remoteRandom: true, punch: 1 }, 'timeout', 24000)
await scenario({ remoteRandom: true }, 'timeout', 14000)
await scenario({ punch: 1 }, 'timeout', 14000)
mock.timers.reset()
console.log('PASS randomized traversal waits for the 14.81 s path, releases on cancel and caps at 24 s')
