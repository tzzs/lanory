# Architecture

Lanory is a single Go process that serves an embedded React frontend, a REST API
and an SSE stream, backed by one SQLite file. This document describes the moving
parts, the data model, and — importantly — what is actually implemented today.

- [Shape of the system](#shape-of-the-system)
- [Current status](#current-status)
- [Data flow](#data-flow)
- [Packages](#packages)
- [Data model](#data-model)
- [Concurrency and scheduling](#concurrency-and-scheduling)
- [Storage and flash wear](#storage-and-flash-wear)
- [Invariants](#invariants)
- [What is deliberately absent](#what-is-deliberately-absent)

## Shape of the system

```
                    ┌──────────────────────────────────────────┐
   browser ────────▶│  internal/api  (net/http, Go 1.22 mux)   │
   (SSE)   ◀────────│  REST · SSE · embedded frontend · auth   │
                    └───────────────┬──────────────────────────┘
                                    │ provider interfaces
        ┌───────────────────────────┼──────────────────────────────┐
        │                           │                              │
┌───────▼────────┐        ┌─────────▼────────┐          ┌──────────▼─────────┐
│ internal/      │        │ internal/        │          │ internal/          │
│ discovery      │        │ topology         │          │ monitoring         │
│ collectors     │        │ graph + layout   │          │ probes + state     │
└───────┬────────┘        └─────────┬────────┘          └──────────┬─────────┘
        │  []discovery.Result       │ reads                        │ writes
        ▼                           │                              │
┌───────────────────┐               │                              │
│ internal/device   │               │                              │
│ identity engine   │               │                              │
└─────────┬─────────┘               │                              │
          │ UpsertDevice / ...      │                              │
          └───────────────┬─────────┴──────────────────────────────┘
                          ▼
                 ┌──────────────────┐        ┌──────────────────────┐
                 │ internal/database│◀──────▶│ SQLite (WAL, one file)│
                 │ Store            │        └──────────────────────┘
                 └──────────────────┘
                          ▲
                          │ model.* entities
                 ┌────────┴─────────┐      ┌───────────────────────┐
                 │ internal/events  │      │ internal/adapters     │
                 │ in-process bus   │      │ generic · xiaomi      │
                 └──────────────────┘      └───────────────────────┘
                 ┌──────────────────┐
                 │ internal/demo    │  Demo Mode dataset + loader
                 └──────────────────┘
```

The important structural decision: **`internal/model` is the contract.** The
database, the collectors, the topology engine, the API and the TypeScript
frontend all mirror those types. (The topology graph keeps one private `Edge`
type of its own — that is the only deliberate exception.) `docs/api.md` is the
binding contract; `web/src/types/api.ts` is its TypeScript half.

## Current status

This table is the honest answer to "does this work?". "Implemented" means the
package has tests that exercise real behaviour derived from
`fixtures/easepi-r1/`. "Verified externally" means it was run against real
hardware or a real build system — which, for packaging, it has not been.

| Area | Package | Status | Evidence |
| --- | --- | --- | --- |
| Domain model | `internal/model` | implemented | compiles, used everywhere |
| SQLite persistence + migrations | `internal/database` | implemented | `database_test.go` |
| Configuration (YAML + env + DB) | `internal/config` | implemented | unit tests |
| Event bus (SSE fan-out) | `internal/events` | implemented | used by API + monitoring |
| Discovery contract | `internal/discovery` | implemented | interface + registry tests |
| OpenWrt interface/UCI/ubus collector | `internal/discovery/openwrt` | implemented | parser tests vs fixtures |
| Bridge FDB collector | `internal/discovery/fdb` | implemented | fixture tests, noise filtering |
| ARP / NDP collectors | `internal/discovery/arp`, `ndp` | implemented | fixture tests |
| DHCP lease collector | `internal/discovery/dhcp` | implemented | fixture tests |
| LLDP collector | `internal/discovery/lldp` | implemented, opt-in | parser tests; no multicast network tested |
| Wireless and SSDP | `internal/discovery/wireless`, `ssdp` | opt-in | association and announcement fixtures |
| Port traffic | `internal/monitoring`, `internal/database` | implemented | [counter windows and limits](traffic.md) |
| Site reports | `cmd/lanory/agents.go`, `internal/api` | opt-in | [isolated snapshots](sites.md) |
| Vendor exports | `internal/adapters/snapshot` | manual | [formats and API](adapters.md) |
| mDNS collector | `internal/discovery/mdns` | implemented, opt-in | parser tests; no multicast network tested |
| Device Identity Engine | `internal/device` | implemented | precedence + merge tests |
| Topology builder | `internal/topology` | implemented | graph tests vs fixtures |
| Layout (tree, pinning) | `internal/topology` | implemented | layout tests |
| Probe engine + state machine | `internal/monitoring` | implemented | scheduler + state tests |
| Neighbour-table cross-check | `internal/monitoring` | implemented | parses /proc/net/ |
| Internet connectivity | `internal/monitoring` | implemented | aggregation tests |
| REST + SSE API | `internal/api` | implemented | route tests |
| Static frontend embedding | `internal/api` | implemented | SPA fallback tests |
| Frontend | `web/` | implemented | typecheck + unit tests |
| Demo Mode | `internal/demo` | implemented | idempotency, interruption and restart tests |
| Generic router adapter | `internal/adapters/generic` | implemented | HTTP test server |
| Xiaomi router adapter | `internal/adapters/xiaomi` | implemented | fake device; **no real hardware** |
| Adapter registry | `internal/adapters/registry` | implemented | isolation tests |
| OpenWrt package | `packaging/openwrt` | direct `.ipk`/`.apk` packages built and format-checked | isolated ARM64 apk and x86_64 opkg tests, SDK pending |
| LuCI companion | `packaging/openwrt/luci-app-lanory` | **built** | `make packages-luci`; ACL + menu.d verified, live login test pending |
| systemd unit | `packaging/linux` | unit checked in CI | service start and upgrade need a Linux host |
| CI | `.github/workflows/ci.yml` | active | [baseline run](https://github.com/tzzs/lanory/actions/runs/48116072694), [acceptance matrix](acceptance.md) |

Two further honest notes:

- `internal/api/ifaces.go` and `internal/demo/store_compat.go` retain compatibility
  paths that query interfaces directly through `store.DB()`. The store's current
  interface queries include the `SELECT` keyword; these paths are not evidence of
  a current SQL defect.
- Migrations `0002_event_foreign_keys.sql` and
  `0003_probe_device_nullable.sql` rebuild the event and probe tables with nullable
  foreign-key columns. This allows SQLite's `ON DELETE SET NULL` action to work;
  the original schema defect is retained in migration history, not in the current
  schema.

## Data flow

### One discovery run

```
scheduler tick
   │
   ├─ for each enabled collector (bounded worker pool)
   │     collector.Collect(ctx) → []discovery.Result
   │     every Result carries: Kind, Source, ObservedAt and one payload
   │
   ├─ for each Result, in order
   │     identity.Resolve(Ingest{...}) → *model.Device, created, error
   │         merge precedence: strong id > MAC > history > hostname > IP
   │         writes: devices, device_identities, device_addresses, device_sources
   │
   ├─ interface results → network_interfaces (+ roles, speeds, counters)
   ├─ link results      → topology_edges (via the topology engine, with confidence)
   ├─ raw evidence      → discovery_evidence (truncated at 4 KiB)
   │
   ├─ bus.PublishDiscoveryCompleted(...)
   └─ bus.PublishTopologyUpdated("discovery")
```

A collector that fails is recorded in the run summary and the run continues. A
collector that is not supported on this host (`Supported() == false`) is skipped
silently — that is the normal state of, say, the DHCP collector on a host without
dnsmasq.

### One probe run

```
probe scheduler (per target, its own interval)
   │
   ├─ executor.Execute(ctx, target) → ProbeRecord{Result, Method, Source}
   │     icmp → tcp → http fallback chain, bounded by timeout
   │
   ├─ state machine: consecutive failures / successes
   │     offline only after failure_threshold consecutive failures
   │     online again only after recover_confirm successes
   │
   ├─ store.SaveProbeResult + store.UpdateProbeRuntime
   ├─ device engine SetOnline / SetOffline / MarkSleeping / SetUnknown
   └─ bus.PublishProbeCompleted + device.* event
```

Network probes (`kind: network`) never move a device's state: "the Internet is
reachable" says nothing about whether the printer is on.

### One API read

Handlers never compute network state on the fly except for the topology, which is
derived from stored rows. The overview endpoint aggregates: device counters,
interface statuses, logical networks, anomalies, recent events. It reads the
effective demo flag from startup configuration or a persisted sample marker
and sets `Overview.DemoMode`, so a UI that shows simulated data always has the
flag to badge it.

## Packages

The import boundaries between packages — what each package must never import —
are enforced by `internal/archguard` (`TestImportBoundaries`,
`TestCollectorsDoNotImportEachOther`), which runs as part of `go test ./...`.
Every exported symbol also carries a doc comment
(`TestExportedSymbolsAreDocumented`), and the direct dependency set is pinned
(`TestDirectDependencies`).

## Data model

```
devices ──┬── device_identities     (mac | dhcp_client_id | hostname | vendor | fingerprint)
          ├── device_addresses      (ipv4 | ipv6, one row per address)
          ├── device_sources        (which collectors ever saw it)
          ├── network_interfaces ──── device_addresses (interface_id)
          ├── topology_edges        (source_id, target_id, both optional interfaces)
          ├── probe_targets ──────── probe_results
          └── network_events

discovery_evidence   (collector, subject_type, subject_id, raw_data)
topology_layout      (node_id → x, y, pinned)
app_settings         (key, value)  ← includes "demo_mode"
```

### Why identity is separate from address

An IP is not an identity: DHCP reassigns it, IPv6 rotates its suffix, and two
devices can swap addresses overnight. `Device.PrimaryIPv4` is a cache for display;
the truth is in `device_addresses`, with `first_seen` / `last_seen`.

The identity engine's precedence (strongest first):

1. strong identity: DHCP client id, LLDP chassis id, vendor serial;
2. MAC address;
3. historical association (a MAC previously linked to this device);
4. hostname;
5. IP address;
6. other fingerprints.

Hostname and IP alone are never sufficient for a merge — both change and both can
be reused. A randomised MAC (locally administered bit set) is recorded with
reduced confidence (×0.6) and is never used as a long-lived identity.

### Why edges carry confidence

An edge means "these two things are related", and there are at least six ways to
know that, with very different reliability:

| Evidence | Base confidence |
| --- | --- |
| User asserted it | 1.00 |
| LLDP neighbour advertisement | 0.95 |
| DHCP server assigned the address to the MAC | 0.85 |
| ARP/NDP exchange observed | 0.80 |
| Bridge FDB learned the MAC on a port | 0.70 |
| mDNS announcement | 0.60 |
| Both endpoints share a subnet | 0.30 |

The topology engine combines evidence and marks edges below
`topology.unverified_edge_threshold` (default 0.6) as `unverified`, which the UI
draws dashed. A locked or user-confirmed edge is never overwritten by an
inference; a conflicting inference is surfaced instead.

## Concurrency and scheduling

- **One SQLite connection pool** with `MaxOpenConns(4)`. Writes are serialised by
  SQLite itself; the pool is small on purpose, because a router has little
  memory and `SQLITE_BUSY` storms are worse than a short queue.
- **Discovery runs on a bounded worker pool** (`discovery.max_concurrency`,
  default 16, clamped to 32 by the registry). Collectors run concurrently; the
  *result application* is sequential, because the identity engine merges state.
- **Probes run per target**, each on its own interval, with a bounded executor.
  A probe never blocks a discovery run.
- **The event bus never blocks a producer.** Subscribers have a bounded channel;
  a slow subscriber is dropped rather than applying backpressure to the discovery
  loop. Clients reconnect and use `seq` to detect gaps.
- **HTTP handlers have a request timeout** (30 s) and a body size limit. SSE
  connections are exempt from the request timeout and send a heartbeat comment
  every 15 s so proxies do not drop them.

## Storage and flash wear

The target is a router with a small flash device. Design decisions follow from
that:

| Decision | Reason |
| --- | --- |
| `modernc.org/sqlite` (pure Go) | no cgo, so one static binary for ARM/x86/riscv and no libsqlite3 on the device. **Cost:** `modernc.org/libc` has no MIPS syscall layer, so MIPS routers are unsupported. See [deployment](deployment.md#mips-is-not-supported). |
| WAL, `synchronous=NORMAL`, `wal_autocheckpoint=256` | fewer fsyncs per write; a power loss can lose the last transaction, never corrupt the database |
| batch writes per discovery run (default 10 min) | one transaction per run instead of one per row |
| evidence truncated at 4 KiB | raw `ip`/`bridge` output stays small |
| retention pruning (`retention_days`, default 30) | startup and scheduled pruning of probes, events and evidence, separate 24h traffic history |
| no log file by default | `/var/log` is tmpfs on OpenWrt; a rotating file on flash wears it out |

The database file plus its WAL is the only persistent state. Copying
`/var/lib/lanory/lanory.db*` while the service is stopped is a complete backup.

## Invariants

The rules the code is written to preserve are enforced by the tests that name
them, not by this document:

- A collector never fails the run, and an unsupported source is not an error —
  `internal/discovery/registry_test.go` (`TestRegistryOneFailureDoesNotAbortOthers`,
  `TestRegistrySkipsUnsupported`).
- A never-probed device stays `unknown`; offline requires repeated failure —
  `internal/monitoring/state_test.go`.
- A network probe never changes a device state —
  `internal/monitoring/scheduler_test.go` (`TestNetworkProbeDoesNotChangeDeviceState`).
- User intent wins over discovery — `internal/topology/update_test.go`
  (`TestUpdateKeepsUserConfirmedEdge`), `internal/device/identity_resolve_test.go`.
- Simulated data is labelled — `internal/demo/demo_test.go` and
  `scripts/ci/assert_demo_mode.py` in CI.
- Credentials never leave memory and no credential is ever guessed —
  `internal/adapters/adapters_test.go`, `internal/adapters/*/*_test.go`.
- The event bus never blocks a producer — `internal/events/bus_test.go`.
- Raw evidence is truncated at 4 KiB — `internal/database/invariants_test.go`.

Two rules remain prose, because no check can express them. When a change seems
to require breaking one, the design is wrong, not the invariant.

1. **Discovery is read-only.** No collector executes a command that changes
   network state. The active scan path only sends probes, and it is opt-in.
2. **No fabricated topology.** A switch behind eth1 without LLDP is not a node;
   it is an unresolved segment. The UI must show what is actually known.

## What is deliberately absent

- **No Redis, no Postgres, no message queue.** The event bus is in-process; SQLite
  is the queue for everything that must survive a restart.
- **No Node/Python at runtime.** The frontend is built ahead of time and embedded.
- **No cloud, no accounts, no telemetry.** There is no code path that opens an
  outbound connection except a probe you configured, an adapter you enabled or a configured HTTPS agent hub.
- **No writing to the router.** Not even a "convenience" DHCP reservation feature.

## Measured resource usage

The specification asks for CPU, memory, database growth, scan duration and
concurrency testing, and explicitly forbids inventing low-memory numbers. The
measurements below come from `make bench` and `make resource-test`, which run as
part of the normal test suite (`internal/resourcetest`).

They were taken on a **developer machine (Apple silicon, darwin/arm64)**, not on a
router. They are representative of the algorithmic cost, not of absolute router
performance — the same code on a 1 GHz MIPS-like core will be several times
slower in wall-clock terms while the complexity stays the same.

| Operation | Cost | Why it matters |
| --- | --- | --- |
| `UpsertDevice` (write) | ~80–130 µs/op | the dominant per-tick cost, bound by flash writes |
| `SaveEvent` (history write) | ~135 µs/op | one row per state transition, not per poll |
| `Service.Build()` (topology) | ~1.5 ms/op | the graph the UI polls every 15 s |
| Overview aggregate query | ~0.5 ms/op | stat tiles + device list page |
| SSE publish, 4 subscribers | ~3 µs/op | fan-out is effectively free |

Scale and retention behaviour:

| Property | Result |
| --- | --- |
| Topology build for 250 devices | 5 ms, 200 nodes — comfortably inside a 15 s poll |
| 100 consecutive builds over 200 devices | heap delta **−38 KiB** (no retained graphs) |
| 25 discovery ticks observing the same 3 devices | still 3 rows, not 75 |
| Retention pruning of 200 old + 50 recent events | removes exactly 200 |

The memory test asserts only that the heap does not grow by more than 64 MiB over
100 builds, which is a leak detector rather than a performance target. Publishing
a precise "runs in N MB" figure without measuring on the target hardware would be
dishonest, so none is published.

### What the measurements exposed

The original schema declared `network_events.device_id` as `NOT NULL DEFAULT ''`
with `ON DELETE SET NULL`, which SQLite could not satisfy when a device was
deleted. Migration `0002_event_foreign_keys.sql` rebuilds the table with nullable
reference columns, and `TestHistorySurvivesDeviceDeletion` guards the behaviour.

## How a device state is decided

The state machine never reports a device as offline on the strength of a single
failed probe. The rules, in the order they are applied:

1. **The probe source must be reachable.** If the router itself lost its
   connectivity, a failed probe says nothing about the device and the state
   becomes `sleeping` with that as the reason.
2. **The neighbour table has the last word.** An address with a complete entry
   in `/proc/net/arp` means the kernel exchanged traffic with it recently. The
   device is on the segment; it just does not answer this probe method. That is
   `sleeping`, with the reason naming the neighbour table. This is what keeps a
   Windows machine, a sleeping phone and a printer without an ICMP stack from
   being reported as offline.
3. **An intermittent pattern is power saving.** A device that answers
   sometimes and not others is `sleeping`, not offline.
4. **Only a run of failures with no recent success is offline.** The run length
   is `monitoring.failure_threshold` (three by default) and coming back requires
   `monitoring.recover_confirm` successes.

An address the kernel could not resolve has a zero flag and a zero MAC in the
neighbour table. It proves nothing and is ignored.

The distinction matters on a real network: on the reference router, nine of the
eighteen devices answer echo requests, four are IPv6-only hosts the router has
no route to, and five are present but silent. The last group is reported as
`sleeping` with a reason that says why, and none of them is reported offline.
