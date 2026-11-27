# NORCA Mock APM Server

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Go Report Card](https://goreportcard.com/badge/github.com/bacanoo-io/norca-mock-apm)](https://goreportcard.com/report/github.com/bacanoo-io/norca-mock-apm)

A lightweight, single-instance mock APM server for local development, integration testing, and CI/CD pipelines. It receives OpenTelemetry (OTel) **logs**, **metrics**, and **traces** over standard **gRPC OTLP (v1)** on a preconfigured port (default `:4317`) and persists them into separate directories and files for straightforward inspection and assertions.

---

## Features

- **Standard OTLP/gRPC Ingest:** Full support for `LogsService`, `MetricsService`, and `TraceService` endpoints.
- **Permissive Metadata Handling:** By default accepts arbitrary authorization tokens, headers, and metadata, capturing them alongside telemetry for test validation.
- **Optional Required Headers:** `--require-header key=value` turns on an auth check: requests without the header get gRPC `Unauthenticated`, are not stored, and are counted as rejected.
- **TLS and mTLS:** Plaintext by default; `--tls-cert`/`--tls-key` serve TLS (1.2 minimum), `--tls-client-ca` verifies client certificates. The negotiated TLS version, cipher, and the verified client identity are recorded per request.
- **gzip:** Accepts gzip-compressed requests and records each request's `grpc-encoding`.
- **Categorized Local Storage:** Saves incoming requests into distinct directories (`logs/`, `metrics/`, `traces/`) in Newline-Delimited JSON (NDJSON) format, as the protobuf JSON mapping with the proto field names (`resource_spans`, `trace_id`).
- **Single-Instance Lifecycle Control:** Robust CLI commands to manage the server lifecycle: `start`, `shutdown`, `restart`, `reset`, and `status`.
- **Zero Runtime Dependencies:** Compiles into a single standalone binary for Windows, Linux, and macOS.
- **Open Source:** Released under the permissive **MIT License**.

---

## Installation & Build

Requires **Go 1.26+** (the `go` line of `go.mod`).

```bash
# Clone the repository
git clone https://github.com/bacanoo-io/norca-mock-apm.git
cd norca-mock-apm

# Build the binary
go build -o norca-mock-apm ./cmd/norca-mock-apm
```

---

## CLI Usage

### 1. Start the Server
Start in foreground:
```bash
norca-mock-apm start -p 4317 --admin-port 4319 -d ./.norca-data
```

Start as a background daemon:
```bash
norca-mock-apm start -p 4317 --admin-port 4319 -d ./.norca-data --daemon
```

### 2. Check Server Status
```bash
norca-mock-apm status -d ./.norca-data
```
Output:
```text
==================================================
  NORCA Mock APM Server - Status
==================================================
  Status:      RUNNING
  PID:         35924
  gRPC Port:   :4317
  Admin Port:  127.0.0.1:4318
  Data Dir:    /path/to/.norca-data
  TLS:         on, mTLS require
  TLS Cert:    /path/to/server.pem
  Client CA:   /path/to/ca.pem
  Req. Hdrs:   authorization, x-tenant
  Uptime:      45.2s
--------------------------------------------------
  Collected Telemetry Batches:
    Logs:      12
    Metrics:   45
    Traces:    30
    Rejected:  2
    Last Seen: 2026-11-14T20:40:00Z
==================================================
```

### 3. Reset Collected Telemetry
Clears all saved log, metric, and trace files and resets counters (including the rejected counter) without interrupting active connections:
```bash
norca-mock-apm reset -d ./.norca-data
```

### 4. Restart the Server
Gracefully stops any active instance and starts a fresh one:
```bash
norca-mock-apm restart -d ./.norca-data
```
The new instance takes its ports and listener settings (TLS, mTLS, required headers) from the `restart` flags; it does not inherit them from the stopped instance. Invalid listener flags are reported before the running instance is stopped.

### 5. Shut Down the Server
Gracefully terminates the running mock APM server:
```bash
norca-mock-apm shutdown -d ./.norca-data
```

### 6. Complex Text & Vector Search
Search through collected telemetry using text matching, regular expressions, or semantic vector similarity (TF-IDF & Cosine Similarity):

#### CLI Search:
```bash
# Vector / Semantic similarity search
norca-mock-apm search "database connection timeout" --mode vector -d ./.norca-data

# Regex search on traces
norca-mock-apm search "regex:status_code\":\s*500" --category traces -d ./.norca-data

# Service and severity filtered search
norca-mock-apm search "payment error" --service billing-service --severity ERROR -d ./.norca-data
```

The `trace_id` filter of the search API (`GET /api/v1/search?trace_id=...`, or `"trace_id"` in the POST body) is a substring match on the stored record, so pass the trace ID in its stored **base64** form (see [Directory & Data Layout](#directory--data-layout)); a hex trace ID matches nothing.

#### HTTP API Search:
```bash
# Vector search via POST /api/v1/search
curl -X POST http://localhost:4319/api/v1/search \
  -H "Content-Type: application/json" \
  -d '{
    "query": "failed connection to postgres database",
    "mode": "vector",
    "category": "logs",
    "min_score": 0.1,
    "limit": 10
  }'
```

---

### 7. Test Assertion & Simple Query API
Query collected records directly over HTTP for fast assertions in automated test frameworks:
```bash
# Query latest logs
curl http://localhost:4319/api/v1/logs?limit=50

# Query latest traces
curl http://localhost:4319/api/v1/traces?limit=10

# Query latest metrics
curl http://localhost:4319/api/v1/metrics?limit=10
```

Response format:
```json
{
  "category": "traces",
  "count": 1,
  "records": [
    {
      "_mock_meta": { "received_at": "...", "headers": { ... } },
      "resource_spans": [ ... ]
    }
  ]
}
```

### 8. TLS, mTLS, Compression and Required Headers
These flags apply to `start` and `restart`:

| Flag | Default | Meaning |
| :--- | :--- | :--- |
| `--tls-cert` | none (plaintext) | PEM server certificate (chain). With `--tls-key`, the gRPC listener serves TLS; the minimum version is TLS 1.2. |
| `--tls-key` | none | PEM private key of `--tls-cert`. |
| `--tls-client-ca` | none (no mTLS) | PEM CA bundle. Client certificates must be signed by one of these CAs (mTLS). Needs `--tls-cert`. |
| `--tls-client-auth` | `require` | Policy with `--tls-client-ca`: `require` rejects a client without a valid certificate; `verify-if-given` accepts a client without a certificate but still verifies one it sends. |
| `--require-header` | none | `key=value`, repeatable. Every export must carry each listed header (key case-insensitive, value exact). Other requests get gRPC `Unauthenticated`, are not stored, and increase the rejected counter. |

Relative file paths are resolved against the current directory, so they also work with `--daemon`. gzip-compressed requests are always accepted; there is no flag for it.

```bash
# TLS only
norca-mock-apm start --tls-cert server.pem --tls-key server-key.pem

# mTLS: clients must present a certificate signed by ca.pem
norca-mock-apm start --tls-cert server.pem --tls-key server-key.pem --tls-client-ca ca.pem

# Require a bearer token and a tenant header (works with or without TLS)
norca-mock-apm start --require-header "authorization=Bearer test-token" --require-header x-tenant=acme
```

What a test can check:
- `_mock_meta.compression` is `gzip` for a gzip-compressed request and `identity` for an uncompressed one.
- `_mock_meta.tls` is present on a TLS listener only. It holds `version`, `cipher`, `server_name` (the SNI the client sent) and, when the client presented a verified certificate, `client_cn` and `client_sans` (prefixed `DNS:`, `IP:`, `URI:` or `email:`).
- `stats.rejected_count` in `GET /status` (`Rejected:` in `norca-mock-apm status`) counts refused requests; `reset` sets it back to zero.
- `listener` in `GET /status` and in `norca.pid` shows the active settings, with the required headers as keys only:

```json
"listener": {
  "tls": true,
  "mtls": true,
  "client_auth": "require",
  "tls_cert_file": "/certs/server.pem",
  "tls_key_file": "/certs/server-key.pem",
  "tls_client_ca_file": "/certs/ca.pem",
  "required_header_keys": ["authorization", "x-tenant"]
}
```

> **Credentials:** the startup banner redacts a required header's value (`authorization=***`) when its key contains `auth`, `token`, `key`, `secret`, `password`, `cookie` or `credential`. `status`, the admin API and `norca.pid` show only the keys, and a rejected request is logged with the header keys only. The stored `_mock_meta.headers` keeps every value unredacted so tests can assert on it: this is a test tool, so do not send production credentials to it. With `--daemon`, the `--require-header` values are passed to the background process on its command line.

#### Making Test Certificates Without openssl
With the [step CLI](https://smallstep.com/docs/step-cli/) (a CA, a server certificate, and a client certificate for mTLS):
```bash
step certificate create "Mock APM Test CA" ca.pem ca-key.pem --profile root-ca --no-password --insecure
step certificate create localhost server.pem server-key.pem --profile leaf \
  --ca ca.pem --ca-key ca-key.pem --san localhost --san 127.0.0.1 --no-password --insecure
step certificate create norca-agent client.pem client-key.pem --profile leaf \
  --ca ca.pem --ca-key ca-key.pem --no-password --insecure
```

With [mkcert](https://github.com/FiloSottile/mkcert) (its CA file is `"$(mkcert -CAROOT)/rootCA.pem"`; the client name lands in `client_sans`, not `client_cn`):
```bash
mkcert -cert-file server.pem -key-file server-key.pem localhost 127.0.0.1
mkcert -client -cert-file client.pem -key-file client-key.pem norca-agent
```

With the Go toolchain alone, for TLS without mTLS (a self-signed server certificate; clients trust `cert.pem` itself):
```bash
go run "$(go env GOROOT)/src/crypto/tls/generate_cert.go" --host localhost,127.0.0.1
norca-mock-apm start --tls-cert cert.pem --tls-key key.pem
```

Go tests can also create an ephemeral CA with `crypto/x509`, as `pkg/server/tls_test.go` does.

---

## Directory & Data Layout

By default, data is saved into `./.norca-data` (configurable via `-d, --data-dir`):

```text
.norca-data/
├── norca.pid               # JSON file containing PID, listening ports, and startup timestamp
├── daemon.log              # Logs generated in background mode
├── logs/
│   └── current.jsonl       # NDJSON records for received logs
├── metrics/
│   └── current.jsonl       # NDJSON records for received metrics
└── traces/
    └── current.jsonl       # NDJSON records for received traces
```

Each record in `current.jsonl` is the export request in the protobuf JSON mapping (`protojson` with the proto field names, unpopulated fields left out), wrapped with captured metadata:

```json
{
  "_mock_meta": {
    "received_at": "2026-11-14T20:25:00.123Z",
    "peer_addr": "127.0.0.1:54321",
    "headers": {
      "authorization": "Bearer dummy-token",
      "user-agent": "opentelemetry-go"
    },
    "compression": "gzip",
    "tls": {
      "version": "TLS 1.3",
      "cipher": "TLS_AES_128_GCM_SHA256",
      "server_name": "localhost",
      "client_cn": "norca-agent",
      "client_sans": ["DNS:agent.example.test"]
    }
  },
  "resource_spans": [ ... ]
}
```

`compression` is always present (`identity` when the request was not compressed); `tls` appears only on a TLS listener, and its `client_*` fields only when the client presented a verified certificate. Header values are stored unredacted.

The field names are the proto names in snake_case (`resource_spans`, `scope_spans`, `trace_id`, `span_id`, `parent_span_id`, `time_unix_nano`, `severity_number`), not the lowerCamelCase of the OTLP/JSON wire format (`resourceSpans`, `traceId`). Byte fields follow the protobuf JSON mapping, so `trace_id` and `span_id` are **base64**, not the hex that OTLP/JSON, the W3C `traceparent` and most SDKs and logs show: the trace ID `4bf92f3577b34da6a3ce929d0e0e4736` is stored as `S/kvNXezTaajzpKdDg5HNg==`. Convert before comparing (Go: `base64.StdEncoding.EncodeToString(id[:])` on the 16 bytes; shell: `echo 4bf92f3577b34da6a3ce929d0e0e4736 | xxd -r -p | base64`). 64-bit integers such as `time_unix_nano` are JSON strings.

---

## Client Configuration Example

Configure any OpenTelemetry SDK to export to NORCA Mock APM:

### Environment Variables
```bash
export OTEL_EXPORTER_OTLP_ENDPOINT="http://localhost:4317"
export OTEL_EXPORTER_OTLP_PROTOCOL="grpc"
export OTEL_EXPORTER_OTLP_INSECURE="true"
```

Against a server started with TLS, mTLS and required headers, with gzip compression:
```bash
export OTEL_EXPORTER_OTLP_ENDPOINT="https://localhost:4317"
export OTEL_EXPORTER_OTLP_PROTOCOL="grpc"
export OTEL_EXPORTER_OTLP_CERTIFICATE="ca.pem"
export OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE="client.pem"
export OTEL_EXPORTER_OTLP_CLIENT_KEY="client-key.pem"
export OTEL_EXPORTER_OTLP_COMPRESSION="gzip"
export OTEL_EXPORTER_OTLP_HEADERS="authorization=Bearer%20test-token,x-tenant=acme"
```

---

## Running Tests

Unit and end-to-end integration tests are included:

```bash
go test -v ./...
```

The TLS tests create an ephemeral CA in a temporary directory; no key material is committed. They connect over `127.0.0.1`, so on a host whose antivirus intercepts TLS run them in a Linux container:

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.27-bookworm go test -race ./...
```

---

## License

This project is licensed under the [MIT License](LICENSE).

