# Port traffic and history retention

Open **Monitoring → Port traffic** and choose a local interface and the last
hour, 6 hours or 24 hours. The chart defaults to WAN when one is available.
The solid line shows received traffic and the dashed line shows transmitted
traffic. Move the pointer over a measured interval or focus the graph and use
the arrow keys, Home or End to inspect the rate and end time.

## Interpreting the chart

Rates are averages in bits per second from the perspective of the interface on
the machine running Lanory. The interface cards show cumulative byte counters
and negotiated link speed separately. A bridge and its member ports can observe
the same traffic. Adding them may double-count bytes. Hardware offload may also
bypass a kernel counter. The chart cannot identify the clients behind a port.

The Linux link observer reads `statistics/rx_bytes` and `statistics/tx_bytes`
under each visible interface in `/sys/class/net`. The scheduled observer runs at
`monitoring.interface_refresh` (default 30 seconds). For each direction it
subtracts the start counter from the end counter, multiplies by eight and
divides by elapsed seconds. A zero delta is a valid sample. The first reading
after a restart establishes a new baseline.

A decreasing counter, a changed interface index, a missing interface or an
unreadable counter invalidates the interval. A backwards clock step or a gap
longer than two polling periods also resets the baseline. These gaps stay
blank. A reset and recovery entirely between two polls may go undetected.
Hosts without readable Linux counters have no measured series.

## Storage and retention

Migration `0008_port_traffic.sql` adds the local SQLite table `port_traffic`.
The scheduler saves at most one interval per interface per UTC minute under a
normally advancing clock, with one transaction for all ports due in a poll.
Longer refresh intervals produce fewer measurements. Reading the chart or
refreshing status never writes a traffic sample. The UI requests one selected
series at a time and refreshes every minute.

The live service runs cleanup on startup and hourly, even when automatic
monitoring is disabled. It removes traffic samples older than 24 hours and
applies `database.retention_days` (default 30) to probe results, network events
and discovery evidence. Deletion takes place at the next cleanup, so the
database can hold an extra hour of samples. SQLite can reuse freed pages
without shrinking the file immediately.

When automatic monitoring is off, stored points remain readable until they
expire. Demo mode neither samples the host nor exposes live traffic history.

## API

`GET /api/v1/monitoring/traffic?interface=eth1&range=1h` uses the same
authentication as the other monitoring endpoints. Supply one local interface
name. The optional `range` accepts `1h` (default), `6h` or `24h`. A missing
interface parameter or unsupported range returns HTTP 400. A valid name with
no matching data returns an empty `points` array.

An illustrative response follows.

```json
{
  "interface": "eth1",
  "range": "1h",
  "enabled": true,
  "demo_mode": false,
  "generated_at": "2026-01-01T12:00:00Z",
  "points": [
    {
      "timestamp": "2026-01-01T11:59:30Z",
      "interval_ms": 60000,
      "rx_bps": 84000,
      "tx_bps": 2800
    }
  ]
}
```

`enabled` reflects the automatic monitoring configuration. Points are sorted
by interval end time in UTC, oldest first, with a maximum of 1,441 points.
Each interval begins `interval_ms` milliseconds before its `timestamp`.
Demo responses set `demo_mode` to true, `enabled` to false and `points` to
an empty array.
