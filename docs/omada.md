# TP-Link Omada Open API

Use **Settings → Router adapters → Compare clients → TP-Link Omada · Open API**
to compare one site's clients against Lanory's inventory by MAC address.
This is a manual preview. It leaves the controller, inventory, device status
and topology unchanged. The [TP-Link CSV import](adapters.md#client-tables)
remains available for offline comparison.

## Before you read

1. Check the controller's **Global View → Settings → Platform Integration →
   Open API → Online API Document**. Look for **Get client list**
   (`getGridActiveClients`). Controller releases can differ. Check the
   [Omada access guide](https://support.omadanetworks.com/en/document/139218/)
   for permissions and the location of the Omada ID.
2. Have the **Omada ID**, **Site ID** and a short-lived OAuth access token
   ready. Grant client viewing rights for this site only. Use the access
   token value alone, without a header prefix. Keep passwords, client secrets,
   refresh tokens and API keys out of Lanory. Lanory cannot inspect a token's
   privileges or expiration and never issues or refreshes tokens.
3. The controller must expose its Open API over **HTTPS on port 443** at
   one private IP that Lanory allows. Its certificate must cover that IP
   and chain to a CA trusted by the Lanory host. A controller listening only
   on another port, a public cloud address or an untrusted certificate is
   incompatible with this reader.
4. Open Lanory through HTTPS or localhost in live mode and authenticate
   with a Lanory bearer token. Enter the private IP, both IDs and the Omada
   token. Choose **Read once**.

## Scope and results

The Lanory request uses [the adapter API](api.md) at
`POST /api/v1/adapters/read`. Send `vendor` set to `omada`, `address`,
`controller_id` (Omada ID), `site_id` and `secret` (access token).
Both IDs accept 1–64 ASCII letters, digits, underscores or hyphens. The
server validates the IP against its authorized network scope before sending
one authenticated request.

```http
GET /openapi/v1/{omadacId}/sites/{siteId}/clients?page=1&pageSize=100
Authorization: AccessToken=<accessToken>
```

The operation and response fields follow the
[client list reference](https://shamalawy.github.io/omada-mcp/reference/client#getgridactiveclients)
and the [published copy of the controller schema](https://github.com/dfla-me/omada-mcp/blob/main/docs/openapi/omada-open-api-v1-spec.json).
The reader allows five seconds, 16 KiB of response headers and 1 MiB of
JSON. It never follows redirects, retries, queries additional sites or
requests more pages. A partial result means the controller reported more
clients than it returned on the first page. Absence from the preview does
not establish that a device is offline.

An HTTP 401 or 403 indicates rejection. On a controller error, an invalid
response or an unsupported version, check site access, token lifetime and
the controller's API document. A successful response needs `errorCode: 0`,
`result.totalRows` and `result.data`, with a unicast MAC for each client.
An empty site returns a successful empty list. Optional fields include an IP,
name, wired or wireless connection and online status. Wireless rows can also
show the SSID, AP, radio band and RSSI in dBm. The signal percentage is
never converted into RSSI.

The token, IDs and raw response are scoped to the request. Other authorized
Lanory users can see the most recent normalized Omada report in memory.
Choose **Clear result** to remove it. A new Omada result replaces the
previous one, even when reading another site.

The automated tests use simulated responses. They do not establish
compatibility with any particular controller installation.
