<div align="center">

# ⚡ FileToLink-GO

**Turn Telegram files into shareable streaming and direct-download links.**

A Go implementation powered by [gotd/td](https://github.com/gotd/td), with an HTTP streaming server, Telegram-backed file storage, and optional multi-client download workers.

[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Telegram](https://img.shields.io/badge/Telegram-MTProto-26A5E4?logo=telegram&logoColor=white)](https://telegram.org/)
[![Docker](https://img.shields.io/badge/Docker-supported-2496ED?logo=docker&logoColor=white)](https://www.docker.com/)
[![License](https://img.shields.io/badge/License-see%20LICENSE-lightgrey)](LICENSE)

</div>

---

## ✨ Overview

FileToLink-GO is a Telegram bot that stores supported media in a configured Telegram channel and creates public URLs for accessing that media through the deployed web server.

**The basic workflow:**

1. Send a supported file or photo to your bot.
2. The bot copies the media into your configured `LOG_CHANNEL`.
3. It replies with a **Watch Online** URL and a **Download** URL.
4. Share either link. The web server retrieves the media from Telegram and streams it to the visitor.

The HTTP server supports byte-range requests, allowing compatible players and download clients to request only the parts of a file they need.

## 🚀 Features

- **File-to-link conversion** — generate links by sending supported media to the bot.
- **Online playback** — dedicated watch pages for supported audio and video.
- **Direct downloads** — stream files through the download endpoint.
- **HTTP Range support** — partial content responses for seeking and resumable downloads.
- **HEAD requests** — supported by the HTTP router.
- **Telegram MTProto streaming** — retrieves media with `upload.getFile` through gotd.
- **Multi-client workers** — optional helper bot tokens add Telegram clients to the worker pool.
- **Load balancing** — active streams are distributed across available workers.
- **MongoDB integration** — optional user records, access hashes, and ban management.
- **Admin tools** — user statistics, broadcasts, bans, logs, and restart command.
- **Force subscription** — optionally require users to join a channel before using the bot.
- **Optional short links** — support for is.gd or a Shortzy-style API.
- **Signed links** — HMAC-SHA256-based link hashes.
- **Graceful restarts** — scheduled and error-triggered restart handling.
- **Docker deployment** — included Dockerfile and Render Blueprint configuration.
- **Status page** — the root URL displays server uptime, worker count, and active streams; `/?json=true` returns status JSON.

## 🧭 Commands

### User commands

| Command | Description |
|---|---|
| `/start` | Start the bot and display the welcome message. |
| `/how` | Show instructions for generating links. |
| `/help` | Show help information. |
| `/about` | Display bot information. |
| `/ping` | Check bot response time and uptime. |

### Admin commands

| Command | Description |
|---|---|
| `/stats` | Show bot/server statistics. |
| `/users` | Show the number of registered users. |
| `/broadcast` | Broadcast a message by replying to it with `/broadcast`. |
| `/ban` | Ban a user. |
| `/unban` | Remove a user ban. |
| `/banlist` | Display the ban list. |
| `/log` | Send the bot error log. |
| `/restart` | Request a graceful restart. |

Admin commands are restricted to IDs or usernames configured in `ADMINS`. Some user-management features require MongoDB.

## 🛠️ Requirements

- Go **1.24 or newer** for building from source.
- A Telegram bot token from [@BotFather](https://t.me/BotFather).
- Telegram API credentials from [my.telegram.org](https://my.telegram.org).
- A Telegram channel where the bot is an administrator. This channel is used as the file-storage backend.
- A publicly reachable deployment URL for sharing generated links.
- MongoDB is optional. Without `DATABASE_URI`, the bot runs with database-backed user and ban features disabled.

## ⚙️ Configuration

The application reads settings from environment variables and loads a local `.env` file when present. The repository includes a `.env` template: fill it with your own values and **never commit real credentials**.

### Required variables

| Variable | Description |
|---|---|
| `API_ID` | Telegram application API ID from my.telegram.org. |
| `API_HASH` | Telegram application API hash. |
| `BOT_TOKEN` | Token for the main bot from @BotFather. |
| `LOG_CHANNEL` | Telegram channel ID used for storing files. The main bot must be an administrator. |
| `URL` | Public base URL of the deployed web service, for example `https://your-domain.example/`. |

### Optional variables

| Variable | Default | Description |
|---|---:|---|
| `SESSION` | `FileToLink` | Session filename prefix. |
| `PORT` | `8080` | HTTP server listening port. |
| `ADMINS` | empty | Space-separated Telegram user IDs and/or usernames. Usernames may include `@`. |
| `DATABASE_URI` | empty | MongoDB connection URI. Empty disables database-backed features. |
| `DATABASE_NAME` | `FileToLink` | MongoDB database name. |
| `HASH_SECRET` | `API_HASH` | Secret used to sign generated link hashes. Keep it stable between deployments. |
| `FSUB_CHANNEL` | `0` | Force-subscription channel ID; `0` disables the check. |
| `AUTO_RESTART` | `true` | Enable the scheduled restart (every 3 hours). |
| `PING_INTERVAL` | `1200` | Self-ping interval in seconds for Heroku-style deployments. |
| `SHORTLINK` | `false` | Enable the Shortzy-style shortener. |
| `SHORTLINK_URL` | empty | Base URL of the Shortzy-compatible shortener service. |
| `SHORTLINK_API` | empty | API key for that shortener. |
| `ISGD` | `false` | Enable is.gd link shortening. |
| `MOVI_SRC` | bundled default | URL for the Movi player script. |
| `MOVI_SRI` | bundled default | Subresource Integrity value; explicitly set empty to disable integrity checking. |

### Streaming and worker tuning

| Variable | Default | Description |
|---|---:|---|
| `STREAM_CONCURRENCY` | `3` | Per-worker concurrent chunk-fetch setting. |
| `STREAM_PREFETCH` | `2` | Chunk prefetch setting. |
| `CLIENT_MAX_FETCHES` | `8` | Maximum concurrent fetches per Telegram client. |
| `MAX_ACTIVE_STREAMS` | `24` | Global active-stream limit. |
| `MAX_STREAMS_PER_IP` | `16` | Active-stream limit per client IP. |

### Optional helper bot clients

Add one or more variables to increase the number of Telegram streaming workers:

```env
MULTI_TOKEN1=123456:YOUR_HELPER_BOT_TOKEN
MULTI_TOKEN2=123456:YOUR_SECOND_HELPER_BOT_TOKEN
```

Every helper bot must be an administrator in `LOG_CHANNEL`. Helper clients are used as streaming workers; the main bot remains responsible for bot updates and commands.

> **Security:** Keep `.env`, bot tokens, API credentials, MongoDB credentials, and `HASH_SECRET` private. Use your hosting provider's secret/environment-variable settings in production.

## 💻 Run locally

### 1. Clone the repository

```bash
git clone https://github.com/GouthamSER/FileToLink-GO.git
cd FileToLink-GO
```

### 2. Configure environment variables

Edit the existing `.env` file and set at least:

```env
API_ID=your_telegram_api_id
API_HASH=your_telegram_api_hash
BOT_TOKEN=your_bot_token
LOG_CHANNEL=-1001234567890
URL=https://your-public-domain.example/
```

Set `ADMINS` if you want to enable admin commands. Configure `DATABASE_URI` if you need persistent user and ban management.

### 3. Download dependencies

```bash
go mod download
```

### 4. Start the application

```bash
go run .
```

The HTTP server listens on `0.0.0.0:8080` by default. Set `PORT` if your environment requires a different port.

## 🐳 Docker

Build the image:

```bash
docker build -t filetolink-go .
```

Run it:

```bash
docker run -d \
  --name filetolink-go \
  --restart unless-stopped \
  --env-file .env \
  -p 8080:8080 \
  filetolink-go
```

View logs:

```bash
docker logs -f filetolink-go
```

The container runs as a non-root user and exposes port `8080`. Telegram session files are stored in the container's `sessions/` directory. For deployments where the filesystem is ephemeral, configure persistent storage if you need sessions to survive container replacement.

## ☁️ Deployment

### Render

This repository includes `render.yaml` and a Dockerfile for a Render web service.

1. Push the repository to your Git provider.
2. In Render, create a new Blueprint deployment from the repository.
3. Add the required environment variables when prompted: `API_ID`, `API_HASH`, `BOT_TOKEN`, `LOG_CHANNEL`, `DATABASE_URI`, `DATABASE_NAME`, and `URL`.
4. Set `URL` to the public URL assigned to your Render service, including `https://`.
5. Deploy and inspect the service logs for startup errors.

`DATABASE_URI` is required by the current `render.yaml` prompt, but the application itself allows it to be empty and will then disable database-backed features. Review the plan and persistent-disk availability on your hosting provider before relying on local session files.

### Other Docker-compatible hosts

The included Dockerfile can also be used on other container platforms. Configure the required environment variables, expose the configured `PORT`, and set `URL` to the public HTTPS address of the service.

## 🔗 Generated links and HTTP routes

| Route | Purpose |
|---|---|
| `/` | Status/home page. |
| `/?json=true` | Status information as JSON. |
| `/{message_id}?hash={hash}` | Direct file/download endpoint. |
| `/download/{message_id}?hash={hash}` | Download page. |
| `/view/{message_id}?hash={hash}` | View page. |
| `/watch/{message_id}?hash={hash}` | Watch page; uses the media player for supported audio/video. |
| `/stream/{message_id}?hash={hash}` | Watch-style route. |
| `/movi/{message_id}?hash={hash}` | Movi player route. |
| `/dl/{message_id}?hash={hash}` | Download endpoint alias. |

The bot creates the links automatically. The `hash` query parameter is validated by the server before serving the corresponding Telegram media.

## 🏗️ Project structure

```text
.
├── main.go                     # Application entry point and service wiring
├── Dockerfile                  # Multi-stage Docker build
├── render.yaml                 # Render Blueprint
├── app.json                    # Deployment metadata and environment schema
├── .env                        # Local environment configuration
└── internal/
    ├── bot/                    # Telegram commands, handlers, and admin tools
    ├── config/                 # Environment loading and configuration
    ├── db/                     # MongoDB users and bans
    ├── media/                  # Media extraction, filenames, and link hashes
    ├── shortener/               # is.gd and Shortzy-style URL shortening
    ├── supervisor/              # Restart supervision
    ├── util/                   # Formatting and shared utilities
    ├── web/                    # HTTP routes, streaming, and HTML templates
    │   └── templates/          # Home, download, and media-player pages
    └── worker/                 # Telegram file retrieval and worker pool
```

## 🔍 Implementation notes

- **Storage model:** media is copied to `LOG_CHANNEL`; generated links refer to the stored Telegram message.
- **Link signing:** the `hash` query value is the first 8 hexadecimal characters of an HMAC-SHA256 digest over the media ID, using `HASH_SECRET` (which defaults to `API_HASH`).
- **Keep the signing secret stable:** changing `HASH_SECRET` invalidates links generated with the previous secret.
- **Legacy links:** links from the original Python implementation are not guaranteed to work with this Go implementation because the link-hash scheme is different.
- **Broadcast access hashes:** Telegram access hashes are collected when users interact with the bot. Users carried over from an older database may need to use the bot again before broadcasts can reach them.
- **MongoDB is optional at runtime:** without it, persistent user counts, broadcasts, and database-backed bans are unavailable.
- **Helper clients:** all configured helper bot accounts must have access to the storage channel as administrators.
- **Scheduled restart:** when enabled, the process requests a graceful restart every 3 hours and waits for active streams to finish.

## 🧰 Troubleshooting

| Problem | What to check |
|---|---|
| Application exits during startup | Confirm `API_ID`, `API_HASH`, `BOT_TOKEN`, and `LOG_CHANNEL` are set correctly. |
| Bot cannot store a file | Confirm the main bot is an administrator in `LOG_CHANNEL` and can post media. |
| Helper client does not join the worker pool | Check its token and confirm that helper bot is an administrator in `LOG_CHANNEL`. |
| Generated links do not open | Confirm `URL` is the public base URL and that the service is reachable over HTTPS. |
| Link hash is rejected | Keep `HASH_SECRET` unchanged; links signed with a different secret will fail validation. |
| Broadcast reports failures | Ensure MongoDB is configured and recipients have interacted with the bot so their Telegram access hashes are available. |
| Force-subscribe is not enforced | Check `FSUB_CHANNEL` and confirm the bot can access/check membership in that channel. |

For additional diagnosis, inspect the application logs. The `/log` command is available to authorized admins and sends the error log when one exists.

## 👨‍💻 Developer

<div align="center">

**Goutham Josh**  
GitHub: [@GouthamSER](https://github.com/GouthamSER)  
Project: [FileToLink-GO](https://github.com/GouthamSER/FileToLink-GO)

</div>

FileToLink-GO is maintained under the **GouthamSER** GitHub account. For bug reports, feature requests, or contributions, please use the project's GitHub repository.

## 🙌 Credits & Acknowledgements

Special thanks to the maintainers and contributors of the open-source projects and services used by FileToLink-GO:

- [gotd/td](https://github.com/gotd/td) — Telegram MTProto client library for Go.
- [MongoDB Go Driver](https://github.com/mongodb/mongo-go-driver) — MongoDB database connectivity.
- [godotenv](https://github.com/joho/godotenv) — loading environment variables from `.env` files.
- [gopsutil](https://github.com/shirou/gopsutil) — system and process statistics.
- [Zap](https://github.com/uber-go/zap) — structured logging library.
- [Telegram](https://telegram.org/) — bot platform and media storage backend.
- [Go](https://go.dev/) and [Docker](https://www.docker.com/) — application runtime and container tooling.

All third-party projects remain the property of their respective authors and are subject to their own licenses. Refer to their repositories and license files for details.

## 📜 License

See [LICENSE](LICENSE) for license details.

---

<div align="center">

**Developed by [Goutham Josh (@GouthamSER)](https://github.com/GouthamSER)**  
Built with Go · gotd/td · Telegram · MongoDB

</div>
