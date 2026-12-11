# apple-spyder-go

A lightweight, zero-dependency Go rewrite inspired by [Hackl0us/apple-spyder](https://github.com/Hackl0us/apple-spyder) that monitors Apple Developer Releases (`https://developer.apple.com/news/releases/rss/releases.rss`) and automatically posts rich embeds to a Discord channel using your Discord Bot whenever a new **macOS** version is released.

## Features

- **Automatic polling**: Checks Apple's official Developer Releases RSS feed on a configurable interval (default: every `10m`) — no external cron required.
- **macOS-focused (and extensible)**: Defaults to watching `macOS`, with configurable product filters (`iOS`, `iPadOS`, `watchOS`, `tvOS`, `visionOS`, `Xcode`, etc.) and an `include_beta` toggle to filter out Beta / RC builds if you only want stable releases.
- **Direct Discord Bot REST API**: Uses your existing Discord Bot Token (`Authorization: Bot <token>`) to post rich embeds directly to a channel without opening a Gateway WebSocket (so it will not conflict if your bot is already running elsewhere). Handles Discord `429` rate limits automatically.
- **Zero spam on first run**: Seeds existing RSS items into `data/state.json` on first startup without flooding your channel with historical updates.
- **Retry-safe persistence**: Only marks a release as seen after Discord confirms delivery, using atomic JSON writes.
- **Manual HTTP endpoints**: Optional HTTP server on `:8888` with `/health` and `/apple-spyder/software-release` (matching the original `apple-spyder` endpoint).
- **Zero third-party dependencies**: Built purely on the Go standard library.

## Quick Start

### 1. Prepare Discord Bot credentials

Make sure your Discord Bot is invited to your server and has the **View Channel**, **Send Messages**, **Embed Links**, and **Mention `@everyone`, `@here`, and All Roles** permissions in your target channel.

Copy either the JSON config or `.env` template:

```bash
cp config.example.json config.json
```

Edit `config.json` and fill in:
- `discord.bot_token`: Your Discord Bot token from the Discord Developer Portal.
- `discord.channel_id`: The target Discord channel ID (enable Developer Mode in Discord -> right-click channel -> Copy Channel ID).
- `include_beta`: Defaults to `false` (stable macOS releases only; set to `true` to include Beta and RC updates).
- `discord.mention`: Defaults to `"@here A new macOS update is available — please update your Mac!"` (set to `""` to disable pings).

### 2. Test your Discord Bot connection

```bash
go run ./cmd/apple-spyder -test-discord
```

To preview a real macOS release embed from Apple's live RSS feed right now:

```bash
go run ./cmd/apple-spyder -notify-latest
```

### 3. Run the monitor

```bash
go build -o apple-spyder ./cmd/apple-spyder
./apple-spyder
```

Or run using environment variables only (no `config.json` required):

```bash
DISCORD_BOT_TOKEN="your-bot-token" \
DISCORD_CHANNEL_ID="123456789012345678" \
APPLE_PRODUCTS="macOS" \
APPLE_INCLUDE_BETA="false" \
POLL_INTERVAL="10m" \
./apple-spyder
```

## CLI Flags

| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `config.json` | Path to JSON config file (ignored if missing when using env vars) |
| `-once` | `false` | Run one check cycle and exit |
| `-test-discord` | `false` | Send a test embed to the configured Discord channel and exit |
| `-notify-latest` | `false` | Send the latest matching release from Apple's RSS feed to Discord and exit |

## HTTP Endpoints

When `http_addr` is set (default `:8888`, set to `""` to disable):

- `GET /` — Service overview
- `GET /health` — JSON health status (last check time, tracked products, seen count)
- `GET` or `POST /apple-spyder/software-release` — Trigger an immediate release check

## Docker Compose

```bash
cp .env.example .env
# Edit .env with your DISCORD_BOT_TOKEN and DISCORD_CHANNEL_ID
docker compose up -d --build
```

## Development

```bash
go test -v -race ./...
```
