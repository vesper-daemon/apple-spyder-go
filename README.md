# apple-spyder-go

A lightweight, zero-dependency Go rewrite inspired by [Hackl0us/apple-spyder](https://github.com/Hackl0us/apple-spyder) that monitors Apple Developer Releases (`https://developer.apple.com/news/releases/rss/releases.rss`) and automatically:

1. **Creates a Wrike task** (optional) with a configurable macOS update confirmation table, 3-business-day due date, and Apple reference links.
2. **Posts a rich Discord embed** via your existing Discord Bot token (including a direct link to the newly created Wrike task when Wrike is enabled).

## Features

- **Automatic polling**: Checks Apple's official Developer Releases RSS feed on a configurable interval (default: `10m`) — no external cron required.
- **Stable macOS by default**: Defaults to watching stable `macOS` releases (`include_beta: false`), with field-by-field title parsing supporting varying word orders, re-release tags (`v2`), distinct hardware-specific builds, and all Apple product aliases (`iOS`, `iPadOS`, `watchOS`, `tvOS`, `visionOS`, `Xcode`, `HomeView Software`, `AirPods`).
- **GUID + Fingerprint deduplication & TTL**: Tracks entries by GUID with a canonical `product|version|stage|rev|build` fingerprint fallback (silently updating known GUIDs if Apple edits a title, never re-notifying on GUID changes), enforces a `cutoff_days` age window (default `3` days), and prunes stale state entries after `state_ttl_days` (default `365` days).
- **macOS Keychain secret storage**: Reference secrets as `keychain:<service>` (or `keychain:<service>/<account>`) in `config.json` or env vars instead of storing plaintext tokens on disk.
- **Direct Discord Bot REST API**: Posts rich embeds directly via `POST /api/v10/channels/{channel_id}/messages` without opening a Gateway WebSocket. Handles `429` rate limits and `@here` / role mentions (`allowed_mentions`).
- **Wrike API v4 task creation**: Automatically creates a structured HTML task with scope, target macOS version, action steps, configurable employee/MacBook checklist table, and working-day schedule.
- **Zero spam & partial-retry safety**: Seeds existing RSS items on first run (`data/state.json`), and tracks partial target delivery so if Discord fails after Wrike succeeds (or vice versa), retries never duplicate Wrike tasks or `@here` pings.
- **Manual HTTP endpoints**: Optional HTTP server on `:8888` with `/health` and `/apple-spyder/software-release`.
- **Zero third-party dependencies**: Built purely on the Go standard library.

## Quick Start

### 1. Store tokens in macOS Keychain (recommended on macOS)

```bash
security add-generic-password -U -a apple-spyder -s apple-spyder-discord-bot -T /usr/bin/security -w
security add-generic-password -U -a apple-spyder -s apple-spyder-wrike -T /usr/bin/security -w
```

Then reference them in `config.json`:
- `"bot_token": "keychain:apple-spyder-discord-bot"`
- `"token": "keychain:apple-spyder-wrike"`

*(On headless macOS servers over SSH, make sure `login.keychain-db` is unlocked with `security unlock-keychain ~/Library/Keychains/login.keychain-db` and auto-lock disabled via `security set-keychain-settings ~/Library/Keychains/login.keychain-db`.)*

### 2. Configure Discord & Wrike

```bash
cp config.example.json config.json
```

Make sure your Discord Bot has **View Channel**, **Send Messages**, **Embed Links**, and **Mention `@everyone`, `@here`, and All Roles** permissions in your target channel.

To discover your Wrike folder IDs (works even while `wrike.enabled` is `false`):
```bash
./apple-spyder -wrike-folders
```

To inspect an existing Wrike task (e.g. to copy its `parentIds` folder ID or `responsibleIds`):
```bash
./apple-spyder -wrike-task 4611079484
```

### 3. Test before running

```bash
# Test Discord Bot connection
./apple-spyder -test-discord

# Test Wrike task creation only (does NOT ping Discord)
./apple-spyder -test-wrike

# Test full end-to-end (Wrike + Discord with Wrike task link)
./apple-spyder -notify-latest
```

### 4. Run the monitor

```bash
go build -o apple-spyder ./cmd/apple-spyder
./apple-spyder
```

### 5. Run as a macOS LaunchDaemon (`ctl.sh`)

Use the included [ctl.sh](ctl.sh) helper script to install and manage the background LaunchDaemon (starts automatically on boot without requiring GUI login):

```bash
./ctl.sh install    # Install & start /Library/LaunchDaemons/com.cnr.apple-spyder.plist
./ctl.sh status     # Check launchd state, PID, and /health
./ctl.sh restart    # Restart after config or binary updates
./ctl.sh logs       # Follow live logs
./ctl.sh check      # Trigger an immediate RSS check
./ctl.sh sync       # Sync RSS silently without notifying
./ctl.sh stop       # Stop the service
```

## CLI Flags

| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `config.json` | Path to JSON config file (optional when using env vars) |
| `-once` | `false` | Run one check cycle and exit |
| `-sync-only` | `false` | Sync the RSS feed into state without sending any notifications and exit |
| `-test-discord` | `false` | Send a test embed to the configured Discord channel and exit |
| `-test-wrike` | `false` | Create a test Wrike task using the latest matching release (without Discord) and exit |
| `-wrike-folders` | `false` | List accessible Wrike folders and IDs and exit |
| `-wrike-task` | `""` | Inspect a Wrike task by numeric web ID or v4 ID and exit |
| `-notify-latest` | `false` | Deliver the latest matching release to all enabled targets and exit |

## HTTP Endpoints

When `http_addr` is set (default `:8888`, set `""` to disable):

- `GET /` — Service overview
- `GET /health` — JSON health status (last check time, tracked products, active targets, seen count)
- `GET` or `POST /apple-spyder/software-release` — Trigger an immediate release check

## Docker Compose

```bash
cp .env.example .env
# Edit .env with plain tokens (macOS Keychain is macOS-only)
docker compose up -d --build
```

## Development

```bash
go test -v -race ./...
```

## License & Attribution

This project is licensed under the **GNU General Public License v3.0 (GPL-3.0)** — see the [LICENSE](LICENSE) file for details.

`apple-spyder-go` is a Go rewrite and derivative work inspired by and porting release-detection logic (field-by-field title parsing, product aliases, GUID + fingerprint deduplication, and cutoff/TTL handling) from [Hackl0us/apple-spyder](https://github.com/Hackl0us/apple-spyder) by Jason Zhang (Hackl0us), originally licensed under GPLv3.
