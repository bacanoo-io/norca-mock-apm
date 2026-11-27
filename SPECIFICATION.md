# NORCA Mock APM Server - Specification & Architecture Design

## 1. Overview & Goals

**NORCA Mock APM** is a lightweight, single-instance mock server designed for local testing, integration test suites, and CI/CD pipelines.
Its primary objective is to act as a fully functional, standard OpenTelemetry (OTel) gRPC collector endpoint for applications instrumented with OpenTelemetry SDKs, eliminating the need to deploy and manage heavy observability infrastructure during local development.

### Key Highlights
- **License:** MIT License (Open Source, fully permissive).
- **Protocol:** Standard gRPC OTLP (OpenTelemetry Protocol v1).
- **Data Persistence:** Categorized filesystem storage (`logs/`, `metrics/`, `traces/`), structured in separate directories and files.
- **Instance Management:** Strictly single-instance via PID lock and local IPC/admin endpoint.
- **CLI Commands:** Dedicated CLI commands (`start`, `shutdown`, `restart`, `reset`, `status`).
- **Connection Handling:** Standard OTLP gRPC collector compatibility, permissive metadata/headers handling by default (accepts all tokens/headers and captures them for test assertions), with an optional required-header check.
- **Transport:** Plaintext by default; optional TLS (minimum 1.2) and mTLS; gzip-compressed requests accepted. Compression and TLS facts are recorded per request.

---

## 2. Architecture & System Design

```mermaid
flowchart TD
    subgraph Client ["Client Applications / Test Harness"]
        App["Application (OTel SDK)"]
        CLI["norca-mock-apm CLI"]
    end

    subgraph Server ["NORCA Mock APM Server (Single Instance)"]
        GRPC["OTLP gRPC Collector (:4317)"]
        Admin["Admin / IPC Controller"]
        Storage["Storage Engine (File Writer)"]
        Lock["PID / Lock Manager"]
    end

    subgraph DataDir ["Data Directory (.norca-data/)"]
        LogsDir["/logs/"]
        MetricsDir["/metrics/"]
        TracesDir["/traces/"]
    end

    App -->|OTLP Logs / Metrics / Traces (gRPC)| GRPC
    CLI -->|restart / shutdown / reset| Admin
    Admin --> Storage
    Admin --> Lock
    GRPC --> Storage
    Storage --> LogsDir
    Storage --> MetricsDir
    Storage --> TracesDir
```

### 2.1. OTLP gRPC Endpoints

The mock server implements standard OpenTelemetry v1 collector proto definitions:
- **Logs:** `opentelemetry.proto.collector.logs.v1.LogsService/Export`
- **Metrics:** `opentelemetry.proto.collector.metrics.v1.MetricsService/Export`
- **Traces:** `opentelemetry.proto.collector.trace.v1.TraceService/Export`

The server enforces an increased message size limit of 64MB (`MaxRecvMsgSize` / `MaxSendMsgSize`) to handle large batches and voluminous stack traces without `ResourceExhausted` errors.

Each incoming request is acknowledged with a successful status code and an empty response (`Export*ServiceResponse`), while the payload is serialized and written to disk.

The gzip codec is registered, so gzip-compressed requests (`grpc-encoding: gzip`) are accepted on every listener.

### 2.2. Connection & Metadata Handling
Telemetry clients (e.g., Go, Python, Java, Node.js, .NET OTel SDKs) connect via standard HTTP/2 gRPC channels:
- **Permissive Ingest (default):** Any authentication headers (Bearer, Basic token, API key) or custom headers are accepted without rejection, ensuring local test setups run without authentication friction.
- **Required Headers (optional):** Each `--require-header key=value` adds a requirement: the request metadata must hold `key` (matched case-insensitively; gRPC lowercases metadata keys) with exactly `value` (one of the key's values must match; compared in constant time). A request that misses any requirement is answered with gRPC `Unauthenticated` before it reaches storage, so it is not written, and the `rejected_count` statistic is incremented. The error message and the warning log line name the failing keys only. Keys starting with `grpc-` or `:` are refused at startup, because gRPC keeps them out of the request metadata.
- **Metadata Capturing:** The server captures incoming gRPC metadata and attaches it to the written record (`--with-meta`, default on), enabling assertions on client headers during integration tests. Header values are stored unredacted. It also records the request's `grpc-encoding` (`compression`, `identity` when uncompressed) and, on a TLS listener, the connection facts (`tls`).

### 2.3. Transport Security
- **Plaintext (default):** without `--tls-cert`, the listener speaks h2c.
- **TLS:** `--tls-cert` and `--tls-key` (PEM) enable TLS with a minimum version of TLS 1.2. One flag without the other is a startup error.
- **mTLS:** `--tls-client-ca` (PEM bundle, needs TLS) makes the server verify client certificates against that pool. `--tls-client-auth` selects the policy: `require` (default; Go `tls.RequireAndVerifyClientCert`) or `verify-if-given` (`tls.VerifyClientCertIfGiven`). Setting `--tls-client-auth` without `--tls-client-ca` is a startup error. A rejected handshake fails the client's call with `Unavailable`, and nothing is stored.
- **Recorded identity:** `_mock_meta.tls` holds `version` (for example `TLS 1.3`), `cipher` (IANA name), `server_name` (SNI) and, when the client presented a certificate that verified, `client_cn` (subject CN) and `client_sans` (`DNS:`, `IP:`, `URI:`, `email:` prefixed), taken from the verified chain only.
- **Validation before start:** `start` and `restart` load the certificate files and parse the headers before anything is started or stopped; a bad file or flag leaves a running instance untouched. File paths are made absolute, so a daemon started in another working directory finds them.

### 2.4. Listener Settings and Redaction
The active settings are written to `norca.pid` and returned by the admin `GET /status` endpoint as `listener`: `tls`, `mtls`, `client_auth`, `tls_cert_file`, `tls_key_file`, `tls_client_ca_file` and `required_header_keys`. Required header values never appear there. The foreground startup banner (also written to `daemon.log` in daemon mode) prints the required headers as `key=value`, with the value replaced by `***` when the key contains `auth`, `token`, `key`, `secret`, `password`, `cookie` or `credential`.

---

## 3. Storage & Directory Layout

Incoming telemetry payloads are separated into category-specific directories in human-readable and machine-parseable formats.

### Directory Structure:
```text
.norca-data/                     # Configurable via --data-dir flag
├── norca.pid                    # PID and IPC port for the running instance
├── logs/
│   ├── current.jsonl            # Active NDJSON file
│   └── logs_2026-11-14T20-00.jsonl
├── metrics/
│   ├── current.jsonl
│   └── metrics_2026-11-14T20-00.jsonl
└── traces/
    ├── current.jsonl
    └── traces_2026-11-14T20-00.jsonl
```

### File Format:
- **NDJSON (Newline-Delimited JSON):** Each incoming batch/request is stored as a single, valid JSON line.
- **Canonical Protobuf-to-JSON Mapping:** Standard OTel field naming conventions (e.g., `traceId`, `spanId`, `name`, `attributes`), making it simple to inspect or assert using tools like `jq` or native test frameworks.
- **Optional Metadata Wrapping:**
  ```json
  {
    "_mock_meta": {
      "received_at": "2026-11-14T20:25:00.123Z",
      "peer_addr": "127.0.0.1:54321",
      "headers": { "authorization": "Bearer test-token" },
      "compression": "identity",
      "tls": {
        "version": "TLS 1.3",
        "cipher": "TLS_AES_128_GCM_SHA256",
        "server_name": "localhost",
        "client_cn": "norca-agent",
        "client_sans": ["DNS:agent.example.test", "URI:spiffe://example.test/agent"]
      }
    },
    "resourceSpans": [ ... ]
  }
  ```
  Header values are stored as received (a test tool asserts on them). `compression` is always present; `tls` only on a TLS listener; `client_cn`/`client_sans` only when the client presented a verified certificate.

---

## 4. Command Line Interface (CLI) & Process Control

The server runs strictly as a **single instance**. A lock file and a local admin loopback listener guarantee that only one instance is active per data directory/machine.

### Supported Commands:

1. `norca-mock-apm start`
   - **Description:** Starts the mock APM server on the configured port.
   - **Flags:**
     - `--port, -p`: gRPC listen port (default: `4317`).
     - `--admin-port`: Local admin/IPC control port (default: `4319` or loopback socket).
     - `--data-dir, -d`: Directory where telemetry files are saved (default: `./.norca-data`).
     - `--daemon, -b`: Run in background mode.
     - `--format`: Output format (`jsonl` [default], `raw-proto`).
     - `--tls-cert`, `--tls-key`: PEM server certificate and key; together they enable TLS (default: plaintext).
     - `--tls-client-ca`: PEM CA bundle for client certificates; enables mTLS (default: none).
     - `--tls-client-auth`: `require` (default with `--tls-client-ca`) or `verify-if-given`.
     - `--require-header key=value`: Repeatable required metadata header (default: none, all requests accepted).

2. `norca-mock-apm shutdown`
   - **Description:** Reads the running instance PID/admin endpoint, executes a graceful shutdown, flushes file buffers, and removes lock files.

3. `norca-mock-apm restart`
   - **Description:** Gracefully stops the running instance (if running) and launches a fresh instance with the specified configuration.
   - **Flags:** the listener flags of `start` (`--tls-*`, `--require-header`) and `--daemon` (default: on). The new instance does not inherit the stopped instance's settings; the flags are validated before the running instance is stopped.

4. `norca-mock-apm reset`
   - **Description:** Purges all collected records in `logs/`, `metrics/`, and `traces/` and zeroes all counters, including `rejected_count`, without restarting the server or breaking open gRPC connections. Essential for test teardown / cleanup between individual test cases.

5. `norca-mock-apm search [query]`
   - **Description:** Searches collected logs, metrics, and traces using exact substring, regular expressions (`regex:...`), or semantic vector similarity (TF-IDF & Cosine Similarity). Operates via the running instance's Admin API or directly on disk if offline.
   - **Flags:**
     - `--mode, -m`: Search mode: `text` (default), `vector`, or `hybrid`.
     - `--category, -c`: `logs`, `metrics`, `traces`, or `all` (default).
     - `--service, -s`: Filter by `service.name`.
     - `--severity`: Filter by log severity text.
     - `--trace-id`: Filter by traceId.
     - `--min-score`: Minimum relevance threshold for vector similarity.
     - `--limit, -l`: Maximum number of results.

6. `norca-mock-apm status`
   - **Description:** Checks if an instance is running, uptime, active listening port, the listener settings (TLS on/off, mTLS policy, certificate paths, required header keys; read from `norca.pid`, so shown even when the admin API does not answer), and counts of collected log, metric, and trace batches and of rejected requests.

---

## 5. Technology Stack Recommendation

| Aspect | Go (Golang) - **Recommended** | Rust | Node.js / Python |
| :--- | :--- | :--- | :--- |
| **Distribution** | Single self-contained static binary (Win, Linux, macOS) | Single static binary | Requires runtime environment (Node/Python) |
| **OTel & gRPC Support** | First-party `go.opentelemetry.io/proto/otlp` & `google.golang.org/grpc` | Strong ecosystem, more complex build setups | Good, but higher footprint |
| **Resource Footprint** | Extremely low RAM (~15-25MB), instant startup (<10ms) | Minimal RAM, instant startup | 50-120MB+ RAM, slower startup |
| **Maintainability** | Simple, clear, standard library concurrency | High complexity | Moderate complexity |

> **Recommendation:** **Go (Golang)** with `spf13/cobra` for the CLI and official OTel proto packages provides the fastest developer experience and minimal runtime overhead for local testing.

---

## 6. Verification & Test Strategy

1. **Unit Testing:**
   - Protobuf to canonical JSON serializer tests.
   - File system writer, directory creation, and rotation tests.
2. **Integration Testing (E2E):**
   - Execute dummy OTel client requests using standard OTel SDKs for traces, metrics, and logs.
   - Verify files are created in the respective `logs/`, `metrics/`, and `traces/` folders with valid NDJSON content.
   - Execute `norca-mock-apm reset` and assert directories are cleared while client connections remain healthy.
   - Test `restart` and `shutdown` CLI cycles.
3. **Transport and Auth Testing:**
   - Certificates come from an ephemeral CA created in the test (`crypto/x509`); no key material is committed.
   - TLS round trip records `_mock_meta.tls`; plaintext records none.
   - mTLS (`require` and `verify-if-given`) accepts a client certificate from the client CA and records `client_cn`/`client_sans`, and rejects a client without a certificate (`require`) or with one from another CA; rejected clients store nothing.
   - A gzip-compressed export records `compression: gzip`, an uncompressed one `identity`.
   - Required headers: missing or wrong headers get `Unauthenticated`, are not stored, increment `rejected_count`, and leak no value in the error or log; matching headers are stored.
   - The TLS tests connect over `127.0.0.1`; on hosts whose antivirus intercepts loopback TLS, run them in a Linux container.
