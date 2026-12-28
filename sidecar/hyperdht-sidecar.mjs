import DHT from 'hyperdht'
import { waitForPath } from './path-wait.mjs'
import b4a from 'b4a'

const process = globalThis.process ?? (await import('bare-process')).default

const MAX_FRAME = 64 * 1024
const connections = new Map()
const routes = new Map()
const dialing = new Map()
let node
let nextConnection = 1
let input = ''

const encode = (value) => b4a.toString(value, 'base64url')
const decode = (value) => b4a.from(value, 'base64url')
const keyPair = (value) => ({ publicKey: decode(value.publicKey), secretKey: decode(value.secretKey) })
const emit = (event, params) => process.stdout.write(`${JSON.stringify({ event, params })}\n`)
const reply = (id, result) => process.stdout.write(`${JSON.stringify({ id, result })}\n`)
const fail = (id, error) => process.stdout.write(`${JSON.stringify({ id, error: { message: error.message } })}\n`)

function frame (message) {
  const payload = b4a.from(JSON.stringify(message))
  if (payload.byteLength > MAX_FRAME) throw new Error('control frame exceeds 64 KiB')
  const out = b4a.allocUnsafe(payload.byteLength + 4)
  b4a.writeUInt32BE(out, payload.byteLength, 0)
  b4a.copy(payload, out, 4)
  return out
}

const owners = new Map()

function attach (socket, routeId, enrollment = false, outbound = null) {
  const timer = enrollment ? setTimeout(() => socket.destroy(), 15000) : null
  let received = false
  const event = (name, params) => emit(name, { ...params, routeId })
  const connectionId = `c${nextConnection++}`
  let buffered = b4a.alloc(0)
  owners.set(connectionId, routeId)
  connections.set(connectionId, socket)
  socket.on('data', (chunk) => {
    buffered = b4a.concat([buffered, chunk])
    while (buffered.byteLength >= 4) {
      const size = b4a.readUInt32BE(buffered, 0)
      if (size > MAX_FRAME) return socket.destroy(new Error('control frame exceeds 64 KiB'))
      if (buffered.byteLength < size + 4) return
      try {
        if (enrollment && received) return socket.destroy()
        received = true
        const message = JSON.parse(b4a.toString(buffered.subarray(4, size + 4)))
        if (!pathControl(socket, routeId, message)) event('message', { connectionId, remotePublicKey: encode(socket.remotePublicKey), message })
      } catch (error) {
        return socket.destroy(error)
      }
      buffered = buffered.subarray(size + 4)
    }
  })
  socket.on('close', () => {
    if (timer) clearTimeout(timer)
    owners.delete(connectionId)
    connections.delete(connectionId)
    event('connection.close', { connectionId })
  })
  socket.on('error', (error) => event('connection.error', { connectionId, message: error.message }))
  event('connection', {
    connectionId,
    localPublicKey: encode(socket.publicKey),
    remotePublicKey: encode(socket.remotePublicKey)
  })
  if (pathReuse && !enrollment && socket.handshakeHash && (outbound || listeners.has(routeId))) trackPath(socket, routeId, outbound)
  return connectionId
}

// Only raw UDP datagrams use this bridge. Noise/UDX stream framing stays
// independent. The peer address always comes from the authenticated stream.
const bridges = new Set()
function openBridge ({ connectionId, port, tag }) {
  const control = connections.get(connectionId)
  const raw = control?.rawStream
  const udp = raw?.socket
  if (!udp?.bound || !raw.remotePort || !raw.remoteHost || bridges.has(connectionId)) {
    throw new Error('no available direct UDP path')
  }
  const prefix = decode(tag)
  if (prefix.length !== 12 || !Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error('invalid bridge parameters')
  }
  // Keep this session's random tag outside the DHT RPC and UDX headers.
  prefix[0] = (prefix[0] & 0x3f) | 0x40
  const { remoteHost, remotePort } = raw
  const local = udp.udx.createSocket()
  local.bind(0, '127.0.0.1')
  bridges.add(connectionId)
  function inbound (packet, from) {
    if (from.port !== remotePort || from.host !== remoteHost) return
    if (packet.length <= prefix.length || packet.length > 2048) return
    if (!b4a.equals(packet.subarray(0, prefix.length), prefix)) return
    local.trySend(packet.subarray(prefix.length), port, '127.0.0.1')
  }
  udp.on('message', inbound)
  local.on('message', (packet, from) => {
    if (from.host !== '127.0.0.1' || from.port !== port || packet.length > 2048 - prefix.length) return
    udp.trySend(b4a.concat([prefix, packet]), remotePort, remoteHost)
  })
  control.once('close', () => {
    bridges.delete(connectionId)
    udp.removeListener('message', inbound)
    local.close()
  })
  return { port: local.address().port, peer: remoteHost + ':' + remotePort }
}

let allowLAN = false
// A recent, authenticated LAN endpoint can race DHT lookup on a repeat
// connection. Never share hints between identities or write them to disk.
const localHints = new Map()
function lanAddress (host) {
  return /^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)/.test(host)
}
function localNetwork () {
  try {
    return node.io.serverSocket.udx.networkInterfaces()
      .filter(n => n.family === 4 && !n.internal && lanAddress(n.host))
      .map(n => n.host).sort().join(',')
  } catch {
    // An unavailable interface list only disables the optional hint.
    return ''
  }
}


// Path hints live only for this process. A hint is not a credential. It can
// select a socket for another full Noise handshake, never a stream or target.
let pathReuse = false
const listeners = new Map()
let listenerEpoch = 0
const learned = new Map()
const live = new Map()
const opening = new Map()
const pathTTL = 30 * 60 * 1000

function tag (socket, token, direction) {
  // The two sides already know this random, per-listener ticket. Bind its
  // lookup to this exact Noise transcript so no stable identifier crosses
  // routes, even if two unrelated hosts previously shared a NAT address.
  return encode(DHT.hash(b4a.concat([b4a.from(direction), socket.handshakeHash, token])))
}

function pathControl (socket, routeId, message) {
  const path = live.get(socket)
  if (!path || !message || message.type !== 'peerway.path.v1') return false
  if (path.inbound) {
    if (message.action === 'hello' && !path.offered) {
      path.offered = true
      const ticket = listeners.get(routeId)
      if (ticket) socket.write(frame({ type: message.type, action: 'ticket', value: encode(ticket) }))
    } else if (message.action === 'check' && path.offered && path.checks++ < 128) {
      // Bound lookup work per session. Never disclose the host inventory.
      if (typeof message.value !== 'string' || message.value.length !== 43) return true
      if (path.epoch !== listenerEpoch) {
        path.epoch = listenerEpoch
        path.index = new Map()
        for (const [id, ticket] of listeners) {
          if (id !== routeId) path.index.set(tag(socket, ticket, 'check'), id)
        }
      }
      const ticket = listeners.get(path.index.get(message.value))
      if (ticket && tag(socket, ticket, 'check') === message.value) {
        socket.write(frame({ type: message.type, action: 'match', value: tag(socket, ticket, 'match') }))
      }
    }
  } else if (message.action === 'ticket' && !path.ticket && typeof message.value === 'string' && message.value.length === 43) {
    const token = decode(message.value)
    if (token.length === 32) {
      path.ticket = { peer: encode(socket.remotePublicKey), token, host: socket.rawStream.remoteHost, generation: path.generation, until: Date.now() + pathTTL }
      learned.set(routeId, path.ticket)
    }
  } else if (message.action === 'match') {
    const resolve = path.waiting.get(message.value)
    if (resolve) resolve(true)
  }
  return true
}

function trackPath (socket, routeId, outbound) {
  const path = { inbound: !outbound, waiting: new Map(), checks: 0, ...outbound }
  live.set(socket, path)
  socket.once('close', () => {
    live.delete(socket)
    // Start the idle lifetime at disconnect so a long-running healthy
    // session can still participate in a later network transition.
    if (path.ticket && learned.get(routeId) === path.ticket) path.ticket.until = Date.now() + pathTTL
    for (const finish of path.waiting.values()) finish(false)
  })
  if (outbound) socket.write(frame({ type: 'peerway.path.v1', action: 'hello' }))
}

function matches (socket, path, token) {
  return new Promise(resolve => {
    const expected = tag(socket, token, 'match')
    const finish = ok => {
      clearTimeout(timer)
      path.waiting.delete(expected)
      resolve(ok)
    }
    const timer = setTimeout(() => finish(false), 800)
    path.waiting.set(expected, finish)
    socket.write(frame({ type: 'peerway.path.v1', action: 'check', value: tag(socket, token, 'check') }))
  })
}

async function availablePath (old, generation) {
  if (!old) return null
  let attempts = 0
  for (const [socket, path] of live) {
    if (path.inbound || path.generation !== generation || socket.destroyed) continue
    const raw = socket.rawStream
    if (!raw?.socket?.bound || (path.previous !== old.host && raw.remoteHost !== old.host)) continue
    if (++attempts > 2) break
    if (await matches(socket, path, old.token) && !socket.destroyed && raw.socket?.bound) return raw
  }
  return null
}

function openNoise (params, opts, timeoutMS, pending) {
  if (pending.closed) throw new Error('route closed')
  const socket = node.connect(decode(params.remotePublicKey), opts)
  pending.socket = socket
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => socket.destroy(new Error('dial timed out')), timeoutMS)
    socket.once('open', () => { clearTimeout(timeout); resolve(socket) })
    socket.once('error', err => { clearTimeout(timeout); reject(err) })
    socket.once('close', () => { clearTimeout(timeout); reject(new Error('dial closed')) })
  })
}

async function dial (params) {
  const id = params.routeId
  const eligible = pathReuse && id !== '!join' && !!params.generation
  const old = eligible && learned.get(id)
  const hint = old && old.peer === params.remotePublicKey && old.until > Date.now() ? old : null
  const group = hint && params.generation + '/' + hint.host
  const started = Date.now()
  const deadline = started + 29000
  const timing = {}
  const pending = {
    destroy () {
      this.closed = true
      this.wake?.()
      this.socket?.destroy()
    }
  }
  if (dialing.has(id)) throw new Error('route already dialing')
  dialing.set(id, pending)
  let release
  let flight
  let socket
  try {
    // A single leader can establish the new mapping. Wait only for peers
    // previously seen at the same address and only within this generation.
    const leader = group && opening.get(group)
    if (leader) {
      await waitForPath(leader, pending, deadline)
    } else if (group) {
      flight = { timing, done: new Promise(resolve => { release = resolve }) }
      opening.set(group, flight)
    }
    const opts = { localConnection: allowLAN, keyPair: keyPair(params.keyPair) }
    let reused = false
    if (pending.closed) throw new Error('route closed')
    const raw = await availablePath(hint, params.generation)
    if (pending.closed) throw new Error('route closed')
    if (raw) {
      try {
        socket = await openNoise(params, { ...opts, directStream: raw }, 2500, pending)
        reused = socket.rawStream.socket === raw.socket && socket.rawStream.remoteHost === raw.remoteHost && socket.rawStream.remotePort === raw.remotePort
      } catch (err) {
        if (pending.closed) throw err
      }
    }
    if (!socket) {
      const local = allowLAN && id !== '!join' && localHints.get(id)
      // UDX can still report its previous interface snapshot after the OS
      // has changed routes. Never let it override a confirmed transition.
      if (local && local.generation === params.generation && local.peer === params.remotePublicKey &&
          local.until > Date.now() && local.network === localNetwork()) {
        opts.relayAddresses = [local.address]
        timing.lanHint = true
      }
      // Only the first previously authenticated dial on a changed network
      // can overlap NAT sampling. Reused paths need no new NAT analysis.
      opts.prepareNAT = !!(allowLAN && flight && hint.generation !== params.generation && !opts.relayAddresses)
      timing.roaming = opts.prepareNAT
      opts.fastRefresh = eligible && allowLAN
      opts.timing = timing
      timing.start = Date.now()
      socket = await openNoise(params, opts, Math.max(1, deadline - timing.start), pending)
    }
    if (pending.closed) {
      socket.destroy()
      throw new Error('route closed')
    }
    const connected = socket.rawStream
    if (allowLAN && id !== '!join' && connected && lanAddress(connected.remoteHost)) {
      const network = localNetwork()
      if (localHints.size >= 128) localHints.delete(localHints.keys().next().value)
      if (network) localHints.set(id, { generation: params.generation, peer: params.remotePublicKey, network, address: { host: connected.remoteHost, port: connected.remotePort }, until: Date.now() + 300000 })
    }
    const connectionId = attach(socket, id, false, eligible ? { previous: hint?.host, generation: params.generation } : null)
    const ended = Date.now()
    return {
      connectionId, reused,
      totalMS: ended - started,
      waitMS: (timing.start || ended) - started,
      lookupMS: timing.handshake ? timing.handshake - timing.start : 0,
      setupMS: timing.punch ? timing.punch - timing.handshake : 0,
      directMS: ended - (timing.punch || timing.handshake || ended),
      roaming: !!timing.roaming,
      lanHint: !!timing.lanHint,
      contacts: timing.contacts || 0,
      winner: timing.winner || 0,
      localRandom: !!timing.localRandom,
      remoteRandom: !!timing.remoteRandom,
      earlyRefresh: !!timing.earlyRefresh,
      prepared: !!timing.prepared
    }
  } finally {
    if (flight && opening.get(group) === flight) {
      opening.delete(group)
      release()
    }
    if (dialing.get(id) === pending) dialing.delete(id)
  }
}

let mappingLimit = 384

async function call (method, params = {}) {
  if (method === 'node.start') {
    pathReuse = params.allowLAN === true
    allowLAN = params.allowLAN === true && !params.local
    const opts = params.bootstrap?.length ? { bootstrap: params.bootstrap } : {}
    if (params.local) Object.assign(opts, { host: '127.0.0.1', firewalled: false, anyPort: true })
    if (!node) node = new DHT(opts)
    return { started: true }
  }
  if (!node) node = new DHT()
  if (method === 'mapping.set') {
    if (![256, 384, 512].includes(params.limit)) throw new Error('invalid socket limit')
    mappingLimit = params.limit
    // The patched server reads this only for a new verified traversal.
    // Keep enrollment and established sockets untouched.
    for (const [id, server] of routes) {
      if (allowLAN && listeners.has(id)) server._mappingLimit = mappingLimit
    }
    return { mappingLimit }
  }
  if (method === 'key.generate') {
    const keys = DHT.keyPair()
    return { publicKey: encode(keys.publicKey), secretKey: encode(keys.secretKey) }
  }
  if (method === 'route.listen' || method === 'enrollment.listen') {
    const enrollment = method === 'enrollment.listen'
    const allowed = enrollment ? null : decode(params.allowedRemotePublicKey)
    if ((!enrollment && allowed.length !== 32) || routes.has(params.routeId)) throw new Error('invalid route')
    let active = 0
    const server = node.createServer({
      shareLocalAddress: allowLAN,
      pairedRefresh: allowLAN && !enrollment,
      mappingLimit: allowLAN && !enrollment ? mappingLimit : 256,
      firewall: (remotePublicKey) => enrollment ? active >= 8 : !b4a.equals(remotePublicKey, allowed)
    }, socket => {
      if (routes.get(params.routeId) !== server) return socket.destroy()
      if (enrollment && active >= 8) return socket.destroy()
      active++
      socket.once('close', () => { active-- })
      attach(socket, params.routeId, enrollment)
    })
    server.on('path-timing', timing => {
      process.stderr.write(JSON.stringify({ time: new Date().toISOString(), level: 'INFO', msg: 'host path timing', ...timing }) + '\n')
    })
    if (pathReuse && !enrollment) {
      listeners.set(params.routeId, DHT.keyPair().publicKey)
      listenerEpoch++
    }
    routes.set(params.routeId, server)
    await server.listen(keyPair(params.keyPair))
    return { routeId: params.routeId, publicKey: encode(server.publicKey) }
  }
  if (method === 'route.close') {
    for (const [id, owner] of owners) {
      if (owner === params.routeId) connections.get(id)?.destroy()
    }
    dialing.get(params.routeId)?.destroy()
    dialing.delete(params.routeId)
    // A network switch can interrupt a retry on the old interface. Keep
    // the independently learned ticket for the upcoming Noise handshake.
    if (params.cancelDialOnly === true) return { closed: true }
    const server = routes.get(params.routeId)
    routes.delete(params.routeId)
    localHints.delete(params.routeId)
    if (listeners.delete(params.routeId)) listenerEpoch++
    learned.delete(params.routeId)
    if (server) await server.close()
    return { closed: true }
  }
  if (method === 'route.dial') return dial(params)
  if (method === 'bridge.open') return openBridge(params)
  if (method === 'connection.send') {
    const socket = connections.get(params.connectionId)
    if (!socket) throw new Error('unknown connection')
    const payload = frame(params.message)
    socket.write(payload)
    if (!await socket.flush()) throw new Error('control connection closed before write completed')
    return { sent: true }
  }
  if (method === 'connection.close') {
    connections.get(params.connectionId)?.destroy()
    return { closed: true }
  }
  if (method === 'status.get') {
    // Read-only timing hint from the pinned HyperDHT version. Unknown
    // versions fall back to the agent's normal bounded backoff.
    const retryMS = Math.max(0, (node._lastRandomPunch || 0) + (node._randomPunchInterval || 0) - Date.now())
    return { mappingLimit, retryMS, online: node.online, bootstrapped: node.bootstrapped, connections: connections.size }
  }
  if (method === 'node.stop') {
    await node.destroy()
    node = undefined
    return { stopped: true }
  }
  throw new Error(`unknown method: ${method}`)
}

process.stdin.setEncoding('utf8')
process.stdin.on('data', (chunk) => {
  input += chunk
  let newline
  while ((newline = input.indexOf('\n')) !== -1) {
    const line = input.slice(0, newline)
    input = input.slice(newline + 1)
    if (!line) continue
    let request
    try {
      request = JSON.parse(line)
    } catch (error) {
      process.stderr.write(`invalid IPC JSON: ${error.message}\n`)
      continue
    }
    call(request.method, request.params).then((result) => reply(request.id, result), (error) => fail(request.id, error))
  }
})
// The agent is the only writer. Do not keep UDP sockets alive if it dies.
process.stdin.on('end', () => process.exit(0))
process.stdin.resume()
