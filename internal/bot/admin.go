package bot

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/markup"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/mem"
	gnet "github.com/shirou/gopsutil/v3/net"

	"github.com/GouthamSER/FileToLink-GO/internal/db"
	"github.com/GouthamSER/FileToLink-GO/internal/util"
)

// LogFile is where ERROR-level logs are written (sent by /log).
const LogFile = "TELEGRAM BOT.LOG"

// ───────────────────────── /stats ─────────────────────────

func (b *Bot) statsText(ctx context.Context) string {
	bootT, _ := host.BootTime()
	sysUp := util.ReadableTime(time.Now().Unix() - int64(bootT))
	botUp := util.ReadableTime(int64(time.Since(b.Started).Seconds()))

	cpuPct := 0.0
	if p, err := cpu.PercentWithContext(ctx, 500*time.Millisecond, false); err == nil && len(p) > 0 {
		cpuPct = p[0]
	}
	cores, _ := cpu.Counts(false)
	freq := "N/A"
	if info, err := cpu.InfoWithContext(ctx); err == nil && len(info) > 0 && info[0].Mhz > 0 {
		freq = fmt.Sprintf("%.2f GHz", info[0].Mhz/1000)
	}
	coresS := "N/A"
	if cores > 0 {
		coresS = strconv.Itoa(cores)
	}
	vm, _ := mem.VirtualMemoryWithContext(ctx)
	du, _ := disk.UsageWithContext(ctx, "/")
	var sent, recv uint64
	if io, err := gnet.IOCountersWithContext(ctx, false); err == nil && len(io) > 0 {
		sent, recv = io[0].BytesSent, io[0].BytesRecv
	}
	var vt, vu, va uint64
	var vp float64
	if vm != nil {
		vt, vu, va, vp = vm.Total, vm.Used, vm.Available, vm.UsedPercent
	}
	var dt, dused, df uint64
	var dp float64
	if du != nil {
		dt, dused, df, dp = du.Total, du.Used, du.Free, du.UsedPercent
	}
	return fmt.Sprintf("<blockquote>📊 <b>Bot System Statistics</b>\n\n"+
		"👥 <b>Total Users:</b> <code>%d</code>\n\n"+
		"⏰ <b>System Uptime:</b> <code>%s</code>\n🤖 <b>Bot Uptime:</b> <code>%s</code>\n\n"+
		"⚙️ <b>CPU Usage:</b> <code>%.1f%%</code>\n🔢 <b>CPU Cores:</b> <code>%s</code>\n⚡ <b>CPU Frequency:</b> <code>%s</code>\n\n"+
		"🧠 <b>RAM Usage:</b> <code>%s / %s</code> (<code>%.1f%%</code>)\n💚 <b>RAM Free:</b> <code>%s</code>\n\n"+
		"💾 <b>Disk Usage:</b> <code>%s / %s</code> (<code>%.1f%%</code>)\n📁 <b>Disk Free:</b> <code>%s</code>\n\n"+
		"📤 <b>Upload:</b> <code>%s</code>\n📥 <b>Download:</b> <code>%s</code>\n\n"+
		"🌐 <b>Active Streams:</b> <code>%d</code> on <code>%d</code> client(s)\n\n"+
		"🚀 <b>Status:</b> Bot running smoothly!</blockquote>",
		b.DB.TotalUsers(ctx), sysUp, botUp, cpuPct, coresS, freq,
		util.HumanBytesShort(vu), util.HumanBytesShort(vt), vp, util.HumanBytesShort(va),
		util.HumanBytesShort(dused), util.HumanBytesShort(dt), dp, util.HumanBytesShort(df),
		util.HumanBytesShort(sent), util.HumanBytesShort(recv),
		b.Pool.Active(), b.Pool.Len())
}

func statsKB() tg.ReplyMarkupClass {
	return markup.InlineKeyboard(
		markup.Row(markup.Callback("🔄 Refresh", []byte("refresh_stats"))),
		markup.Row(markup.Callback("❌ Close", []byte("close_stats"))),
	)
}

func (b *Bot) cmdStats(ctx context.Context, user usr, replyTo int) {
	if !b.requireAdmin(ctx, user, replyTo) {
		return
	}
	id, err := b.send(ctx, user.peer(), "📊 Fetching statistics...", sendOpts{reply: replyTo})
	if err != nil || id == 0 {
		return
	}
	if err := b.edit(ctx, user.peer(), id, b.statsText(ctx), statsKB()); err != nil {
		b.reply(ctx, user, replyTo, "❌ <b>Error:</b> <code>"+html.EscapeString(err.Error())+"</code>")
	}
}

func (b *Bot) cbStats(ctx context.Context, q *tg.UpdateBotCallbackQuery, user usr, data string) {
	if !b.isAdmin(user) {
		b.answer(ctx, q, "❌ You are not authorized!", true)
		return
	}
	if data == "close_stats" {
		_, _ = b.api.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{Revoke: true, ID: []int{q.MsgID}})
		return
	}
	b.answer(ctx, q, "🔄 Refreshing stats...", false)
	if err := b.edit(ctx, user.peer(), q.MsgID, b.statsText(ctx), statsKB()); err != nil &&
		!tgerr.Is(err, "MESSAGE_NOT_MODIFIED") {
		b.answer(ctx, q, "❌ Error: "+err.Error(), true)
	}
}

// ───────────────────────── /log ─────────────────────────

func (b *Bot) cmdLog(ctx context.Context, user usr, replyTo int) {
	if !b.requireAdmin(ctx, user, replyTo) {
		return
	}
	if st, err := os.Stat(LogFile); err != nil || st.Size() == 0 {
		b.reply(ctx, user, replyTo, "📄 Log empty (no errors logged).")
		return
	}
	up := uploader.NewUploader(b.api)
	f, err := up.FromPath(ctx, LogFile)
	if err != nil {
		b.reply(ctx, user, replyTo, "❌ <code>"+html.EscapeString(err.Error())+"</code>")
		return
	}
	_, err = b.sender.To(user.peer()).Reply(replyTo).Media(ctx,
		message.UploadedDocument(f, b.styled("📄 Bot error log")).Filename("TELEGRAM_BOT.LOG").MIME("text/plain"))
	if err != nil {
		slog.Error("send log", "err", err)
	}
}

// ───────────────────────── /broadcast ─────────────────────────

func replyID(m *tg.Message) int {
	if h, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok {
		return h.ReplyToMsgID
	}
	return 0
}

func (b *Bot) cmdBroadcast(ctx context.Context, admin usr, msg *tg.Message) {
	if !b.isAdmin(admin) {
		return
	}
	rid := replyID(msg)
	if rid == 0 {
		b.reply(ctx, admin, msg.ID, "Reply to a message with /broadcast to send it to all users.")
		return
	}
	if !b.DB.Enabled() {
		b.reply(ctx, admin, msg.ID, "❌ No users found in database, or database is not connected.")
		return
	}
	stID, err := b.send(ctx, admin.peer(), "Broadcasting your messages...", sendOpts{reply: msg.ID})
	if err != nil {
		return
	}
	total := b.DB.TotalUsers(ctx)
	start := time.Now()
	var done, success, blocked, deleted, failed int64
	progress := func(head string) string {
		return fmt.Sprintf("%s\n\nTotal Users: %d\nCompleted: %d / %d\nSuccess: %d\nBlocked: %d\nDeleted: %d\nFailed: %d",
			head, total, done, total, success, blocked, deleted, failed)
	}
	_ = b.DB.EachUser(ctx, func(u db.User) bool {
		switch b.copyTo(ctx, admin, rid, u) {
		case "ok":
			success++
		case "blocked":
			blocked++
		case "deleted":
			deleted++
		default:
			failed++
		}
		done++
		if done%20 == 0 {
			_ = b.edit(ctx, admin.peer(), stID, progress("Broadcast in progress:"), nil)
		}
		return ctx.Err() == nil
	})
	took := time.Since(start).Round(time.Second)
	_ = b.edit(ctx, admin.peer(), stID, progress(fmt.Sprintf("Broadcast Completed:\nCompleted in %s.", took)), nil)
}

// copyTo forwards (without author) the admin's replied message to one user.
func (b *Bot) copyTo(ctx context.Context, admin usr, msgID int, u db.User) string {
	for try := 0; try < 3; try++ {
		_, err := b.api.MessagesForwardMessages(ctx, &tg.MessagesForwardMessagesRequest{
			FromPeer:   admin.peer(),
			ID:         []int{msgID},
			RandomID:   []int64{randID()},
			ToPeer:     &tg.InputPeerUser{UserID: u.ID, AccessHash: u.AccessHash},
			DropAuthor: true,
		})
		if err == nil {
			return "ok"
		}
		if d, ok := tgerr.AsFloodWait(err); ok {
			time.Sleep(d + time.Second)
			continue
		}
		switch {
		case tgerr.Is(err, "INPUT_USER_DEACTIVATED", "USER_DEACTIVATED"):
			b.DB.DeleteUser(ctx, u.ID)
			slog.Info("broadcast: removed deleted account", "user", u.ID)
			return "deleted"
		case tgerr.Is(err, "USER_IS_BLOCKED"):
			return "blocked"
		case tgerr.Is(err, "PEER_ID_INVALID"):
			// no usable access hash stored (old Python-era record) - keep user, skip
			return "error"
		}
		slog.Error("broadcast failed", "user", u.ID, "err", err)
		return "error"
	}
	return "error"
}

// ───────────────────────── ban / unban / banlist ─────────────────────────

type target struct {
	id       int64
	name     string
	username string
	reason   string
}

func (b *Bot) resolveTarget(ctx context.Context, admin usr, msg *tg.Message, args []string) *target {
	usage := "Usage:\n<code>/ban &lt;user_id | @username&gt; [reason]</code>\nor reply to a forwarded user message with <code>/ban</code>"
	if len(args) > 0 {
		t := &target{reason: strings.Join(args[1:], " ")}
		arg := strings.TrimSpace(args[0])
		if id, err := strconv.ParseInt(arg, 10, 64); err == nil {
			t.id = id
			if h := b.DB.AccessHash(ctx, id); h != 0 {
				if us, err := b.api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUser{UserID: id, AccessHash: h}}); err == nil {
					for _, x := range us {
						if u, ok := x.(*tg.User); ok {
							t.name, t.username = u.FirstName, u.Username
						}
					}
				}
			}
			return t
		}
		res, err := b.api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: strings.TrimPrefix(arg, "@")})
		if err == nil {
			for _, x := range res.Users {
				if u, ok := x.(*tg.User); ok {
					b.remember(u)
					t.id, t.name, t.username = u.ID, u.FirstName, u.Username
					return t
				}
			}
		}
		b.reply(ctx, admin, msg.ID, fmt.Sprintf("❌ Can't resolve <code>%s</code>.\nUsername unknown — use the numeric user ID.", html.EscapeString(arg)))
		return nil
	}
	if rid := replyID(msg); rid != 0 {
		res, err := b.api.MessagesGetMessages(ctx, []tg.InputMessageClass{&tg.InputMessageID{ID: rid}})
		if err == nil {
			if mod, ok := res.AsModified(); ok {
				for _, m := range mod.GetMessages() {
					rm, ok := m.(*tg.Message)
					if !ok {
						continue
					}
					var uid int64
					if fw, ok := rm.GetFwdFrom(); ok {
						if p, ok := fw.FromID.(*tg.PeerUser); ok {
							uid = p.UserID
						}
					}
					if uid == 0 && !rm.Out {
						if p, ok := rm.PeerID.(*tg.PeerUser); ok {
							uid = p.UserID
						}
					}
					if uid != 0 {
						t := &target{id: uid}
						for _, x := range mod.GetUsers() {
							if u, ok := x.(*tg.User); ok && u.ID == uid {
								t.name, t.username = u.FirstName, u.Username
							}
						}
						return t
					}
				}
			}
		}
	}
	b.reply(ctx, admin, msg.ID, usage)
	return nil
}

func (b *Bot) cmdBan(ctx context.Context, admin usr, msg *tg.Message, args []string) {
	if !b.isAdmin(admin) {
		return
	}
	t := b.resolveTarget(ctx, admin, msg, args)
	if t == nil {
		return
	}
	if b.Cfg.IsAdmin(t.id, t.username) {
		b.reply(ctx, admin, msg.ID, "❌ Can't ban an admin.")
		return
	}
	already := b.DB.IsBanned(ctx, t.id)
	if err := b.DB.BanUser(ctx, db.Ban{ID: t.id, Name: t.name, Username: t.username, Reason: t.reason, BannedBy: admin.ID}); err != nil {
		slog.Error("ban_user failed", "err", err)
		b.reply(ctx, admin, msg.ID, "❌ DB error: <code>"+html.EscapeString(err.Error())+"</code>")
		return
	}
	notified := b.notifyUser(ctx, t.id, banText(t.reason))
	who := fmt.Sprintf("<code>%d</code>", t.id)
	if t.username != "" {
		who += " (@" + t.username + ")"
	}
	verb := "🚫 Banned"
	if already {
		verb = "♻️ Already banned, updated"
	}
	n := "❌ (user unreachable)"
	if notified {
		n = "✅"
	}
	b.reply(ctx, admin, msg.ID, fmt.Sprintf("%s: %s\nNotice sent: %s", verb, who, n))
}

func (b *Bot) notifyUser(ctx context.Context, id int64, text string) bool {
	var h int64
	if v, ok := b.hashes.Load(id); ok {
		h = v.(int64)
	} else {
		h = b.DB.AccessHash(ctx, id)
	}
	_, err := b.send(ctx, &tg.InputPeerUser{UserID: id, AccessHash: h}, text, sendOpts{})
	return err == nil
}

func (b *Bot) cmdUnban(ctx context.Context, admin usr, msg *tg.Message, args []string) {
	if !b.isAdmin(admin) {
		return
	}
	t := b.resolveTarget(ctx, admin, msg, args)
	if t == nil {
		return
	}
	if !b.DB.UnbanUser(ctx, t.id) {
		b.reply(ctx, admin, msg.ID, fmt.Sprintf("ℹ️ <code>%d</code> is not banned.", t.id))
		return
	}
	b.notifyUser(ctx, t.id, "✅ You have been unbanned. Please follow the rules.")
	b.reply(ctx, admin, msg.ID, fmt.Sprintf("✅ Unbanned <code>%d</code>", t.id))
}

func (b *Bot) cmdBanlist(ctx context.Context, admin usr, replyTo int) {
	if !b.isAdmin(admin) {
		return
	}
	docs := b.DB.Banned(ctx, 50)
	if len(docs) == 0 {
		b.reply(ctx, admin, replyTo, "No banned users.")
		return
	}
	var sb strings.Builder
	for _, d := range docs {
		sb.WriteString("• <code>" + strconv.FormatInt(d.ID, 10) + "</code>")
		if d.Username != "" {
			sb.WriteString(" @" + d.Username)
		}
		if d.Reason != "" {
			sb.WriteString(" — " + html.EscapeString(d.Reason))
		}
		sb.WriteString("\n")
	}
	b.reply(ctx, admin, replyTo, fmt.Sprintf("🚫 <b>Banned users (%d)</b>\n\n%s", b.DB.TotalBanned(ctx), sb.String()))
}

// ───────────────────────── command menu ─────────────────────────

var userCommands = []tg.BotCommand{
	{Command: "start", Description: "Start the bot and get a welcome message"},
	{Command: "how", Description: "How to use the bot"},
	{Command: "help", Description: "Show help and usage instructions"},
	{Command: "about", Description: "Get information about the bot"},
	{Command: "ping", Description: "Check the bot's status and response time"},
}

var adminCommands = []tg.BotCommand{
	{Command: "stats", Description: "(Admin) View usage statistics and resource consumption"},
	{Command: "users", Description: "(Admin) Show the total number of users"},
	{Command: "broadcast", Description: "(Admin) Send a message to all users"},
	{Command: "ban", Description: "(Admin) Ban a user"},
	{Command: "unban", Description: "(Admin) Unban a user"},
	{Command: "banlist", Description: "(Admin) List banned users"},
	{Command: "log", Description: "(Admin) Send bot logs"},
	{Command: "restart", Description: "(Admin) Restart the bot"},
}

// SetCommands registers the command menus on every startup.
func (b *Bot) SetCommands(ctx context.Context) {
	if _, err := b.api.BotsSetBotCommands(ctx, &tg.BotsSetBotCommandsRequest{
		Scope: &tg.BotCommandScopeDefault{}, LangCode: "", Commands: userCommands,
	}); err != nil {
		slog.Error("failed to set default bot commands", "err", err)
		return
	}
	all := append(append([]tg.BotCommand{}, userCommands...), adminCommands...)
	for _, id := range b.Cfg.AdminIDs() {
		h := b.DB.AccessHash(ctx, id)
		if h == 0 {
			slog.Warn("admin command menu not set (admin must /start the bot once)", "admin", id)
			continue
		}
		if _, err := b.api.BotsSetBotCommands(ctx, &tg.BotsSetBotCommandsRequest{
			Scope:    &tg.BotCommandScopePeer{Peer: &tg.InputPeerUser{UserID: id, AccessHash: h}},
			LangCode: "", Commands: all,
		}); err != nil {
			slog.Warn("admin command menu not set", "admin", id, "err", err)
		}
	}
}
