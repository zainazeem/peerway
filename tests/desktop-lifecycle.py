"""Run the bundled Mac app with isolated state and a loopback bootstrap."""

import os
import pathlib
import signal
import subprocess as sp
import sys
import tempfile
import time

app = pathlib.Path(sys.argv[1]).resolve()


def live(p):
    return (
        sp.run(["ps", "-p", str(p), "-o", "comm="], capture_output=True)
        .stdout.decode()
        .strip()
    )


def child(pid, name):
    for _ in range(160):
        children = sp.run(
            ["pgrep", "-P", str(pid)], capture_output=True, text=True
        ).stdout.split()
        for p in children:
            if live(p).endswith("/" + name):
                return int(p)
        time.sleep(0.15)
    raise RuntimeError("Missing " + name)


def gone(pid):
    for _ in range(60):
        if not live(pid):
            return True
        time.sleep(0.1)
    return False


with tempfile.TemporaryDirectory() as tmp:
    state = pathlib.Path(tmp) / "state"
    state.mkdir(mode=0o700)
    (state / "config.toml").write_text('[dht]\nbootstrap=["127.0.0.1:49997"]\n')

    def launch():
        return sp.Popen(
            [app / "Contents/MacOS/Peerway", "--hidden"],
            env={**os.environ, "PEERWAY_STATE": str(state)},
            stdout=sp.DEVNULL,
            stderr=sp.DEVNULL,
        )

    p = launch()
    owned = []
    try:
        agent = child(p.pid, "peerwayd")
        owned.append(agent)
        bare = child(agent, "bare")
        owned.append(bare)
        assert (state / "runtime.json").is_file()
        p.kill()
        p.wait()
        print(
            "Force quit: agent stopped",
            gone(agent),
            "sidecar stopped",
            gone(bare),
            "runtime cleared",
            not (state / "runtime.json").exists(),
            flush=True,
        )
        assert (
            not live(agent) and not live(bare) and not (state / "runtime.json").exists()
        )
        p = launch()
        agent = child(p.pid, "peerwayd")
        owned.append(agent)
        bare = child(agent, "bare")
        owned.append(bare)
        os.kill(agent, signal.SIGKILL)
        assert gone(bare)
        new = child(p.pid, "peerwayd")
        owned.append(new)
        assert new != agent
        owned.append(child(new, "bare"))
        print("Agent crash: child cleaned up, agent restarted", flush=True)
        p.kill()
        p.wait()
        assert gone(new) and gone(owned[-1])
    finally:
        if p.poll() is None:
            p.kill()
            p.wait()
        for pid in owned:
            if live(pid).startswith(str(app) + "/"):
                os.kill(pid, signal.SIGTERM)
