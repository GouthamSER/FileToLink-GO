// Package bot contains all Telegram bot logic (handlers, commands, admin tools).
package bot

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"html"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	htmlstyle "github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/tg"

	"github.com/GouthamSER/FileToLink-GO/internal/config"
	"github.com/GouthamSER/FileToLink-GO/internal/db"
	"github.com/GouthamSER/FileToLink-GO/internal/shortener"
	"github.com/GouthamSER/FileToLink-GO/internal/supervisor"
	"github.com/GouthamSER/FileToLink-GO/internal/worker"
)

// Version is shown in the restart message.
const Version = "v2.0.0-go"

// Bot is the main-bot state.
type Bot struct {
	Cfg   *config.Config
	DB    *db.DB
	Pool  *worker.Pool
	Short *shortener.Shortener

	Shutdown func()
	Started  time.Time

	ctx    context.Context
	client *telegram.Client
	api    *tg.Client
	sender *message.Sender
	me     *tg.User

	logCh  *tg.InputChannel
	fsubCh *tg.InputChannel

	hashes     sync.Map // user id -> access hash (for mention resolution)
	lastNotice sync.Map // user id -> time.Time
	revokes    sync.Map // revoke key -> expiry
	statsMu    sync.Mutex
}

// Attach wires the bot to an authorized client. Call before registering handlers.
func (b *Bot) Attach(ctx context.Context, c *telegram.Client) error {
	b.ctx, b.client = ctx, c
	b.api = tg.NewClient(c)
	b.sender = message.NewSender(b.api)

	me, err := c.Self(ctx)
	if err != nil {
		return fmt.Errorf("get me: %w", err)
	}
	b.me = me

	b.logCh, err = worker.ResolveChannel(ctx, b.api, config.ChannelID(b.Cfg.LogChannel))
	if err != nil {
		return fmt.Errorf("LOG_CHANNEL: %w", err)
	}
	if b.Cfg.FsubChannel != 0 {
		if b.fsubCh, err = worker.ResolveChannel(ctx, b.api, config.ChannelID(b.Cfg.FsubChannel)); err != nil {
			slog.Warn("FSUB_CHANNEL unreachable - force-subscribe will be skipped", "err", err)
		}
	}
	return nil
}

// API exposes the raw client (used by main for the startup message).
func (b *Bot) API() *tg.Client { return b.api }

// Username returns the bot's @username (without @).
func (b *Bot) Username() string { return b.me.Username }

// Register hooks all update handlers into the dispatcher.
func (b *Bot) Register(d *tg.UpdateDispatcher) {
	d.OnNewMessage(func(_ context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
		go b.safe("message", func() { b.onMessage(b.ctx, e, u) })
		return nil
	})
	d.OnBotCallbackQuery(func(_ context.Context, e tg.Entities, u *tg.UpdateBotCallbackQuery) error {
		go b.safe("callback", func() { b.onCallback(b.ctx, e, u) })
		return nil
	})
}

func (b *Bot) safe(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic in handler", "handler", what, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

// ───────────────────────── helpers ─────────────────────────

type usr struct {
	ID       int64
	Name     string
	Username string
	Hash     int64
}

func (u usr) mention() string {
	n := u.Name
	if n == "" {
		n = "User"
	}
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, u.ID, html.EscapeString(n))
}

func (u usr) peer() *tg.InputPeerUser { return &tg.InputPeerUser{UserID: u.ID, AccessHash: u.Hash} }

func (b *Bot) remember(u *tg.User) usr {
	name := strings.TrimSpace(u.FirstName)
	un := u.Username
	if un == "" {
		for _, x := range u.Usernames {
			if x.Active {
				un = x.Username
				break
			}
		}
	}
	b.hashes.Store(u.ID, u.AccessHash)
	return usr{ID: u.ID, Name: name, Username: un, Hash: u.AccessHash}
}

func (b *Bot) resolveInputUser(id int64) (tg.InputUserClass, error) {
	var h int64
	if v, ok := b.hashes.Load(id); ok {
		h = v.(int64)
	}
	return &tg.InputUser{UserID: id, AccessHash: h}, nil
}

func (b *Bot) isAdmin(u usr) bool { return b.Cfg.IsAdmin(u.ID, u.Username) }

func randID() int64 {
	var x [8]byte
	_, _ = rand.Read(x[:])
	return int64(binary.LittleEndian.Uint64(x[:]))
}

func (b *Bot) styled(s string) message.StyledTextOption {
	return htmlstyle.String(b.resolveInputUser, s)
}

type sendOpts struct {
	reply     int
	markup    tg.ReplyMarkupClass
	noPreview bool
}

// send posts an HTML message and returns its id.
func (b *Bot) send(ctx context.Context, peer tg.InputPeerClass, text string, o sendOpts) (int, error) {
	r := &b.sender.To(peer).Builder
	if o.reply != 0 {
		r = r.Reply(o.reply)
	}
	if o.markup != nil {
		r = r.Markup(o.markup)
	}
	if o.noPreview {
		r = r.NoWebpage()
	}
	upd, err := r.StyledText(ctx, b.styled(text))
	if err != nil {
		return 0, err
	}
	return msgIDFromUpdates(upd), nil
}

// edit edits an HTML message.
func (b *Bot) edit(ctx context.Context, peer tg.InputPeerClass, id int, text string, markup tg.ReplyMarkupClass) error {
	r := &b.sender.To(peer).Builder
	if markup != nil {
		r = r.Markup(markup)
	}
	_, err := r.Edit(id).StyledText(ctx, b.styled(text))
	return err
}

func (b *Bot) logPeer() *tg.InputPeerChannel {
	return &tg.InputPeerChannel{ChannelID: b.logCh.ChannelID, AccessHash: b.logCh.AccessHash}
}

// Notify posts an HTML message to the log channel.
func (b *Bot) Notify(text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := b.send(ctx, b.logPeer(), text, sendOpts{}); err != nil {
		slog.Error("log channel message failed", "err", err)
	}
}

// SendStartupMessage posts the "restarted" notice.
func (b *Bot) SendStartupMessage() {
	now := time.Now().In(supervisor.IST())
	b.Notify(fmt.Sprintf(restartText, now.Format("2006-01-02"), now.Format("03:04:05 PM"), Version))
}

// msgIDFromUpdates extracts the id of the message created by a send call.
func msgIDFromUpdates(u tg.UpdatesClass) int {
	switch v := u.(type) {
	case *tg.UpdateShortSentMessage:
		return v.ID
	case *tg.Updates:
		return idFromList(v.Updates)
	case *tg.UpdatesCombined:
		return idFromList(v.Updates)
	}
	return 0
}

func idFromList(list []tg.UpdateClass) int {
	id := 0
	for _, up := range list {
		switch x := up.(type) {
		case *tg.UpdateNewChannelMessage:
			if m, ok := x.Message.(*tg.Message); ok {
				return m.ID
			}
		case *tg.UpdateNewMessage:
			if m, ok := x.Message.(*tg.Message); ok {
				return m.ID
			}
		case *tg.UpdateMessageID:
			id = x.ID
		}
	}
	return id
}
