package bot

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message/markup"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/GouthamSER/FileToLink-GO/internal/media"
	"github.com/GouthamSER/FileToLink-GO/internal/util"
)

// ───────────────────────── message router ─────────────────────────

func (b *Bot) onMessage(ctx context.Context, e tg.Entities, u *tg.UpdateNewMessage) {
	msg, ok := u.Message.(*tg.Message)
	if !ok || msg.Out {
		return
	}
	pu, ok := msg.PeerID.(*tg.PeerUser) // private chats only
	if !ok {
		return
	}
	tu := e.Users[pu.UserID]
	if tu == nil || tu.Bot {
		return
	}
	user := b.remember(tu)

	// ── ban gate: runs before every other handler ──
	if !b.isAdmin(user) && b.DB.IsBanned(ctx, user.ID) {
		b.banNotice(ctx, user, msg.ID)
		return
	}

	if cmd, args, ok := parseCommand(msg.Message); ok {
		b.command(ctx, user, msg, cmd, args)
		return
	}
	switch msg.Media.(type) { // text with a link preview is not a file
	case *tg.MessageMediaDocument, *tg.MessageMediaPhoto:
		b.handleFile(ctx, user, msg)
	}
}

func parseCommand(text string) (cmd string, args []string, ok bool) {
	if !strings.HasPrefix(text, "/") {
		return "", nil, false
	}
	f := strings.Fields(text)
	if len(f) == 0 {
		return "", nil, false
	}
	c := strings.ToLower(strings.TrimPrefix(f[0], "/"))
	if i := strings.Index(c, "@"); i >= 0 {
		c = c[:i]
	}
	return c, f[1:], c != ""
}

func (b *Bot) command(ctx context.Context, user usr, msg *tg.Message, cmd string, args []string) {
	switch cmd {
	case "start":
		b.cmdStart(ctx, user)
	case "how":
		b.reply(ctx, user, msg.ID, howText)
	case "help":
		b.reply(ctx, user, msg.ID, helpText)
	case "about":
		b.reply(ctx, user, msg.ID, fmt.Sprintf("<b>🤖 About</b>\n\nName: <b>%s</b>\nUsername: @%s\nFunction: File → direct stream/download link",
			html.EscapeString(b.me.FirstName), b.me.Username))
	case "ping":
		b.cmdPing(ctx, user, msg.ID)
	case "stats":
		b.cmdStats(ctx, user, msg.ID)
	case "users":
		if !b.requireAdmin(ctx, user, msg.ID) {
			return
		}
		b.reply(ctx, user, msg.ID, fmt.Sprintf("👥 Total users: <code>%d</code>", b.DB.TotalUsers(ctx)))
	case "broadcast":
		b.cmdBroadcast(ctx, user, msg)
	case "ban":
		b.cmdBan(ctx, user, msg, args)
	case "unban":
		b.cmdUnban(ctx, user, msg, args)
	case "banlist":
		b.cmdBanlist(ctx, user, msg.ID)
	case "log":
		b.cmdLog(ctx, user, msg.ID)
	case "restart":
		if !b.requireAdmin(ctx, user, msg.ID) {
			return
		}
		b.reply(ctx, user, msg.ID, "♻️ <b>Bot is restarting...</b>")
		// Graceful: cancels the root context, platform respawns on clean exit.
		b.Shutdown()
	}
}

func (b *Bot) reply(ctx context.Context, user usr, replyTo int, text string) {
	if _, err := b.send(ctx, user.peer(), text, sendOpts{reply: replyTo, noPreview: true}); err != nil {
		slog.Warn("reply failed", "user", user.ID, "err", err)
	}
}

func (b *Bot) requireAdmin(ctx context.Context, user usr, replyTo int) bool {
	if b.isAdmin(user) {
		return true
	}
	b.reply(ctx, user, replyTo, "❌ You are not authorized.")
	return false
}

// ───────────────────────── ban gate ─────────────────────────

func banText(reason string) string {
	r := ""
	if reason != "" {
		r = "Note: <i>" + html.EscapeString(reason) + "</i>\n\n"
	}
	return fmt.Sprintf(banNotice, r)
}

func (b *Bot) banNotice(ctx context.Context, user usr, replyTo int) {
	now := time.Now()
	if v, ok := b.lastNotice.Load(user.ID); ok && now.Sub(v.(time.Time)) < time.Minute {
		return // throttle so a banned user can't make the bot spam back
	}
	b.lastNotice.Store(user.ID, now)
	reason := ""
	if d := b.DB.GetBan(ctx, user.ID); d != nil {
		reason = d.Reason
	}
	_, _ = b.send(ctx, user.peer(), banText(reason), sendOpts{reply: replyTo})
}

// ───────────────────────── force-subscribe ─────────────────────────

func (b *Bot) isSubscribed(ctx context.Context, user usr) bool {
	if b.fsubCh == nil {
		return true
	}
	res, err := b.api.ChannelsGetParticipant(ctx, &tg.ChannelsGetParticipantRequest{
		Channel:     b.fsubCh,
		Participant: user.peer(),
	})
	if err != nil {
		if tgerr.Is(err, "USER_NOT_PARTICIPANT") {
			return false
		}
		return true // can't check (e.g. bot not admin) -> let the user through
	}
	switch p := res.Participant.(type) {
	case *tg.ChannelParticipantLeft:
		return false
	case *tg.ChannelParticipantBanned:
		return p.Left
	}
	return true
}

func (b *Bot) sendFsub(ctx context.Context, user usr, replyTo int) {
	link := fmt.Sprintf("https://t.me/%s", strings.TrimLeft(strconv.FormatInt(b.Cfg.FsubChannel, 10), "@"))
	if inv, err := b.api.MessagesExportChatInvite(ctx, &tg.MessagesExportChatInviteRequest{
		Peer: &tg.InputPeerChannel{ChannelID: b.fsubCh.ChannelID, AccessHash: b.fsubCh.AccessHash},
	}); err == nil {
		if ex, ok := inv.(*tg.ChatInviteExported); ok {
			link = ex.Link
		}
	}
	kb := markup.InlineKeyboard(
		markup.Row(markup.URL("🔔 Join Channel", link)),
		markup.Row(markup.Callback("✅ I've Joined", []byte("check_fsub"))),
	)
	_, _ = b.send(ctx, user.peer(), fsubText, sendOpts{reply: replyTo, markup: kb})
}

// ───────────────────────── /start ─────────────────────────

func (b *Bot) welcome(ctx context.Context, user usr) {
	if isNew, err := b.DB.EnsureUser(ctx, user.ID, user.Name, user.Hash); err != nil {
		slog.Error("db add user", "err", err)
	} else if isNew {
		b.Notify(fmt.Sprintf(logNewUserText, user.ID, user.mention()))
	}
	kb := markup.InlineRow(markup.URL("✨ Update Channel", updateChannelURL))
	_, _ = b.send(ctx, user.peer(),
		fmt.Sprintf(startText, user.mention(), b.me.Username, html.EscapeString(b.me.FirstName)),
		sendOpts{markup: kb})
}

func (b *Bot) cmdStart(ctx context.Context, user usr) {
	if !b.isSubscribed(ctx, user) {
		b.sendFsub(ctx, user, 0)
		return
	}
	b.welcome(ctx, user)
}

func (b *Bot) cmdPing(ctx context.Context, user usr, replyTo int) {
	start := time.Now()
	id, err := b.send(ctx, user.peer(), "🏓 Pinging...", sendOpts{reply: replyTo})
	if err != nil || id == 0 {
		return
	}
	ms := time.Since(start).Milliseconds()
	up := util.ReadableTime(int64(time.Since(b.Started).Seconds()))
	_ = b.edit(ctx, user.peer(), id, fmt.Sprintf("🏓 <b>Pong!</b>\n\n⚡ Response: <code>%d ms</code>\n⏱ Uptime: <code>%s</code>", ms, up), nil)
}

// ───────────────────────── file → link ─────────────────────────

func (b *Bot) handleFile(ctx context.Context, user usr, msg *tg.Message) {
	if !b.isSubscribed(ctx, user) {
		b.sendFsub(ctx, user, msg.ID)
		return
	}
	// remember user (and refresh access hash for broadcasts)
	if isNew, err := b.DB.EnsureUser(ctx, user.ID, user.Name, user.Hash); err == nil && isNew {
		b.Notify(fmt.Sprintf(logNewUserText, user.ID, user.mention()))
	}

	statusID, err := b.send(ctx, user.peer(), "<i>Processing...</i>", sendOpts{reply: msg.ID})
	if err != nil || statusID == 0 {
		return
	}
	fail := func(t string) { _ = b.edit(ctx, user.peer(), statusID, t, nil) }

	in, err := media.Extract(msg)
	if err != nil {
		fail("<i>❌ No supported media found in message.</i>")
		return
	}
	name := in.Info.Name
	if name == "" {
		name = "file"
	}

	// Copy the media into the log channel (our storage backend).
	caption := name
	if r := []rune(caption); len(r) > 1024 {
		caption = string(r[:1024])
	}
	sendReq := &tg.MessagesSendMediaRequest{
		Peer:     b.logPeer(),
		Media:    in.Media,
		Message:  caption,
		RandomID: randID(),
	}
	var upd tg.UpdatesClass
	err = retryFlood(ctx, func() error {
		var e error
		upd, e = b.api.MessagesSendMedia(ctx, sendReq) // same RandomID: safe to repeat
		return e
	})
	if err != nil {
		slog.Error("send to log channel", "err", err)
		fail("<i>Sorry, an error occurred while generating the link:</i> " + html.EscapeString(err.Error()))
		return
	}
	logID := msgIDFromUpdates(upd)
	if logID == 0 {
		fail("<i>❌ Could not store the file.</i>")
		return
	}

	b.Pool.WarmUp(in.Info.DCID, logID) // open DC connections now, so the first click is fast

	hash := media.Hash(b.Cfg.HashSecret, in.Info.MediaID)
	stream := fmt.Sprintf("%swatch/%d?hash=%s", b.Cfg.URL, logID, hash)
	download := fmt.Sprintf("%s%d?hash=%s", b.Cfg.URL, logID, hash)
	if b.Short.Enabled() {
		stream = b.Short.Short(ctx, stream)
		download = b.Short.Short(ctx, download)
	}

	safeName := html.EscapeString(name)

	// log-channel record with quick buttons
	_, _ = b.send(ctx, b.logPeer(),
		fmt.Sprintf("•• Lɪɴᴋ ɢᴇɴᴇʀᴀᴛᴇᴅ ꜰᴏʀ ɪᴅ #%d \n•• ᴜꜱᴇʀɴᴀᴍᴇ : %s \n\n•• File Name : %s", user.ID, user.mention(), safeName),
		sendOpts{reply: logID, noPreview: true, markup: markup.InlineRow(
			markup.URL("🚀 Fast Download 🚀", download),
			markup.URL("🖥️ Watch online 🖥️", stream),
		)})

	dl, st := html.EscapeString(download), html.EscapeString(stream)
	text := fmt.Sprintf("<blockquote>▶ <b>File Name :</b> <i>%s</i>\n\n▶ <b>File Size :</b> %s</blockquote>\n\n"+
		"<blockquote>➞ <b>Download :</b> <a href=\"%s\">%s</a>\n\n➞ <b>Watch Online :</b> <a href=\"%s\">%s</a></blockquote>\n\n"+
		"💡 <i>Tip: Download faster with <a href=\"%s\">F2L Downloader</a> (PC / Android)</i>\n\n"+
		"<blockquote>CC : @%s</blockquote>",
		safeName, util.HumanBytes(in.Info.Size), dl, dl, st, st, f2lAppURL, b.me.Username)

	kb := markup.InlineKeyboard(
		markup.Row(markup.URL("⬇ Download", download), markup.URL("▶ Watch", stream)),
		markup.Row(markup.Callback("⌫ Delete", []byte(fmt.Sprintf("rv_%d_%d", logID, user.ID)))),
	)
	if err := retryFlood(ctx, func() error { return b.edit(ctx, user.peer(), statusID, text, kb) }); err != nil {
		slog.Error("edit status", "err", err)
		fail("<i>Sorry, an error occurred while generating the link:</i> " + html.EscapeString(err.Error()))
	}
}

// ───────────────────────── callbacks ─────────────────────────

func (b *Bot) answer(ctx context.Context, q *tg.UpdateBotCallbackQuery, text string, alert bool) {
	_, err := b.api.MessagesSetBotCallbackAnswer(ctx, &tg.MessagesSetBotCallbackAnswerRequest{
		QueryID: q.QueryID, Message: text, Alert: alert,
	})
	if err != nil {
		slog.Debug("callback answer failed", "err", err)
	}
}

const revokeWindow = 10 * time.Second

func (b *Bot) onCallback(ctx context.Context, e tg.Entities, q *tg.UpdateBotCallbackQuery) {
	tu := e.Users[q.UserID]
	if tu == nil {
		return
	}
	user := b.remember(tu)
	pu, _ := q.Peer.(*tg.PeerUser)
	if pu == nil {
		return
	}

	if !b.isAdmin(user) && b.DB.IsBanned(ctx, user.ID) {
		b.answer(ctx, q, "🚫 You are banned (NSFW content). Contact "+contactAdmin, true)
		return
	}

	data := string(q.Data)
	switch {
	case data == "check_fsub":
		b.cbFsub(ctx, q, user)
	case strings.HasPrefix(data, "rv_"):
		b.cbRevoke(ctx, q, user, data)
	case data == "refresh_stats" || data == "close_stats":
		b.cbStats(ctx, q, user, data)
	}
}

func (b *Bot) cbFsub(ctx context.Context, q *tg.UpdateBotCallbackQuery, user usr) {
	if !b.isSubscribed(ctx, user) {
		b.answer(ctx, q, "❌ You haven't joined yet! Please join and try again.", true)
		return
	}
	_, _ = b.api.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{Revoke: true, ID: []int{q.MsgID}})
	b.answer(ctx, q, "✅ Thanks for joining! You can now use the bot.", true)
	b.welcome(ctx, user)
}

func (b *Bot) cbRevoke(ctx context.Context, q *tg.UpdateBotCallbackQuery, user usr, data string) {
	parts := strings.Split(data, "_")
	if len(parts) != 3 {
		return
	}
	logID, err1 := strconv.Atoi(parts[1])
	owner, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil {
		return
	}
	if user.ID != owner && !b.isAdmin(user) {
		b.answer(ctx, q, "❌ This isn't your file.", true)
		return
	}
	key := fmt.Sprintf("%d_%d", logID, owner)
	if exp, ok := b.revokes.Load(key); ok && time.Now().Before(exp.(time.Time)) {
		b.revokes.Delete(key)
		if _, err := b.api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{
			Channel: b.logCh, ID: []int{logID},
		}); err != nil {
			b.answer(ctx, q, "Failed to revoke: "+err.Error(), true)
			return
		}
		b.Pool.Forget(logID) // links die immediately, not after the metadata cache expires
		b.answer(ctx, q, "🗑 Revoked — links are now dead.", true)
		_ = b.edit(ctx, user.peer(), q.MsgID,
			"🗑 <b>This file has been revoked.</b>\nAll stream/download links for it no longer work.", nil)
		return
	}
	// first tap arms it
	b.revokes.Store(key, time.Now().Add(revokeWindow))
	b.answer(ctx, q, fmt.Sprintf("⚠️ Tap Delete again within %ds to permanently delete this file.", int(revokeWindow.Seconds())), true)
}

// retryFlood runs fn and, on FLOOD_WAIT up to 60 s, sleeps the demanded time and retries
// (max 5 times) instead of surfacing the error to the user.
func retryFlood(ctx context.Context, fn func() error) error {
	var err error
	for i := 0; i < 5; i++ {
		if err = fn(); err == nil {
			return nil
		}
		d, ok := tgerr.AsFloodWait(err)
		if !ok || d > 60*time.Second {
			return err
		}
		slog.Warn("flood wait, retrying", "wait", d)
		select {
		case <-time.After(d + 300*time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}
