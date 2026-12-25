// FileToLink-GO: Telegram file -> direct stream/download link bot (gotd/td, MTProto).
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
	_ "time/tzdata"

	"github.com/GouthamSER/FileToLink-GO/internal/bot"
	"github.com/GouthamSER/FileToLink-GO/internal/config"
	"github.com/GouthamSER/FileToLink-GO/internal/db"
	"github.com/GouthamSER/FileToLink-GO/internal/shortener"
	"github.com/GouthamSER/FileToLink-GO/internal/supervisor"
	"github.com/GouthamSER/FileToLink-GO/internal/web"
	"github.com/GouthamSER/FileToLink-GO/internal/worker"
)

const (
	restartInterval = 3 * time.Hour
	idlePoll        = 15 * time.Second
)

func main() {
	setupLogging()
	cfg, err := config.Load()
	if err != nil {
		fatal(err)
	}
	fmt.Println("\n████ █ ████ File 2 Link ™ (Go) ████ █ ████")

	// Heroku/Koyeb kill the process when RSS passes the plan quota (R14). A soft GC limit
	// makes the runtime collect and return memory before that. GOMEMLIMIT env wins if set.
	if os.Getenv("GOMEMLIMIT") == "" && cfg.MemLimitMB > 0 {
		debug.SetMemoryLimit(int64(cfg.MemLimitMB) << 20)
		slog.Info("memory limit set", "mb", cfg.MemLimitMB, "stream_buffer_mb", cfg.BufferMB)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	database, err := db.Connect(ctx, cfg.DatabaseURI, cfg.DatabaseName)
	if err != nil {
		fatal(fmt.Errorf("mongo: %w", err))
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		database.Close(c)
	}()

	// A wanted restart (auto, /restart, network error) re-executes the binary in place.
	// Just exiting is not enough: Railway's default "On Failure" policy (and others like
	// it) leaves a process that exited with code 0 stopped.
	var again atomic.Bool
	restart := func() { again.Store(true); stop() }

	started := time.Now()
	pool := worker.NewPool()
	tune := worker.Tuning{Concurrency: cfg.StreamConcurrency, Prefetch: cfg.StreamPrefetch, ClientFetchs: cfg.ClientMaxFetches, DCConns: cfg.DCConns, BufferChunks: cfg.BufferMB}

	b := &bot.Bot{
		Cfg: cfg, DB: database, Pool: pool, Started: started, Shutdown: restart,
		Short: shortener.New(cfg.ISGD, cfg.Shortlink, cfg.ShortlinkURL, cfg.ShortlinkAPI),
	}
	sup := &supervisor.Supervisor{Active: pool.Active, Notify: b.Notify, Shutdown: restart}
	srv := web.New(cfg, pool, started)
	srv.OnFatalError = sup.OnError

	var wg sync.WaitGroup
	_ = os.MkdirAll("sessions", 0o700)

	// ── helper bots (MULTI_TOKEN*) ──
	for i, tok := range cfg.MultiTokens {
		id := i + 1
		wg.Add(1)
		go func() {
			defer wg.Done()
			runHelper(ctx, cfg, pool, tune, id, tok)
		}()
	}

	// ── main bot ──
	disp := tg.NewUpdateDispatcher()
	client := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{
		UpdateHandler:  disp,
		SessionStorage: &telegram.FileSessionStorage{Path: "sessions/" + cfg.Session + ".session"},
		Logger:         zap.NewNop(),
	})

	mainErr := make(chan error, 1)
	go func() {
		mainErr <- client.Run(ctx, func(ctx context.Context) error {
			if err := ensureBot(ctx, client, cfg.BotToken); err != nil {
				return err
			}
			if err := b.Attach(ctx, client); err != nil {
				return err
			}
			b.Register(&disp)

			w := worker.New(0, client, tune)
			if err := w.Init(ctx, config.ChannelID(cfg.LogChannel)); err != nil {
				return err
			}
			pool.Add(w)
			slog.Info("main bot online", "username", b.Username())

			b.SetCommands(ctx)
			b.SendStartupMessage()

			go func() {
				if err := srv.Run(ctx); err != nil && err != http.ErrServerClosed {
					slog.Error("web server", "err", err)
					stop()
				}
			}()
			go selfPing(ctx, cfg)
			if cfg.AutoRestart {
				slog.Info("Auto Restart: ON", "interval", restartInterval)
				go autoRestart(ctx, pool, b, restart)
			} else {
				slog.Info("Auto Restart: OFF")
			}

			<-ctx.Done()
			slog.Info("shutdown signal received, cleaning up...")
			return nil
		})
	}()

	select {
	case err := <-mainErr:
		if err != nil {
			slog.Error("main client stopped", "err", err)
			stop()
		}
	case <-ctx.Done():
		select {
		case <-mainErr:
		case <-time.After(20 * time.Second):
			slog.Warn("graceful shutdown exceeded 20s, exiting anyway")
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	if again.Load() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		database.Close(c) // Exec skips deferred calls
		cancel()
		exe, err := os.Executable()
		if err == nil {
			slog.Info("restarting process in place")
			err = syscall.Exec(exe, os.Args, os.Environ())
		}
		fatal(fmt.Errorf("restart: %w", err)) // non-zero exit, so the platform restarts us
	}
	slog.Info("shutdown complete. bye 👋")
}

// helperSem limits how many helper clients connect/log in at once. 20+ bots doing the
// DC migration + auth key exchange together starve the small dyno CPU and several of
// them time out ("migrate to dc: context deadline exceeded") and get dropped.
var helperSem = make(chan struct{}, 4)

// runHelper keeps one helper bot alive: staggered start, and a retry with backoff if the
// start fails or the connection is lost, so a slow boot never loses a bot for good.
func runHelper(ctx context.Context, cfg *config.Config, pool *worker.Pool, tune worker.Tuning, id int, token string) {
	for attempt := 1; ctx.Err() == nil; attempt++ {
		slog.Info("starting helper client", "id", id, "attempt", attempt)
		err := runHelperOnce(ctx, cfg, pool, tune, id, token)
		if ctx.Err() != nil {
			return
		}
		slog.Error("helper client failed (is it admin in LOG_CHANNEL?)", "id", id, "attempt", attempt, "err", err)
		wait := time.Duration(attempt) * 15 * time.Second
		if wait > 2*time.Minute {
			wait = 2 * time.Minute
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

func runHelperOnce(ctx context.Context, cfg *config.Config, pool *worker.Pool, tune worker.Tuning, id int, token string) error {
	select {
	case helperSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	var once sync.Once
	release := func() { once.Do(func() { <-helperSem }) }
	defer release()

	c := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{
		NoUpdates:      true,
		SessionStorage: &telegram.FileSessionStorage{Path: fmt.Sprintf("sessions/%s_%d.session", cfg.Session, id)},
		Logger:         zap.NewNop(),
	})
	return c.Run(ctx, func(ctx context.Context) error {
		if err := ensureBot(ctx, c, token); err != nil {
			return err
		}
		w := worker.New(id, c, tune)
		if err := w.Init(ctx, config.ChannelID(cfg.LogChannel)); err != nil {
			return err
		}
		pool.Add(w)
		defer pool.Remove(id)
		release() // connected: let the next bot start
		slog.Info("helper client ready", "id", id)
		<-ctx.Done()
		return nil
	})
}

func ensureBot(ctx context.Context, c *telegram.Client, token string) error {
	st, err := c.Auth().Status(ctx)
	if err != nil {
		return err
	}
	if st.Authorized {
		return nil
	}
	_, err = c.Auth().Bot(ctx, token)
	return err
}

// autoRestart exits cleanly after restartInterval, waiting until no stream is live.
func autoRestart(ctx context.Context, pool *worker.Pool, b *bot.Bot, stop func()) {
	select {
	case <-time.After(restartInterval):
	case <-ctx.Done():
		return
	}
	for pool.Active() > 0 {
		slog.Info("auto restart delayed", "active_streams", pool.Active())
		select {
		case <-time.After(idlePoll):
		case <-ctx.Done():
			return
		}
	}
	now := time.Now().In(supervisor.IST()).Format("02-01-2006 | 03:04:05 PM")
	b.Notify(fmt.Sprintf("♻️ <b>Auto Restart Triggered</b>\n\n⏰ Time: <code>%s</code>\n🕕 Interval: <code>%d Hours</code>", now, int(restartInterval.Hours())))
	slog.Info("restarting bot", "after", restartInterval)
	stop() // main re-executes the process
}

// selfPing keeps free-tier hosts awake.
func selfPing(ctx context.Context, cfg *config.Config) {
	if cfg.URL == "" {
		return
	}
	interval := 5 * time.Minute
	if cfg.OnHeroku {
		interval = cfg.PingInterval
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			resp, err := hc.Get(cfg.URL)
			if err != nil {
				slog.Warn("self-ping failed", "err", err)
				continue
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			slog.Debug("self-ping", "status", resp.StatusCode)
		}
	}
}

func fatal(err error) {
	slog.Error("fatal", "err", err)
	os.Exit(1)
}

// ───────────────────────── logging ─────────────────────────

// teeHandler: everything -> stdout, ERROR+ -> TELEGRAM BOT.LOG (sent by /log).
type teeHandler struct{ a, b slog.Handler }

func (t teeHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return t.a.Enabled(ctx, l) || t.b.Enabled(ctx, l)
}
func (t teeHandler) Handle(ctx context.Context, r slog.Record) error {
	if t.a.Enabled(ctx, r.Level) {
		_ = t.a.Handle(ctx, r)
	}
	if t.b.Enabled(ctx, r.Level) {
		_ = t.b.Handle(ctx, r)
	}
	return nil
}
func (t teeHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return teeHandler{t.a.WithAttrs(a), t.b.WithAttrs(a)}
}
func (t teeHandler) WithGroup(n string) slog.Handler {
	return teeHandler{t.a.WithGroup(n), t.b.WithGroup(n)}
}

func setupLogging() {
	out := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	f, err := os.OpenFile(bot.LogFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		slog.SetDefault(slog.New(out))
		return
	}
	file := slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelError})
	slog.SetDefault(slog.New(teeHandler{out, file}))
}
