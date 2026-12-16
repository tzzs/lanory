# Deployment

Two deployment targets, in order of how well they fit Lanory:

1. **OpenWrt / iStoreOS on the router** — the supported production path. Lanory
   sits where the bridge is, so it sees the real ports.
2. **A generic Linux host** (systemd) — a Raspberry Pi, an x86 mini PC, a NAS.
   Works for monitoring; layer-2 detail depends on where the host sits.

- [Requirements](#requirements)
- [OpenWrt / iStoreOS](#openwrt--istoreos)
- [Generic Linux](#generic-linux)
- [Configuration reference](#configuration-reference)
- [Reverse proxy](#reverse-proxy)
- [Authentication](#authentication)
- [Backup and restore](#backup-and-restore)
- [Upgrade](#upgrade)
- [Resource usage](#resource-usage)
- [Diagnostics](#diagnostics)
- [Embedding in LuCI](#embedding-in-luci)
- [What is verified](#what-is-verified)

## Requirements

| | Minimum | Comfortable |
| --- | --- | --- |
| CPU | armv7, i386, riscv64, ppc64le, s390x | arm64 or x86-64 |
| CPU **not supported** | **MIPS / MIPS64** | — |
| RAM | 64 MiB free | 256 MiB free |
| Disk / flash | 30 MiB binary + database | 100 MiB |
| Kernel | Linux with `/proc` and `/sys` | + `bridge` and `iproute2-ip-full` |
| Runtime deps | none (static binary) | — |

Lanory is a single static binary. It needs no Redis, Postgres, Node.js, Python or
libc beyond the kernel ABI. The frontend is embedded.

### MIPS is not supported

The storage layer is `modernc.org/sqlite`, a pure-Go translation of SQLite. It
depends on `modernc.org/libc`, which has no system-call implementation for MIPS.
The database package therefore does not compile for `linux/mips`, `linux/mipsle`,
`linux/mips64` or `linux/mips64le`:

```
$ GOOS=linux GOARCH=mips CGO_ENABLED=0 go build ./internal/database/
package github.com/lanory/lanory/internal/database
	imports modernc.org/sqlite
	imports modernc.org/libc
	imports modernc.org/libc/errno: build constraints exclude all Go files
```

Most OpenWrt devices sold today are ARM (aarch64 / armv7) or x86; those are
supported. A MIPS port needs either a cgo build linked against the target
`libsqlite3` (which OpenWrt ships as a package) or a different storage backend.
Neither exists in this tree.

Check before you install:

```sh
uname -m                 # aarch64 / armv7l / x86_64 → supported
                         # mips / mips64          → not supported
```

## OpenWrt / iStoreOS

The full procedure, including the APK build with the OpenWrt SDK, dependency
declarations and upgrade semantics, is in
**[packaging/openwrt/README.md](../packaging/openwrt/README.md)**.

Short version, on the device:

```sh
# OpenWrt 25.x / iStoreOS: use the generated APK for the target architecture
scp dist/packages/aarch64_generic-lanory-<version>.apk root@192.168.100.1:/tmp/
ssh root@192.168.100.1 'apk add --allow-untrusted /tmp/aarch64_generic-lanory-<version>.apk'
ssh root@192.168.100.1 "uci set lanory.main.enabled='1' && \
  uci set lanory.main.listen='0.0.0.0' && \
  uci set lanory.main.port='8787' && \
  uci commit lanory && \
  /etc/init.d/lanory enable && \
  /etc/init.d/lanory start && \
  logread -e lanory | tail -30"
```

Then <http://192.168.100.1:8787/>. The direct packager names service APKs as
`<openwrt-arch>-lanory-<version>.apk`, for example
`aarch64_generic-lanory-<version>.apk`; the default version comes from the root VERSION file.
On older OpenWrt releases, the compatibility package is
`lanory_<version>_aarch64_generic.ipk` and is installed with `opkg install`; this
is not the default path for OpenWrt 25.x / iStoreOS.

Paths:

| Path | Content |
| --- | --- |
| `/usr/bin/lanory` | the binary |
| `/etc/config/lanory` | UCI configuration (the file to edit) |
| `/etc/lanory/config.yaml` | generated from UCI on every start |
| `/etc/lanory/token` | optional auth token, mode 0600, exported as `LANORY_AUTH_TOKEN` |
| `/var/lib/lanory/lanory.db` | SQLite database, preserved on upgrade and uninstall |

> **Status:** the direct packager produces `.ipk` and `.apk` archives and
> `make package-check` validates their structure and packaged binaries. The
> OpenWrt SDK build and installation on a real device remain unverified. Verify
> the SDK version against your OpenWrt 25.12 / iStoreOS 25.12.5 release before
> deploying.

## Generic Linux

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o lanory ./cmd/lanory
sudo install -Dm0755 lanory /usr/bin/lanory
sudo install -Dm0644 packaging/linux/lanory.service /etc/systemd/system/lanory.service
sudo install -d -o lanory -g lanory -m 0750 /var/lib/lanory
sudo install -d -o root -g lanory -m 0750 /etc/lanory
sudo install -m 0640 -g lanory packaging/linux/config.yaml /etc/lanory/config.yaml
sudo systemctl daemon-reload
sudo systemctl enable --now lanory
journalctl -u lanory -f
```

The unit grants `CAP_NET_RAW` (ICMP) and nothing else. It is sandboxed with
`ProtectSystem=strict` and `ReadWritePaths=/var/lib/lanory`, so moving the database
requires editing the unit.

Details: [packaging/linux/README.md](../packaging/linux/README.md).

## Configuration reference

Layers, lowest to highest priority:

```
built-in defaults  <  config file (YAML)  <  environment (LANORY_*)  <  app_settings (Web UI)
```

The Web UI writes to the database, which is why a change made in the browser
survives a restart even if the YAML still has the old value.

### Server

| YAML | Env | Default | Notes |
| --- | --- | --- | --- |
| `server.host` | `LANORY_SERVER_HOST` | `0.0.0.0` | use `127.0.0.1` behind a proxy |
| `server.port` | `LANORY_SERVER_PORT` | `8787` | |
| `server.base_path` | `LANORY_SERVER_BASE_PATH` | `""` | e.g. `/lanory` |
| `server.web_dir` | `LANORY_SERVER_WEB_DIR` | `""` | empty = embedded frontend |

### Database

| YAML | Env | Default |
| --- | --- | --- |
| `database.path` | `LANORY_DATABASE_PATH` | `/var/lib/lanory/lanory.db` |
| `database.retention_days` | — | `30` |

### Discovery

| YAML | Env | Default | Notes |
| --- | --- | --- | --- |
| `discovery.enabled` | `LANORY_DISCOVERY_ENABLED` | `true` | |
| `discovery.interval` | `LANORY_DISCOVERY_INTERVAL` | `10m` | Go duration |
| `discovery.auto_detect_subnets` | `LANORY_DISCOVERY_AUTO_DETECT_SUBNETS` | `true` | |
| `discovery.max_concurrency` | `LANORY_DISCOVERY_MAX_CONCURRENCY` | `16` | 1–512 |
| `discovery.subnets` | — | `[]` | explicit extra CIDRs |
| `discovery.scan_timeout` | — | `500ms` | per host, active scan |
| `discovery.rate_limit` | — | `64` | probes/second |

### Collectors

`collectors.openwrt`, `.arp`, `.ndp`, `.dhcp`, `.fdb` default to `true`;
`.lldp`, `.mdns`, `.ssdp`, `.snmp`, `.scan` default to `false`.

### Monitoring

| YAML | Env | Default |
| --- | --- | --- |
| `monitoring.enabled` | `LANORY_MONITORING_ENABLED` | `true` |
| `monitoring.interval` | `LANORY_MONITORING_INTERVAL` | `60s` |
| `monitoring.timeout` | — | `3s` |
| `monitoring.failure_threshold` | — | `3` |
| `monitoring.recover_confirm` | — | `1` |
| `monitoring.interface_refresh` | — | `30s` |

### Auth and logging

| YAML | Env | Default |
| --- | --- | --- |
| `auth.enabled` | `LANORY_AUTH_ENABLED` | `false` |
| `auth.token` | `LANORY_AUTH_TOKEN` | `""` |
| `auth.token_file` | — | `""` |
| `auth.allow_lan` | — | `true` (config default) |
| `logging.level` | `LANORY_LOG_LEVEL` | `info` |
| `logging.file` | `LANORY_LOG_FILE` | `""` (log to stderr / journal / syslog) |

### Demo

| YAML | Env | Default |
| --- | --- | --- |
| `demo.enabled` | `LANORY_DEMO_MODE` | `false` |
| `demo.seed` | — | `easepi-r1` |

A complete annotated file: `packaging/linux/config.yaml`.

## Reverse proxy

Lanory serves the SPA and the API from one origin, so a proxy only needs to
forward everything:

```nginx
location /lanory/ {
    proxy_pass         http://127.0.0.1:8787/;
    proxy_http_version 1.1;
    proxy_set_header   Host              $host;
    proxy_set_header   X-Real-IP         $remote_addr;
    proxy_set_header   X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header   X-Forwarded-Proto $scheme;

    # SSE: no buffering, no timeout, no compression
    proxy_buffering    off;
    proxy_cache        off;
    proxy_read_timeout 3600s;
    gzip               off;
}
```

Set `server.base_path: "/lanory"` so generated URLs and redirects match. If the
proxy is not on loopback, add its address to `server.trusted_proxies` — otherwise
`X-Forwarded-For` is ignored (which is the safe default).

The one thing that breaks SSE behind a proxy is buffering: if live updates never
arrive but a page reload works, the proxy is buffering `text/event-stream`.

## Authentication

Three honest options:

1. **LAN only (default).** No token, no login. Fine when the router is only
   reachable from inside; dangerous if the port is forwarded or the LAN is
   untrusted (guest WiFi sharing the same subnet).
2. **Bearer token.** `LANORY_AUTH_TOKEN=<long random value>` or a token file with
   mode 0600. Every API request needs `Authorization: Bearer <token>`; the UI
   stores it in `localStorage`. `/api/v1/health` stays public so a monitor can
   check liveness without the secret.
3. **Reverse proxy auth.** Put the UI behind an authenticated proxy (Authelia,
   Traefik forward-auth, nginx basic auth) and bind Lanory to loopback.

Generate a token:

```sh
head -c 32 /dev/urandom | base64
```

Do not reuse the router's admin password. Lanory needs a secret of its own.

## Backup and restore

The database plus its WAL is the entire state:

```sh
# stop first so the WAL is checkpointed
/etc/init.d/lanory stop          # or: systemctl stop lanory
tar czf lanory-backup-$(date +%F).tgz -C /var/lib lanory/
/etc/init.d/lanory start
```

On SQLite with WAL, copying `lanory.db` alone while the service runs can miss
committed transactions. Stop the service, or copy all three files
(`lanory.db`, `-wal`, `-shm`).

Restore:

```sh
/etc/init.d/lanory stop
rm -f /var/lib/lanory/lanory.db*
tar xzf lanory-backup-2026-10-19.tgz -C /var/lib
chown -R lanory:lanory /var/lib/lanory   # generic Linux only
/etc/init.d/lanory start
```

An alternative is a SQL dump, which is portable across schema versions:

```sh
sqlite3 /var/lib/lanory/lanory.db ".backup /tmp/lanory.backup.db"
```

## Upgrade

- **OpenWrt:** install the new APK/IPK over the old one. `/var/lib/lanory` is
  preserved; migrations run at startup. The package manager does **not** restart
  the service, so the running process keeps the old binary until you run
  `/etc/init.d/lanory restart`. Confirm with `version` and `uptime_seconds` in
  `/api/v1/health`; a stale `version` after an upgrade means the restart did not
  happen. Details:
  [packaging/openwrt/README.md](../packaging/openwrt/README.md#restart-the-service-after-an-upgrade).
- **Generic Linux:** replace the binary, then `systemctl restart lanory`.

Migrations are versioned and forward-only (`internal/database/migrations`). There
is no downgrade path: keep the backup you made before upgrading.

## Resource usage

Observed on the development machine with the Demo Mode dataset (13 devices, 12
edges, 53 probe results), not measured on a router:

- binary: ~14 MiB stripped (`-ldflags "-s -w"`), arm64/mips smaller;
- RSS: grows with the dataset; tens of MiB for a 30-device home network;
- CPU: idle is effectively zero between runs; a discovery run is a few hundred
  milliseconds of parsing;
- writes: one transaction per discovery run, one per probe result, WAL checkpoint
  every 1000 pages.

If the router feels slower, raise `discovery.interval` to `30m` and
`monitoring.interval` to `300s` before suspecting a bug.

## Diagnostics

```sh
curl -fsS http://127.0.0.1:8787/api/v1/health
curl -fsS http://127.0.0.1:8787/api/v1/discovery/status | jq .
curl -fsS http://127.0.0.1:8787/api/v1/discovery/collectors | jq .
```

`/discovery/collectors` is the first thing to look at when a device is missing: it
shows, per collector, whether it is supported on this host, whether it is enabled,
when it last ran, how long it took, how many records it produced and the last
error.

Logs: `logread -e lanory` on OpenWrt, `journalctl -u lanory` on systemd.

## Embedding in LuCI

`luci-app-lanory` renders Lanory inside a LuCI page instead of linking out. The
host page builds an iframe pointing at `/embed/...` on the Lanory listener and
bootstraps it over `postMessage`:

| Message | Direction | Carries |
| --- | --- | --- |
| `lanory:session` | host → app | the bearer credential, held in frame memory |
| `lanory:host-context` | host → app | the host's language and theme, as a default |
| `lanory:ready` / `lanory:route` | app → host | bootstrap done / the route currently shown |

The credential never appears in a URL, the HTML source or `localStorage`: the
host reads it from a session-authenticated endpoint and passes it once, and the
app keeps it in memory for the lifetime of the frame.

The host context follows one rule: **follow the host until the user disagrees.**
A LuCI that is Chinese and light produces a Chinese light Lanory by default, so
the management UI reads as one surface. The moment the user picks a language or a
theme in Lanory's own Settings, that choice is persisted and the host stops being
followed. A theme LuCI does not map (an unmapped theme name) leaves the app on its
own setting rather than guessing. Argon and `material-dark` are treated as dark;
`bootstrap` and `material` as light.

The listener speaks plain HTTP. An HTTPS LuCI host therefore shows an explicit
standalone/HTTP-access fallback instead of attempting a mixed-content iframe; TLS
requires a proxy in front of the listener.

## What is verified

| Statement | Verified? |
| --- | --- |
| Go code builds and its tests pass | **yes** — run `make check` |
| the binary cross-compiles for amd64/arm64/armv7/386 | **yes** — `make release`, verified with `file` (static, correct ELF arch, frontend embedded) |
| the binary runs on the target architecture | **no** — no Linux host or router in the build environment |
| direct-packager `.ipk`/`.apk` archives build and pass format checks | **yes** — `make packages` and `make package-check` |
| the OpenWrt SDK buildroot produces the package | **no** — no OpenWrt SDK available |
| Demo Mode works end to end | **yes** — `internal/demo` tests + CI integration job |
| the package installs on iStoreOS 25.12.5 | **no** |
| the systemd unit passes `systemd-analyze verify` | **no** |
| resource usage on a router | **no** — desktop estimate only |
| LLDP / mDNS against a real network | **no** — parser tests only |
