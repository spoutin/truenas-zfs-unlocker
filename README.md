# truenas-zfs-unlocker

Remote encrypted ZFS dataset unlocker for **TrueNAS 27.0+** (and 25.04+) using the **JSON-RPC 2.0 over WebSocket API** (`wss://<host>/api/current`).

Designed as a drop-in, security-hardened container replacement for `ThorpeJosh/truenas-zfs-unlock` after TrueNAS 27.0 removed the legacy REST API (`/api/v2.0/...`).

## Features

- **TrueNAS 27.0+ WebSocket API:** Uses `auth.login_ex` (`API_KEY_PLAIN`, future-proof for v28) with fallback to `auth.login_with_api_key`, checks lock state via `pool.dataset.get_instance`, and unlocks via `pool.dataset.unlock` with full result/job verification.
- **Drop-in configuration:** Supports the same environment variables and `FILE__*` Docker secret references as `ThorpeJosh/truenas-zfs-unlock`, plus nested dataset paths (`ZFS__pool__parent__child` -> `pool/parent/child`).
- **Hardened minimal image:** Single static Go binary running on `gcr.io/distroless/static:nonroot` (no shell, no package manager, UID `65532`, compatible with `read_only: true` root filesystem).
- **Automated security updates:** GitHub Actions CI runs `go test -race`, `go vet`, `govulncheck`, and Trivy CVE scanning; `publish.yml` builds multi-arch (`linux/amd64`, `linux/arm64`) images to GHCR with SBOM + build provenance attestations and runs a weekly scheduled rebuild; Dependabot keeps Go modules, Docker base images, and Actions up to date.

## TrueNAS 27.0 Setup

1. On your remote TrueNAS 27.0 instance, create a dedicated service user account (e.g. `zfs-unlocker`) with at least the **`DATASET_READ`** and **`DATASET_WRITE`** roles (or an appropriate admin/operator role).
2. Generate an API key linked to that user in **Credentials -> Users -> API Keys**.
3. Ensure your target ZFS datasets use **Passphrase** encryption.

## Environment Variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `TRUENAS_HOST` | Yes | — | Hostname or `IP:port` of the remote TrueNAS (e.g. `10.0.0.1:443`) |
| `TRUENAS_API_KEY` | Yes | — | TrueNAS user-linked API key |
| `TRUENAS_USERNAME` | Recommended | — | Username owning the API key; enables non-deprecated `auth.login_ex`. If omitted, falls back to `auth.login_with_api_key`. |
| `SKIP_CERT_VERIFY` | No | `false` | Set to `true` to skip TLS verification (only for self-signed certificates) |
| `CRONTAB` | Daemon mode | — | Schedule expression. Supports 5-field (`*/10 * * * *`), 6-field with seconds (`0 */10 * * * *`), 7-field supercronic (`0 */10 * * * * * unlock`), and descriptors (`@every 10m`). |
| `TZ` | No | `UTC` | Timezone for cron schedule and logs (embedded via Go `time/tzdata`) |
| `ZFS__<pool>__<dataset>` | Yes (1+) | — | Dataset to unlock (`__` is converted to `/`), value is the passphrase |
| `FILE__*` | No | — | Load any variable above from a mounted secret file (trailing newlines trimmed) |

## Usage

### Scheduled daemon (Docker Compose / TrueNAS Custom App)

See [`docker-compose.example.yml`](docker-compose.example.yml) for both inline environment variable and Docker secret examples.

### One-shot manual unlock

Pass `unlock` as the container command to run a single unlock cycle and exit:

```sh
docker run --rm \
  -e TRUENAS_HOST=10.0.0.1:443 \
  -e TRUENAS_USERNAME=zfs-unlocker \
  -e TRUENAS_API_KEY=1-your-api-key \
  -e ZFS__tank__backups=your-passphrase \
  ghcr.io/<your-github-username>/truenas-zfs-unlocker:latest unlock
```

## Development

```sh
go vet ./...
go test -race -count=1 ./...
```
