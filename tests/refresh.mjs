// Exercise the installed patch without network traffic or real timers.
import assert from 'node:assert/strict'
import Server from 'hyperdht/lib/server.js'
import { FIREWALL } from 'hyperdht/lib/constants.js'
import Holepuncher from 'hyperdht/lib/holepuncher.js'

const peer = { host: '192.0.2.1', port: 4242, verified: true }
async function simulate (endpoint, address = peer, initiator = true, pairedRefresh = false) {
  let ms = 0
  const packets = []
  const state = {
    isInitiator: initiator,
    pairedRefresh,
    refreshEndpoint: endpoint,
    timing: {},
    punching: true,
    _sleeper: { pause (delay) { ms += delay } },
    _allHolders: Array.from({ length: 256 }, (_, index) => ({
      socket: {
        send (data, port, host, ttl) {
          assert.equal(data.length, 1)
          assert.equal(host, peer.host)
          assert.equal(port, peer.port)
          packets.push({ ms, index, ttl })
          if (packets.length === 257) state.punching = false
        }
      }
    })),
    _autoDestroy () {}
  }
  await Holepuncher.prototype._keepAliveRandomNat.call(state, address)
  assert.equal(packets.length, 257)
  packets.forEach(({ ms, index }, i) => {
    assert.equal(ms, 100 + i * 20)
    assert.equal(index, i % 256)
  })
  const first = packets.find(p => p.ttl === 64)
  assert.equal(state.timing.earlyRefresh, first.ms === 100)
  return first.ms
}

assert.equal(await simulate(peer), 100)
assert.equal(await simulate(undefined), 5220)
assert.equal(await simulate(peer, { ...peer, verified: false }), 5220)
assert.equal(await simulate({ ...peer, port: 4243 }), 5220)
assert.equal(await simulate({ ...peer, host: '192.0.2.2' }), 5220)
assert.equal(await simulate(peer, peer, false), 5220)
console.log('PASS verified endpoint gets normal TTL at 100 ms, fallback at 5220 ms, pacing unchanged')

// Drive the real server decision with an isolated, already decrypted round.
// The simulated clock counts only the paced loop, after the initial burst.
async function hostRound ({ paired = true, trusted = true, echo = true, port = peer.port, round = 2 } = {}) {
  const server = new Server({}, { pairedRefresh: paired, mappingLimit: 512 })
  server._announcer = { isRelay: () => trusted }
  const token = Buffer.alloc(32, 1)
  let first
  const puncher = Object.assign(Object.create(Holepuncher.prototype), {
    _holder: { socket: {} },
    remoteAddresses: [],
    nat: { firewall: FIREWALL.RANDOM, freeze () {}, enableEarlyRandom () { assert.ok(paired) } },
    analyze: async () => true,
    async punch () {
      assert.equal(this.mappingLimit === 512, paired && trusted && echo)
      first = await simulate(this.refreshEndpoint, this.remoteAddresses[0], false, this.pairedRefresh)
      return true
    }
  })
  server._holepunches.push({
    round: 1,
    puncher,
    payload: {
      token: () => token,
      encrypt: value => value,
      decrypt: () => ({
        error: 0, firewall: FIREWALL.CONSISTENT, punching: true, round,
        addresses: [{ host: peer.host, port: peer.port }],
        remoteToken: echo ? token : Buffer.alloc(32)
      })
    }
  })
  await server._onpeerholepunch({ id: 0, peerAddress: { host: peer.host, port } }, { from: {} })
  return first
}
assert.equal(await hostRound(), 100)
for (const opts of [{ paired: false }, { trusted: false }, { echo: false }, { port: 4243 }]) {
  assert.equal(await hostRound(opts), 5220)
}
assert.equal(await hostRound({ round: 0 }), undefined)
console.log('PASS host refresh requires opt-in, current round, trusted contact, matching token and port')

// Run the installed pacing and teardown code against a fake socket pool.
// Include an allocation failure midway through the optional host expansion.
async function capacity ({ limit = 512, initiator = false, port = peer.port, failAt, cancelAt } = {}) {
  let now = 0
  let sends = 0
  let allocated = 0
  let failed = 0
  const released = new Set()
  function acquire () {
    if (allocated === failAt) {
      failed++
      throw new Error('no descriptors')
    }
    const id = allocated++
    return {
      socket: {
        send (data, destPort, host) {
          assert.equal(host, peer.host)
          assert.equal(destPort, peer.port)
          assert.equal(now, 100 + 20 * sends++)
          assert.equal(data.length, 1)
        }
      },
      release () {
        assert.ok(!released.has(id))
        released.add(id)
      }
    }
  }
  const p = Object.assign(Object.create(Holepuncher.prototype), {
    dht: { _socketPool: { acquire } },
    isInitiator: initiator,
    pairedRefresh: true,
    mappingLimit: limit,
    refreshEndpoint: { ...peer, port },
    punching: true,
    _allHolders: Array.from({ length: 256 }, acquire),
    _sleeper: { pause (delay) { now += delay; if (sends === cancelAt) p.destroy() } },
    nat: { destroy () {} },
    onabort () {}
  })
  await p._keepAliveRandomNat(peer)
  assert.equal(released.size, allocated)
  assert.equal(sends, cancelAt ?? 1750)
  assert.equal(failed, failAt ? 1 : 0)
  return allocated
}
assert.equal(await capacity(), 512)
assert.equal(await capacity({ limit: 384 }), 384)
for (const mappingLimit of [undefined, 1024, 385, -1]) {
  assert.equal(new Server({}, { mappingLimit })._mappingLimit, 256)
}
assert.equal(await capacity({ limit: 256 }), 256)
assert.equal(await capacity({ initiator: true }), 256)
assert.equal(await capacity({ port: 4243 }), 256)
assert.equal(await capacity({ failAt: 300 }), 300)
assert.equal(await capacity({ cancelAt: 25 }), 281)
console.log('PASS bounded host mapping growth, unchanged send budget, fallback and cleanup')
