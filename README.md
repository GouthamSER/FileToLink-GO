# ⚡ FileToLink-GO

Go rewrite of [FileToLink](https://github.com/GouthamSER/FileToLink) on the **[gotd/td](https://github.com/gotd/td)** MTProto framework.
Send a file to the bot → get a **stream** page + **direct download** link (HTTP Range, multi-client load balancing).

## What is ported
| Python | Go |
|---|---|
| pyrogram bot + plugins | `internal/bot` (gotd `UpdateDispatcher`) |
| `ByteStreamer` / `custom_dl.py` | `internal/worker` (parallel 1 MiB `upload.getFile`, ordered, prefetch) |
| aiohttp routes + Range | `internal/web` (`net/http`, 206/416, HEAD, per-IP + global stream caps) |
| Jinja templates | `internal/web/templates` (`html/template`, embedded) |
| Motor (Mongo) | `internal/db` (mongo-driver; users + bans, ban cache) |
| shortzy / is.gd | `internal/shortener` |
| auto restart / error restart | `internal/supervisor` + `main.go` (graceful, waits for live streams) |

Commands: `/start /how /help /about /ping` · admin: `/stats /users /broadcast /ban /unban /banlist /log /restart`.
Features kept: force-subscribe, 2-tap revoke, `MULTI_TOKEN*` helper bots, shortlinks, ban gate, log channel, auto-restart every 3h, command menu.

## Run
```bash
cp .env.sample .env   # fill it
go mod tidy
go run .
```
Docker: `docker build -t filetolink-go . && docker run --env-file .env -p 8080:8080 filetolink-go`.
Same env vars as the Python bot (`SLEEP_THRESHOLD` dropped — gotd handles flood-waits). New: `HASH_SECRET`, `STREAM_*`, `CLIENT_MAX_FETCHES`, `MAX_*`.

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
License: see LICENSE.
