# Router adapters

Open **Settings → Router adapters → Compare clients** with a Lanory bearer
token in live mode. The LAN exemption does not grant access. Choose a source,
preview the result, then follow a matched device into the topology inspector.
Lanory compares normalized MAC addresses with existing identities. Only an
unambiguous match gets a link. A preview leaves inventory, device status,
monitoring, and edges unchanged.

Each read is manual. The timestamp records the read, which may be much later
than the observation in an export. Check the original table's age before
drawing conclusions. Multiple rows for one MAC show the first occurrence.
The latest result per source is visible to other holders of the same Lanory
token until cleared, replaced, or the service restarts. Raw files and router
credentials are scoped to the request. Never include credentials in a table.

## Client tables

Select **TP-Link**, **ASUS**, or **Huawei** and paste a CSV or tab-separated
table including the header, or choose a UTF-8 text file. A spreadsheet can
supply the tab-separated text. Export support varies by model. Rename columns
to match a supported label if the firmware uses a different spelling. A MAC
column is required. IP, name, connection, SSID, band and signal are optional.
Rows must have the same number of columns as the header.

| Profile | Recognized column examples |
| --- | --- |
| All three | MAC, MAC Address, Name, Hostname, IP, IP Address, Connection, SSID, Band, RSSI |
| TP-Link | Client Name, Client MAC, Client IP, Radio Band, Connected To |
| ASUS | Client Name, Device Name, Interface |
| Huawei | HostName, HostMACAddress, HostIPAddress, InterfaceType, 终端名称, 接入方式 |

Sample TP-Link table with sanitized fixture identities

```csv
Client Name,Client MAC,Client IP,Connection,SSID,Radio Band,RSSI
iPhone,06-77-88-99-AA-D2,192.0.2.151,Wireless,home,5 GHz,-58
client-desktop,02-11-22-33-44-B7,192.0.2.116,Wired,,,
```

A read accepts up to 256 KiB and 512 client rows. Use unicast MACs, valid
IP literals and negative integer RSSI values in dBm. Unrecognized columns
are ignored. Blank fields stay unknown. A malformed row rejects the whole
table. Only fields observed in valid records contribute to the capabilities
shown in Settings.

## SNMP bridge tables

Choose **SNMP** for the numeric `dot1dTpFdbPort` column from a BRIDGE-MIB
export. Supply just that column in the following text format.

```text
.1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.183 = INTEGER: 2
```

This maps `02:11:22:33:44:b7` to bridge port 2. The six decimal OID suffix
components encode the MAC address. Zero-valued ports are skipped. A bridge
port alone cannot identify a physical socket or prove a direct connection.
See [RFC 4188, BRIDGE-MIB](https://www.rfc-editor.org/rfc/rfc4188.html#page-25).
The export profile sends no SNMP traffic. Lanory accepts no community strings.

## Direct SNMPv3 read

Choose **SNMPv3 · Read bridge directly** over HTTPS or localhost. Enter one
authorized private IP and an existing read-only account restricted to the
`dot1dTpFdbPort` column. Use the default SNMP context and USM `authPriv`
with [SHA-256](https://www.rfc-editor.org/rfc/rfc7860.html) and
[AES-128](https://www.rfc-editor.org/rfc/rfc3826.html). The username takes
1–32 bytes and each passphrase takes 8–128 bytes. Use separate, strong
authentication and privacy passphrases. Protect the browser-to-Lanory
connection as described below, even when the device connection is encrypted.

Lanory checks the destination against the same address guard as HTTPS,
then opens a connected UDP socket on port 161. One
[engine discovery](https://www.rfc-editor.org/rfc/rfc3414.html#section-4)
message precedes the encrypted GETBULK requests. This initial exchange
contains no account or passphrases. Only authenticated and encrypted
responses can contribute bridge rows. The reader stops at the end of the
column and discards any following columns in the same packet.

A read allows five seconds overall, two seconds per response, up to 33
pages of 16 bindings, 8 KiB per datagram and 512 displayed clients.
`requests` includes discovery. A read that reaches the page or client
limit can report `truncated: true`. Malformed table entries invalidate the
read. There are no retries, writes, background polls or protocol fallbacks.
The `collectors.snmp` flag stays reserved. The direct reader uses
[GoSNMP](https://pkg.go.dev/github.com/gosnmp/gosnmp@v1.47.0) for BER and
USM with its process-wide password cache disabled.

To exercise the encrypted exchange without a router, set `LANORY_TEST_SNMPD`
to the absolute path of a Net-SNMP daemon with SHA-256 support and run
`go test -count=1 -run TestNetSNMP -v ./internal/adapters/snmpv3`.
This optional test starts an isolated loopback agent on an ephemeral port
with synthetic credentials and two bridge rows. It ignores system profiles.

## One-time HTTPS reads

Open Lanory over HTTPS or on localhost to enable the credential fields.
When using a reverse proxy, disable request-body logging and persistent
caching for these routes. Clients calling the API directly should also use a
private TLS connection or a local tunnel. Lanory's built-in HTTP listener
does not encrypt the incoming API request.

Each outbound request targets an explicitly entered private IP accepted by
Lanory's address guard, on TCP 443. The server certificate must cover the
IP and chain to a trusted root. No redirects, login flow, fallback passwords,
plaintext downgrade, scheduled requests or retries are performed. A read
has a five-second budget. HTTP 401 or 403 stops the read.

| Source | Authorized endpoint | Credential |
| --- | --- | --- |
| Generic | HEAD / to check HTTPS reachability only | Basic username and password |
| Xiaomi | Fixed MiWiFi status, interface and client GET paths | Bearer token |
| [Omada](omada.md) | One site's active clients via the controller Open API | Read-only access token |
| TP-Link | GET /lanory/exports/tplink.csv | Export server bearer token |
| ASUS | GET /lanory/exports/asus.csv | Export server bearer token |
| Huawei | GET /lanory/exports/huawei.csv | Export server bearer token |
| SNMP | GET /lanory/exports/snmp.txt | Export server bearer token |

For the last four rows, enable **Read from an authorized HTTPS export server**
and provide the IP and read-only token of a server you operate. These paths
are the Lanory interchange convention. A server must already publish the
corresponding table above. Stock vendor firmware may have entirely different
interfaces. The export profiles do not log in to vendor firmware.
Use the file option if no export endpoint exists. Xiaomi support is limited to
compatible responses from the fixed paths in
[the Xiaomi adapter](../internal/adapters/xiaomi/xiaomi.go). Hardware
compatibility is unverified. Tests use simulated responses.

## API

All paths require `Authorization: Bearer <Lanory token>`. POST and DELETE
also require `X-Requested-With: XMLHttpRequest`. Send JSON request bodies and
keep credentials out of URLs and application settings.

| Method and path | Result |
| --- | --- |
| GET /api/v1/adapters | Supported vendor IDs and latest reports, without contacting any endpoint |
| POST /api/v1/adapters/read | One manual read, returning a normalized report |
| DELETE /api/v1/adapters/{vendor} | Forget this source's report, returning HTTP 204 |

Use `vendor` with one of `tplink`, `asus`, `huawei`, `snmp`, `snmpv3`,
`omada`, `generic`, or `xiaomi`. For a local export, supply `snapshot` and
omit the other fields.

```json
{"vendor":"asus","snapshot":"Name,MAC Address,Interface\nclient-desktop,02:11:22:33:44:b7,Wired"}
```

For HTTPS, provide `address` and `secret` instead of `snapshot`. The
`generic` profile also requires `username`. The `omada` profile requires
`controller_id` and `site_id`. For `snmpv3`, send `address`, `username`,
`secret` (authentication passphrase) and `privacy_secret` (privacy
passphrase). Ports and algorithms are fixed by the selected profile.
A successful
API response includes `outcome`, `checked_at`, `requests`, `capabilities`
and `clients`. Check `outcome` for `snapshot`, `read`, `reachable`, `rejected`,
`unsupported` or `unreachable`. HTTP 200 alone does not mean the router
accepted the credentials. HTTP 400 signals invalid input and HTTP 409 means
another manual read is in progress.
