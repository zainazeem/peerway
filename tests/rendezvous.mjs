// No public DHT or network traffic. Two stale cached contacts must not
// strand a third behind a failed request or block ordinary discovery.
import assert from 'node:assert/strict'
import { EventEmitter, once } from 'node:events'
import DHT from 'hyperdht'
import connect from 'hyperdht/lib/connect.js'

const contacts = [1, 2, 3].map(n => ({ host: '192.0.2.' + n, port: 49737 }))
const attempted = []
let active = 0
let peak = 0
let queries = 0
const dht = {
  nodes: [],
  _connectable: true,
  defaultKeyPair: DHT.keyPair(),
  session: () => ({ destroy () {} }),
  createRawStream: () => Object.assign(new EventEmitter(), { id: 1, destroy () {} }),
  remoteAddress: () => null,
  _relayAddressesCache: { get: () => contacts },
  async * findPeer () { queries++ },
  _router: {
    async peerHandshake (target, { noise }, address) {
      assert.ok(noise?.length)
      attempted.push(address)
      peak = Math.max(peak, ++active)
      await new Promise(resolve => setImmediate(resolve))
      active--
      throw new Error('unreachable rendezvous contact')
    }
  }
}
const timing = {}
const socket = connect(dht, DHT.keyPair().publicKey, { timing, localConnection: false, prepareNAT: true })
const [err] = await once(socket, 'error')
assert.match(err.message, /PEER_NOT_FOUND/)
assert.equal(timing.contacts, 3)
assert.equal(queries, 2)
assert.equal(peak, 2)
assert.equal(contacts.length, 3)
assert.deepEqual(attempted, contacts)
console.log('PASS third cached contact attempted after failure, two concurrent, discovery preserved')
