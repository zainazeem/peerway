// Give a randomized traversal time to finish before starting a competing
// dial that can enter cooldown. Reserve five seconds of the 29 s dial for
// checking a ticket, a new Noise handshake, or independent discovery.
export function waitForPath (leader, pending, deadline) {
  return new Promise(resolve => {
    let timer
    function finish () {
      clearTimeout(timer)
      pending.wake = null
      resolve()
    }
    function check () {
      const { punch, localRandom, remoteRandom } = leader.timing
      const remaining = deadline - Date.now() - 5000
      if (punch && (localRandom || remoteRandom) && remaining > 0) {
        timer = setTimeout(finish, Math.min(10000, remaining))
      } else finish()
    }
    pending.wake = finish
    timer = setTimeout(check, 14000)
    leader.done.then(finish)
  })
}
