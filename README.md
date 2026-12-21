# probe

[![CI](https://github.com/Custard-dev/probe/actions/workflows/ci.yml/badge.svg)](https://github.com/Custard-dev/probe/actions/workflows/ci.yml)

Check HTTP/HTTPS endpoints concurrently from arguments or stdin.

## Install

```powershell
go install github.com/Custard-dev/probe@latest
```

Prebuilt binaries are on [Releases](https://github.com/Custard-dev/probe/releases).

Or build from source:

```powershell
git clone https://github.com/Custard-dev/probe.git
cd probe
go build .
```

## Usage

```powershell
# Check one or more URLs
probe https://example.com https://example.org

# Read URLs from stdin (blank lines and # comments are ignored)
Get-Content urls.txt | probe -concurrency 10 -timeout 3s

# Retry network errors, 429 and 5xx
probe -retries 2 -retry-wait 500ms https://example.com/healthz

# Expect a specific status code and output JSON
probe -expect 204 -json https://example.com/healthz

# Send custom headers
probe -header "Authorization: Bearer token" -header "X-Env: prod" https://example.com/healthz
```

Flags:

- `-method <method>`: HTTP method (default `GET`)
- `-timeout <duration>`: per-request timeout (default `5s`)
- `-concurrency <n>`: number of concurrent workers (default `5`)
- `-retries <n>`: retry count for network errors, `429` and `5xx` (default `0`)
- `-retry-wait <duration>`: wait duration between retries (default `250ms`)
- `-expect <code>`: expected HTTP status code (default: any `2xx` or `3xx`)
- `-user-agent <value>`: `User-Agent` header
- `-header <Key: Value>`: custom HTTP header (repeatable)
- `-json`: print output as a JSON array
- `-version`: print version

Exit codes:

- `0`: all endpoints passed
- `1`: one or more endpoints failed
- `2`: usage or input error

## Test

```powershell
go test ./...
```

## License

[MIT](LICENSE)
