package bot

// Message templates (HTML). Ported 1:1 from Script.py.
const (
	// fmt: mention, bot username, bot name
	startText = `<b>✨ ʜᴇʏ %s ! ✨</b>

<b>ɪ'ᴍ <a href="https://t.me/%s">%s</a></b> — ʏᴏᴜʀ ᴘᴇʀsᴏɴᴀʟ <b>ꜰɪʟᴇ ➜ ʟɪɴᴋ</b> ʙᴏᴛ.
ᴅʀᴏᴘ ᴀɴʏ ꜰɪʟᴇ ᴀɴᴅ ɪ'ʟʟ ɢɪᴠᴇ ʏᴏᴜ ᴀ <b>sᴛʀᴇᴀᴍ</b> ᴀɴᴅ ᴀ <b>ᴅɪʀᴇᴄᴛ ᴅᴏᴡɴʟᴏᴀᴅ</b> ʟɪɴᴋ ɪɴ sᴇᴄᴏɴᴅs.

<blockquote><b>💎 ᴡʜᴀᴛ ʏᴏᴜ ɢᴇᴛ</b>
⚡ ɪɴsᴛᴀɴᴛ ʟɪɴᴋs, ɴᴏ ᴡᴀɪᴛɪɴɢ
🎬 ᴡᴀᴛᴄʜ ɪɴ ʙʀᴏᴡsᴇʀ, ɴᴏ ᴀᴘᴘ ɴᴇᴇᴅᴇᴅ
🎧 ᴍᴜʟᴛɪ-ᴀᴜᴅɪᴏ + ᴇxᴛᴇʀɴᴀʟ sᴜʙᴛɪᴛʟᴇs
📥 ʀᴇsᴜᴍᴀʙʟᴇ ᴅᴏᴡɴʟᴏᴀᴅs (ᴡᴏʀᴋs ᴡɪᴛʜ ꜰ2ʟ ᴀᴘᴘ)
🚀 ᴍᴜʟᴛɪ-ᴄʟɪᴇɴᴛ ʟᴏᴀᴅ ʙᴀʟᴀɴᴄɪɴɢ
🔒 sᴀꜰᴇ ᴀɴᴅ ᴘʀɪᴠᴀᴛᴇ</blockquote>

<b>🧭 ʜᴏᴡ ɪᴛ ᴡᴏʀᴋs</b>
<b>①</b> sᴇɴᴅ ᴏʀ ꜰᴏʀᴡᴀʀᴅ ᴀ ꜰɪʟᴇ 📂
<b>②</b> ɢᴇᴛ ʏᴏᴜʀ ʟɪɴᴋs 🔗
<b>③</b> sᴛʀᴇᴀᴍ ᴏʀ ᴅᴏᴡɴʟᴏᴀᴅ ᴀɴʏᴡʜᴇʀᴇ 🌍

<i>💫 ᴊᴜsᴛ ᴅʀᴏᴘ ᴀ ꜰɪʟᴇ ᴛᴏ ʙᴇɢɪɴ !</i>`

	// fmt: user id, user mention
	logNewUserText = `<b>🆕 #ɴᴇᴡ_ᴜsᴇʀ</b>

<blockquote>🆔 <b>ɪᴅ</b> : <code>%d</code>
👤 <b>ɴᴀᴍᴇ</b> : %s</blockquote>
🎉 <i>ᴊᴏɪɴᴇᴅ ᴛʜᴇ ʙᴏᴛ</i>`

	// fmt: date, time, version
	restartText = `<b>♻️ ꜰɪʟᴇ ᴛᴏ ʟɪɴᴋ ʙᴏᴛ ʀᴇsᴛᴀʀᴛᴇᴅ</b>

<blockquote>📅 <b>ᴅᴀᴛᴇ</b> : <code>%s</code>
⏰ <b>ᴛɪᴍᴇ</b> : <code>%s</code>
🌏 <b>ᴢᴏɴᴇ</b> : <code>Asia/Kolkata</code>
🟢 <b>sᴛᴀᴛᴜs</b> : <code>ᴏɴʟɪɴᴇ</code>
🛠️ <b>ʙᴜɪʟᴅ</b> : <code>%s</code></blockquote>`

	howText = "<b>🛸 How to use:</b>\n\n" +
		"➊ Send me any file 📂\n" +
		"➋ Get your Stream + Download links instantly 🔗\n" +
		"➌ Stream in-browser or download, share freely 🚀\n\n" +
		"🗑 Want to take a link down? Tap <b>Delete</b> on the message " +
		"I sent you for that file — confirm once, and it's gone for good."

	helpText = "<b>🛸 Help</b>\n\n" +
		"Send me any file (document, video, audio, photo) and I'll give you " +
		"an instant <b>Stream</b> + <b>Download</b> link.\n\n" +
		"/start - Start the bot\n" +
		"/how - How to use\n" +
		"/about - About the bot\n" +
		"/ping - Bot status and response time"

	contactAdmin = "@im_goutham_josh"

	banNotice = "🚫 <b>You have been banned from this bot.</b>\n\n" +
		"Reason: you sent <b>NSFW / adult content</b>, which is not allowed here.\n" +
		"%s" +
		"If you think this is a mistake, contact the admin: " + contactAdmin

	fsubText = "⚠️ <b>You must join our channel to use this bot!</b>\n\n" +
		"1️⃣ Click <b>Join Channel</b> below.\n" +
		"2️⃣ Then click <b>I've Joined</b> to continue."

	updateChannelURL = "https://t.me/wudixh15"
	f2lAppURL        = "https://t.me/wudixh15/4"
)
