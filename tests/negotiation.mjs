// Exercise the installed HyperDHT sampler without timers or network traffic.
import assert from 'node:assert/strict'
import Nat from 'hyperdht/lib/nat.js'
import { FIREWALL } from 'hyperdht/lib/constants.js'

const external = '192.0.2.1'
const alternate = '192.0.2.2'
function sampler () {
  const nat = new Nat({ firewalled: true }, {}, {})
  nat.ready = false
  nat.analyzing.then(() => { nat.ready = true })
  return nat
}
function sample (nat, i, port, host = external, observer = i) {
  nat.add({ host, port }, { host: '198.51.100.' + observer, port: 4000 + i })
}

for (const late of [false, true]) {
  const nat = sampler()
  if (!late) nat.enableEarlyRandom()
  sample(nat, 1, 5001)
  sample(nat, 2, 5002)
  await Promise.resolve()
  assert.equal(nat.ready, false)
  sample(nat, 3, 5003)
  if (late) nat.enableEarlyRandom()
  await Promise.resolve()
  assert.equal(nat.ready, true)
  assert.equal(nat.earlyRandom, true)
  assert.equal(nat.firewall, FIREWALL.RANDOM)
  assert.equal(nat.addresses[0].host, external)
  nat.freeze()
  sample(nat, 4, 5001, alternate)
  assert.equal(nat.addresses[0].host, external)
}

// Check the original four-sample decision for every distinct fourth outcome.
for (const [ip, port] of [[external, 5001], [external, 5004], [alternate, 5001], [alternate, 5004]]) {
  const nat = sampler()
  for (let i = 1; i <= 3; i++) sample(nat, i, 5000 + i)
  await Promise.resolve()
  assert.equal(nat.ready, false)
  sample(nat, 4, port, ip)
  await Promise.resolve()
  assert.equal(nat.ready, true)
  assert.equal(nat.firewall, FIREWALL.RANDOM)
  assert.equal(nat.addresses[0].host, external)
}

for (const [ip, port, observer] of [[alternate, 5003, 3], [external, 5002, 3], [external, 5003, 1]]) {
  const nat = sampler()
  nat.enableEarlyRandom()
  sample(nat, 1, 5001)
  sample(nat, 2, 5002)
  sample(nat, 3, port, ip, observer)
  await Promise.resolve()
  assert.equal(nat.ready, false)
  sample(nat, 4, 5004)
  await Promise.resolve()
  assert.equal(nat.ready, true)
  assert.ok(!nat.earlyRandom)
}
console.log('PASS paired NAT decision at three independent distinct mappings, normal fallback otherwise')
