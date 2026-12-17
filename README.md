# 🔐 truenas-zfs-unlocker

[![CI](https://github.com/spoutin/truenas-zfs-unlocker/actions/workflows/ci.yml/badge.svg)](https://github.com/spoutin/truenas-zfs-unlocker/actions/workflows/ci.yml)
[![Publish Docker Image](https://github.com/spoutin/truenas-zfs-unlocker/actions/workflows/publish.yml/badge.svg)](https://github.com/spoutin/truenas-zfs-unlocker/actions/workflows/publish.yml)
[![GHCR](https://img.shields.io/badge/ghcr.io-spoutin%2Ftruenas--zfs--unlocker-blue?logo=docker)](https://github.com/spoutin/truenas-zfs-unlocker/pkgs/container/truenas-zfs-unlocker)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Distroless](https://img.shields.io/badge/base-distroless%20nonroot-2ea44f)](https://github.com/GoogleContainerTools/distroless)

Automated remote encrypted ZFS dataset unlocker for **TrueNAS 27.0+** (and 25.04+) built on the **JSON-RPC 2.0 over WebSocket API** (`wss://<host>/api/current`).

Built as a modern, security-hardened replacement for [`ThorpeJosh/truenas-zfs-unlock`](https://github.com/ThorpeJosh/truenas-zfs-unlock) after TrueNAS 27.0 removed the legacy REST API (`/api/v2.0/...`).

---

## ✨ Why This Exists

By default, TrueNAS stores ZFS encryption keys on the local boot drive — which travels with the physical server. Using **Passphrase** encryption and unlocking datasets remotely from another machine (such as your on-prem TrueNAS unlocking an offsite replication target) keeps your data encrypted at rest if the remote hardware is ever stolen or decommissioned.

- **🔌 TrueNAS 27.0+ Native API:** Connects over `wss://<host>/api/current`, checks lock state via `pool.dataset.get_instance`, unlocks via `pool.dataset.unlock`, and polls `core.get_jobs` to confirm the unlock actually succeeded.
- **🛡️ Minimal, Hardened Container:** Single static Go binary running on `gcr.io/distroless/static:nonroot` (UID `65532`, no shell, no package manager, compatible with `read_only: true` rootfs).
- **🔒 Zero Secret Leakage:** API keys and passphrases are never logged, never passed via CLI arguments, and support `FILE__*` Docker secrets.
- **🔄 Automated Security Patching:** CI runs `go vet`, `go test -race`, `govulncheck`, and Trivy (`HIGH`/`CRITICAL`) CVE scanning. Multi-arch (`linux/amd64`, `linux/arm64`) images are published with SBOM + SLSA build provenance attestations and rebuilt weekly to pick up base image and Go stdlib patches.

---

## 🚀 Migrating from `ThorpeJosh/truenas-zfs-unlock`

Most environment variables (`TRUENAS_HOST`, `TRUENAS_API_KEY`, `SKIP_CERT_VERIFY`, `TZ`, `ZFS__*`, and `FILE__*` secrets) are **drop-in compatible**. There are **two things to update** when migrating:

> [!IMPORTANT]
> **1. Cron schedule (`CRONTAB`) changed from `supercronic`:**
> In `supercronic`, a 6-field expression (`*/10 * * * * *`) was treated as `min hour dom month dow year` (every 10 minutes).
> In this container's built-in Go scheduler, **6 fields include seconds** (`sec min hour dom month dow`), so `*/10 * * * * *` runs **every 10 seconds**!
>
> Use standard **5-field cron** or `@every` for clarity:
> - Every 10 minutes: `CRONTAB=*/10 * * * *` or `CRONTAB=@every 10m`
> - Every 10 seconds: `CRONTAB=*/10 * * * * *` or `CRONTAB=@every 10s`

> [!WARNING]
> **2. `TRUENAS_USERNAME` (TrueNAS 27.0 deprecation warning):**
> If you see this log message on startup:
> ```text
> level=WARN msg="TRUENAS_USERNAME is not set; using deprecated auth.login_with_api_key (scheduled for removal in TrueNAS v28)"
> ```
> TrueNAS 27.0 deprecated `auth.login_with_api_key` and will remove it in TrueNAS 28. Add **`TRUENAS_USERNAME=<username>`** (set to the TrueNAS user account that owns your API key) to switch to `auth.login_ex` (`API_KEY_PLAIN`), silence the warning, and stay compatible with TrueNAS 28.

---

## 🛠️ Remote TrueNAS 27.0 Setup

1. On your remote TrueNAS 27.0 server, create a dedicated service user account (for example, `zfs-unlocker`) with at least the **`DATASET_READ`** and **`DATASET_WRITE`** roles (or an appropriate operator/admin role).
2. Create an API key linked to that user under **Credentials → Users → API Keys**.
3. Ensure the target encrypted ZFS datasets use **Passphrase** encryption.

---

## ⚙️ Environment Variables

| Variable | Required | Default | Description |
| --- | :---: | :---: | --- |
| `TRUENAS_HOST` | Yes | — | Hostname or `IP:port` of the remote TrueNAS (e.g. `10.0.0.1:443` or `truenas.internal`) |
| `TRUENAS_API_KEY` | Yes | — | User-linked TrueNAS API key |
| `TRUENAS_USERNAME` | Recommended | — | Username owning `TRUENAS_API_KEY`. Enables non-deprecated `auth.login_ex` (required for TrueNAS v28+). Falls back to `auth.login_with_api_key` if omitted. |
| `SKIP_CERT_VERIFY` | No | `false` | Set `true` only if your remote TrueNAS uses a self-signed TLS certificate |
| `CRONTAB` | Daemon mode | — | Schedule expression: standard 5-field (`*/10 * * * *`), `@every 10m`, 6-field with seconds (`0 */10 * * * *`), or 7-field with trailing `unlock` |
| `TZ` | No | `UTC` | Timezone for cron schedule and log timestamps (embedded via Go `time/tzdata`) |
| `ZFS__<pool>__<dataset>` | Yes (1+) | — | Dataset path (`__` → `/`, nested paths like `ZFS__Main__Backup__share` supported) mapped to its passphrase |
| `FILE__*` | No | — | Load any variable above from a mounted secret file (trailing newlines trimmed) |

---

## 📦 Deployment

### Docker Compose (Scheduled Daemon)

```yaml
services:
  truenas_unlock:
    image: ghcr.io/spoutin/truenas-zfs-unlocker:latest
    restart: unless-stopped
    read_only: true
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    environment:
      - TZ=America/Toronto
      - TRUENAS_HOST=truenas.example.internal
      - TRUENAS_USERNAME=zfs-unlocker
      - TRUENAS_API_KEY=1-replace-with-your-api-key
      - SKIP_CERT_VERIFY=false
      - CRONTAB=*/10 * * * *
      - ZFS__Main__Backup__share=replace-with-your-passphrase
```

> [!TIP]
> For production deployments on TrueNAS, pin a version tag (e.g. `:0.0.0` or `:sha-ab94875`) rather than `:latest`, and prefer `FILE__*` Docker secrets when possible. See [`docker-compose.example.yml`](docker-compose.example.yml) for a full Docker Secrets example.

### One-Shot Manual Unlock

Pass `unlock` as the container command to run a single unlock cycle and exit (`0` on success, `1` on failure):

```sh
docker run --rm \
  -e TRUENAS_HOST=truenas.example.internal \
  -e TRUENAS_USERNAME=zfs-unlocker \
  -e TRUENAS_API_KEY=1-your-api-key \
  -e ZFS__Main__Backup__share=your-passphrase \
  ghcr.io/spoutin/truenas-zfs-unlocker:latest unlock
```

---

## 🔍 Troubleshooting

- **Image pull denied on TrueNAS:** New GHCR packages default to private. Make the package public under **GitHub → Packages → `truenas-zfs-unlocker` → Package settings**, or configure GHCR credentials in TrueNAS.
- **TLS certificate error:** If your remote TrueNAS uses a self-signed cert, set `SKIP_CERT_VERIFY=true`.
- **Authentication rejected:** Legacy allow-list API keys from TrueNAS ≤ 24.10 are revoked on upgrade to 27.0. Generate a new user-linked API key and set both `TRUENAS_USERNAME` and `TRUENAS_API_KEY`.

---

## 🧪 Development

```sh
go vet ./...
go test -race -count=1 ./...
```
