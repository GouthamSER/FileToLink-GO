<p align="center">
  <img src="https://i.ibb.co/2TJ1Kgd/photo-2026-12-24-20-24-35.jpg" alt="FileToLink-GO" width="15%" height="15%">
</p>
<p align="center">
    Under Testing ...Go Framework...<br>
</p>

# ⚡ FileToLink-GO

Go rewrite of [FileToLink](https://github.com/GouthamSER/FileToLink) on the **[gotd/td](https://github.com/gotd/td)** MTProto framework.
Send a file to the bot → get a **stream** page + **direct download** link (HTTP Range, multi-client load balancing).

## What is ported
| Python | Go |
|---|---|
| pyrogram bot + plugins | `internal/bot` (gotd `UpdateDispatcher`) |
| `ByteStreamer` / `custom_dl.py` | `internal/worker` (parallel 1 MiB `upload.getFile`, in-order delivery, chunks spread over all bots) |
| aiohttp routes + Range | `internal/web` (`net/http`, 206/416, HEAD, per-IP + global stream caps) |
| Jinja templates | `internal/web/templates` (`html/template`, embedded, dark + blue accent theme) |
| Motor (Mongo) | `internal/db` (mongo-driver; users + bans, ban cache) |
| shortzy / is.gd | `internal/shortener` |
| auto restart / error restart | `internal/supervisor` + `main.go` (graceful, waits for live streams) |

Commands: `/start /how /help /about /ping` · admin: `/stats /users /broadcast /ban /unban /banlist /log /restart`.
Features kept: force-subscribe, 2-tap revoke, `MULTI_TOKEN*` helper bots, shortlinks, ban gate, log channel, auto-restart every 3h, command menu.

## Run
```bash
cp .env.sample .env   # fill it
go mod tidy
go run .                                   # dev
go build -o filetolink . && ./filetolink   # production binary
```
Docker: `docker build -t filetolink-go . && docker run --env-file .env -p 8080:8080 filetolink-go`.
Same env vars as the Python bot (`SLEEP_THRESHOLD` dropped — gotd handles flood-waits). New: `HASH_SECRET`, `STREAM_*`, `CLIENT_MAX_FETCHES`, `DC_CONNS`, `MAX_*`.

## Other hosts
- **Google Colab (test only, no Docker):** open `colab/FileToLink-GO.ipynb` in Colab and run the cells; it builds with Go and uses a Cloudflare quick tunnel for the public URL.
- **Heroku container via CLI (email + API key):** `HEROKU_EMAIL=.. HEROKU_API_KEY=.. APP_NAME=.. API_ID=.. API_HASH=.. BOT_TOKEN=.. LOG_CHANNEL=.. DATABASE_URI=.. DATABASE_NAME=.. bash deploy/heroku.sh` (installs the CLI, logs in, creates the app on the `container` stack, sets config, `git push heroku`; Heroku builds the Dockerfile). Same thing as a Colab notebook: `colab/FileToLink-GO-Heroku.ipynb`.
- **Heroku buildpack:** `heroku stack:set heroku-24 && heroku buildpacks:set heroku/go && heroku config:set GOFLAGS=-mod=mod` then `git push heroku main` (`Procfile` runs `bin/FileToLink-GO`). Run `go mod tidy` and commit `go.sum` to drop the `GOFLAGS` step. Docker route: `heroku stack:set container` (uses `heroku.yml`).

## Streaming engine
- Each 1 MiB chunk of a download goes to the **least-busy bot** of the pool (not just the bot that took the request); chunks are delivered in order. A bot that gets a FLOOD_WAIT or an error is skipped and the chunk is retried on another bot.
- Files on a foreign DC (e.g. DC4 while the bots live on DC5) use a **dedicated connection pool per bot** (`DC_CONNS` TCP connections, 1 `getFile` each at a time). Pools are opened in the background, at most 2 at once, and pre-warmed when a link is created; until a pool is ready only the bot(s) opening it get chunks.
- HTTP headers are sent as soon as the first chunk arrives, or after 1.5 s if it is slow, so browsers start the download instead of spinning.

| Env | Default | Meaning |
|---|---|---|
| `STREAM_CONCURRENCY` | 6 | chunks in flight per stream (doubled-ish with many bots) |
| `STREAM_PREFETCH` | 4 | chunks buffered per stream |
| `CLIENT_MAX_FETCHES` | 16 | simultaneous `getFile` per bot on its home DC |
| `DC_CONNS` | 3 | TCP connections per bot to each foreign DC |
| `BUFFER_MB` | 96 | memory budget for chunks buffered over **all** streams (main RAM knob) |
| `MEM_LIMIT_MB` | 400 | soft Go GC limit; keeps RSS under the host quota (Heroku Basic = 512). 0 = off |
| `MAX_ACTIVE_STREAMS` / `MAX_STREAMS_PER_IP` | 24 / 16 | HTTP stream caps |

Small hosts (Koyeb free): try `DC_CONNS=2`, `STREAM_CONCURRENCY=4`, `MAX_STREAMS_PER_IP=8` if the CPU saturates.

## Differences you must know
1. **Link hash is new.** gotd has no `file_unique_id`; `?hash=` is now `HMAC-SHA256(HASH_SECRET, media_id)[:8]`. Old Python links won't validate (legacy `/{hash6}{id}` path dropped too).
2. **Access hashes.** Broadcast needs each user's `access_hash`. It is stored on every user's next `/start` or file send. Old Python-era users (no hash) are skipped (`Failed`) until they use the bot once. Admin command menu likewise needs each admin to `/start` once.
3. Helper bots (`MULTI_TOKEN*`) must be **admins of `LOG_CHANNEL`**, same as before.
4. Colored inline buttons (`ButtonStyle`) from the pyrogram fork are not in gotd — plain buttons used.
5. Pinned to `gotd/td v0.130.0` (Go ≥ 1.24).

## Layout
```
main.go                 wiring, helpers, auto-restart, self-ping, logging
internal/config         env parsing
internal/media          file info, naming, link hash
internal/worker         MTProto streaming engine + pool
internal/web            HTTP server + templates
internal/bot            handlers, admin tools
internal/db             MongoDB
```

## Supported versions
| Component | Version |
|---|---|
| [gotd/td](https://github.com/gotd/td) | **v0.130.0** (pinned in `go.mod`) |
| Go | **1.24+** (Docker image builds with 1.25, Heroku buildpack `go1.25`) |
| MongoDB driver | v1.17.1 (any MongoDB 4.4+ / Atlas) |
| Hosts run on | Koyeb, Heroku (container). Docker and Colab notebooks provided, less tested |

## Logo
`assets/logo.svg` (vector) and `assets/logo.png` (512×512, use it as the bot / channel profile picture), `assets/banner.svg` / `banner.png` (README header). Original artwork, free to use with this project.

## Credits & developers
- **Developer:** [Goutham Josh](https://github.com/GouthamSER) — [@GouthamSER](https://github.com/GouthamSER)
- Original Python bot: [FileToLink](https://github.com/GouthamSER/FileToLink)
- MTProto framework: [gotd/td](https://github.com/gotd/td) by the gotd contributors
- Go rewrite, streaming engine and deploy scripts built with AI assistance (Claude).

## Support the project ❤️
If this bot helps you, you can support development via **UPI**:

**`gouthamjosh@sbi`**

Bugs and ideas: open an issue on [GitHub](https://github.com/GouthamSER/FileToLink-GO/issues).

## License
See [LICENSE](LICENSE).
