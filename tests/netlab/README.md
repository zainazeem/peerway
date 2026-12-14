# Peerway network lab

Run the current checkout against itself on a Linux/amd64 machine via SSH. The Mac may stay on Wi-Fi and does not need Docker. Each invocation creates fresh identities and two grants. The lab never connects to Cube or to the public DHT.

## Run

Use Bash, Go, Git, tar, Make and SSH on the development machine. The remote host needs Python 3.11+, Docker with isolated internal bridges, and kernel support for network namespaces, nftables NAT and netem. Tested on Linux with Docker 29.6.1. The SSH user needs Docker access. Choose a trusted machine and checkout. The build downloads package dependencies. Run one batch at a time per Docker host. Do not replace the image during a batch.

```sh
make netlab
make netlab-run LAB_ARGS="--profiles baseline latency loss outage --trials 5"
make netlab-run LAB_ARGS="--profiles random --trials 10 --timeout 90"
```

The default is three transitions per profile with a 60-second recovery deadline. The randomized profile waits 21 seconds between trials to respect the transport cooldown. Use `LAB_HOST=alias` on any target to override the default SSH alias `peerway-lab`. `make netlab-build` updates the image and runner without starting a trial. `make netlab-run` reuses that build even if the local checkout has changed.

The build cross-compiles Linux Go binaries locally and sends them with the pinned dependency inputs, sidecar and test files to a temporary directory. It leaves the image `peerway-netlab:local` and two Python scripts in `~/.local/share/peerway/netlab` on the remote host. No service starts at boot. The build replaces that dedicated image tag and those scripts.

## Compare randomized NAT recovery

Build once, then use the same image for both runs. These commands each run six trials in each of four isolated networks. The reports go into separate directories printed by the runner.

```sh
make netlab-build
make netlab-run LAB_JOBS=4 LAB_ARGS="--profiles random --trials 6 --timeout 90"
make netlab-run LAB_JOBS=4 LAB_ARGS="--profiles random --trials 6 --timeout 90 --growth"
python3 -B tests/netlab/compare.py BEFORE_DIRECTORY AFTER_DIRECTORY
```

For ordinary runs the default is one job and the maximum is four. Each additional job uses five more containers and three more internal bridges. The third octet of each subnet is 212 plus the slot number. A single runner may select a free slot with `--slot`. For parallel runs, check all required subnets are available. The comparison pools individual trials across jobs and counts failed handoffs against the five-second goal.

Choose `--limit 256`, `--limit 384` (default) or `--limit 512`. The legacy `--growth` flag still selects 512. The runner sets `PEERWAY_NAT_GROWTH` only on the lab host for nondefault limits. The daemon also accepts the original `0` (256) and `1` (512). Invalid settings prevent startup. When the host has randomized NAT and a verified, consistent peer, each paced refresh can use one new socket until the pool reaches its configured limit. The initial pool is 256. There are no extra sends or changes to the initial burst. Compare `host[].mapping_sockets` with recovery time. The count measures temporary traversal sockets when the path opens, excluding other descriptors and router state. The experiment can use 256 additional descriptors per active traversal. Allow ample headroom for other sessions and NAT state. The Linux lab had a 1024 descriptor limit during the comparison.

### Compare all three limits

```sh
make netlab-build
make netlab-sweep LAB_JOBS=3 LAB_TRIALS=4
```

The sweep uses the installed image and three blocks of randomized NAT tests. Each block launches one independent lab per slot, staggers launches by one second, and waits for all jobs to exit before moving on. The limits rotate through the slots, so each limit gets equal representation in every block and uses every slot once. Each lab starts with new pairings. The 21-second cooldown between transitions and the 90-second recovery deadline apply to all variants.

Use 3, 6, 9 or 12 jobs. The default is 3 jobs with 4 handoffs per job in each block, giving 12 observations per limit. The 12-job configuration needs 60 containers, 36 internal bridges, 12 simultaneous SSH sessions and free subnet third octets 212 through 223. Check available resources before increasing concurrency.

The runner writes each lab's JSON Lines and stderr into separate files under `tmp/netlab/sweep-*/`. The summary checks the build, block assignments, socket bounds and trial count before exporting `trials.csv`. To repeat the analysis, run `python3 -B tests/netlab/sweep.py DIRECTORY --jobs 3 --trials 4` with the original counts. A timeout counts as a failed handoff. Timings and socket statistics describe successful handoffs only. For each handoff the socket count is the largest count reported at successful path establishment. It excludes failed attempts, other connections and any lingering NAT entries. The CSV's individual dial times refer to the first successful fresh control dial.

## What runs

Docker creates three internal bridges with isolated gateways. The subnets 10.244.212.0/24, 10.245.212.0/24 and 198.18.212.0/24 must be free. Two container routers translate UDP between the private LANs and the simulated WAN. The remaining containers run a client, a host and twelve private DHT nodes. Each container has a read-only root, temporary state and only NET_ADMIN for namespace setup. Agents and fixtures run as UID 1000. No ports are published. There are no host filesystem mounts or host network namespaces.

The first check establishes an HTTP and TCP session in parallel under baseline conditions. Each subsequent trial changes the client's kernel-selected source address, which changes its translated address. It waits for both routes to reconnect automatically before issuing new requests. The client checks the exact HTTP body and status, compares a fresh 16 KiB random TCP echo, and checks both route types. Gateway counters must show at least 16 KiB from the new translated address to the simulated host. Only test IPs are used even though Peerway displays the routed path as public IPv4.

| Profile | Conditions during handoff |
| --- | --- |
| baseline | Stateful NAT on both sides, no added delay |
| latency | 30 ms delay per direction |
| loss | 30 ms and 1% independent packet loss per direction |
| outage | 100% loss across the change, restored after two seconds |
| random | 25 ms per direction and randomized source ports for new host mappings. Both peers must report randomized host NAT |

## Read the results

The development machine saves JSON Lines under `tmp/netlab/`. Each trial records first and last connection times from the agent's confirmed IPv4 change, disconnect counts, path reuse, successful control timings and application checks. Timing excludes OS detection and the post-recovery traffic checks. The outage starts before detection. The recovery deadline covers detection and recovery, with a separate socket timeout for payload checks. The runner exits nonzero on setup errors, failed trials or timeouts. Percentiles use nearest rank across successful trials. With fewer than 20 trials p95 is the maximum.

Compare two completed reports for the same profiles with `python3 tests/netlab/compare.py BEFORE.jsonl AFTER.jsonl`. Compare success counts before interpreting time changes. A single run cannot distinguish noise from a regression. For equivalent comparisons, keep the host, trial counts, profile order and timeout unchanged.

The runner removes its containers and networks on normal exit and handled interruptions. If the machine or runner crashes, inspect Docker resources named `pwlab-<run-id>-*` and remove only the affected run. The lab exercises Linux agents on synthetic paths. It does not emulate iOS, macOS interface selection, a production dual-WAN router, or the timing of public discovery. Retain occasional end-to-end hotspot checks.
