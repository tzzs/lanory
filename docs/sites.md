# Multi-site topology

Open **Topology → Multi-site topology** for a point-in-time network report.
Export downloads the local graph as JSON, including device names, primary
addresses, stable node IDs, port identifiers and dated link evidence. Treat
the file as private. Neither adapter credentials nor raw evidence are included.
Import sends the file to your Lanory server for validation, then displays the
connections and node states until the dialog closes. It does not populate a
device table, restore pinned positions, overwrite local data or start probes.
Use a stopped-service database backup for full recovery.

## Connecting sites

Run one Lanory instance on each subnet. Each instance discovers and monitors
its own network with its own permissions. Put the hub behind HTTPS with a
certificate trusted by each agent. Use a separate randomly generated key for
every site, for instance the output of `openssl rand -hex 32`. Pass the values
via a private process environment, not a CLI argument, URL, browser or YAML.
The hub must use bearer authentication. Keep `auth.allow_lan` disabled for
authenticated deployments.

| Process | Environment variable | Value |
| --- | --- | --- |
| Hub | LANORY_AGENT_KEYS | JSON object mapping site names to their distinct keys, for example `{"lab":"<lab-key>","office":"<office-key>"}` with placeholders replaced |
| Agent | LANORY_AGENT_HUB | HTTPS base URL such as `https://hub.example.org` |
| Agent | LANORY_AGENT_NAME | One site name from the hub, such as `lab` |
| Agent | LANORY_AGENT_TOKEN | Only the key for that site |

Names match `[a-z][a-z0-9-]{0,31}`. Configure up to 32 keys of 32–256
characters. Restart the relevant process after changing keys. Appliance
service managers need to pass these variables to the daemon. The stock UCI
form does not store them. On Linux, use a root-only systemd EnvironmentFile.

At startup and once a minute an agent pushes only its local graph. No redirect
is followed. Errors are retried on the next interval. The hub keeps one
snapshot per name in SQLite. Select **Remote sites** to refresh the list and
select a site to see the last graph. Compare the receive time on the hub with
the agent's generation time. A disconnected site retains the last report.
Equal IPs on different sites remain distinct. There is no inferred link between
sites. Unverified links include their status and last observation time.

Remove a site key and restart the hub to revoke access. Delete its report in
the dialog to remove the stored graph. Deletion alone allows the next report
to repopulate it. Demo mode never uploads live data or exposes saved reports.
