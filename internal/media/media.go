// Package media extracts file info from Telegram messages, builds
// human-friendly file names and signs/validates link hashes.
package media

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/tg"
)

// HashLen is the length of the ?hash= value in links.
const HashLen = 8

// ErrNoMedia is returned when a message carries no downloadable media.
var ErrNoMedia = errors.New("no supported media in message")

// FileInfo is everything needed to stream one Telegram file.
type FileInfo struct {
	MsgID   int
	MediaID int64
	Name    string
	Mime    string
	Size    int64
	DCID    int
	Loc     tg.InputFileLocationClass
	Photo   bool
	Fetched time.Time
}

// Hash returns the signed link hash for a media id.
func Hash(secret string, mediaID int64) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(mediaID, 10)))
	return hex.EncodeToString(m.Sum(nil))[:HashLen]
}

// ValidHash does a constant-time compare.
func ValidHash(secret string, mediaID int64, got string) bool {
	return hmac.Equal([]byte(Hash(secret, mediaID)), []byte(got))
}

// Incoming describes media of a user's message that should be copied to the log channel.
type Incoming struct {
	Media tg.InputMediaClass
	Info  *FileInfo
}

// FromMessage reads document/photo media out of a message.
func FromMessage(m *tg.Message) (*FileInfo, error) {
	in, err := Extract(m)
	if err != nil {
		return nil, err
	}
	return in.Info, nil
}

// Extract returns the cached-media input plus file info.
func Extract(m *tg.Message) (*Incoming, error) {
	switch md := m.Media.(type) {
	case *tg.MessageMediaDocument:
		doc, ok := md.Document.(*tg.Document)
		if !ok {
			return nil, ErrNoMedia
		}
		raw, kind := "", "document"
		for _, a := range doc.Attributes {
			switch at := a.(type) {
			case *tg.DocumentAttributeFilename:
				raw = at.FileName
			case *tg.DocumentAttributeVideo:
				if at.RoundMessage {
					kind = "video_note"
				} else if kind == "document" {
					kind = "video"
				}
			case *tg.DocumentAttributeAudio:
				if at.Voice {
					kind = "voice"
				} else if kind == "document" {
					kind = "audio"
				}
			case *tg.DocumentAttributeAnimated:
				kind = "animation"
			case *tg.DocumentAttributeSticker, *tg.DocumentAttributeCustomEmoji:
				return nil, ErrNoMedia
			}
		}
		fi := &FileInfo{
			MsgID:   m.ID,
			MediaID: doc.ID,
			Mime:    doc.MimeType,
			Size:    doc.Size,
			DCID:    doc.DCID,
			Fetched: time.Now(),
			Loc: &tg.InputDocumentFileLocation{
				ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference,
			},
		}
		if fi.Mime == "" {
			fi.Mime = GuessType(raw)
			if fi.Mime == "application/octet-stream" {
				fi.Mime = ""
			}
		}
		fi.Name = GetName(raw, fi.Mime, kind, m.Message, shortID(doc.ID))
		return &Incoming{
			Media: &tg.InputMediaDocument{ID: &tg.InputDocument{
				ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference,
			}},
			Info: fi,
		}, nil

	case *tg.MessageMediaPhoto:
		ph, ok := md.Photo.(*tg.Photo)
		if !ok {
			return nil, ErrNoMedia
		}
		typ, size := bestPhotoSize(ph.Sizes)
		if typ == "" {
			return nil, ErrNoMedia
		}
		fi := &FileInfo{
			MsgID:   m.ID,
			MediaID: ph.ID,
			Mime:    "image/jpeg",
			Size:    size,
			DCID:    ph.DCID,
			Photo:   true,
			Fetched: time.Now(),
			Loc: &tg.InputPhotoFileLocation{
				ID: ph.ID, AccessHash: ph.AccessHash, FileReference: ph.FileReference, ThumbSize: typ,
			},
		}
		fi.Name = GetName("", fi.Mime, "photo", m.Message, shortID(ph.ID))
		return &Incoming{
			Media: &tg.InputMediaPhoto{ID: &tg.InputPhoto{
				ID: ph.ID, AccessHash: ph.AccessHash, FileReference: ph.FileReference,
			}},
			Info: fi,
		}, nil
	}
	return nil, ErrNoMedia
}

func shortID(id int64) string {
	h := sha256.Sum256([]byte(strconv.FormatInt(id, 10)))
	return hex.EncodeToString(h[:])[:8]
}

func bestPhotoSize(sizes []tg.PhotoSizeClass) (string, int64) {
	var (
		typ  string
		best int64
	)
	for _, s := range sizes {
		switch v := s.(type) {
		case *tg.PhotoSize:
			if int64(v.Size) >= best {
				typ, best = v.Type, int64(v.Size)
			}
		case *tg.PhotoSizeProgressive:
			if len(v.Sizes) > 0 {
				if sz := int64(v.Sizes[len(v.Sizes)-1]); sz >= best {
					typ, best = v.Type, sz
				}
			}
		}
	}
	return typ, best
}

// ───────────────────────── naming ─────────────────────────

var (
	extRe        = regexp.MustCompile(`^\.[a-zA-Z0-9]{1,6}$`)
	mdLinkRe     = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	htmlLinkRe   = regexp.MustCompile(`(?is)<a\s+[^>]*>(.*?)</a>`)
	htmlTagRe    = regexp.MustCompile(`<[^>]+>`)
	namePrefixRe = regexp.MustCompile(`(?i)^[▶\x{fe0f}•\s📂🎬-]*(?:File\s*Name|Filename|Title|Name)\s*:\s*`)
)

var mimeExt = map[string]string{
	"video/mp4": ".mp4", "video/x-matroska": ".mkv", "video/webm": ".webm", "video/quicktime": ".mov",
	"video/x-msvideo": ".avi", "video/mpeg": ".mpeg", "video/3gpp": ".3gp", "video/mp2t": ".ts",
	"audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/ogg": ".ogg", "audio/flac": ".flac",
	"audio/x-flac": ".flac", "audio/wav": ".wav", "audio/x-wav": ".wav", "audio/aac": ".aac",
	"audio/opus": ".opus", "image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp",
	"image/gif": ".gif", "application/pdf": ".pdf", "application/zip": ".zip",
	"application/x-rar-compressed": ".rar", "application/vnd.rar": ".rar",
	"application/x-7z-compressed": ".7z", "application/x-tar": ".tar", "application/gzip": ".gz",
	"application/vnd.android.package-archive": ".apk", "text/plain": ".txt",
	"application/json": ".json", "application/x-msdownload": ".exe",
}

var extMime = map[string]string{
	".mkv": "video/x-matroska", ".mp4": "video/mp4", ".webm": "video/webm", ".avi": "video/x-msvideo",
	".mov": "video/quicktime", ".flv": "video/x-flv", ".m4v": "video/x-m4v", ".3gp": "video/3gpp",
	".ts": "video/mp2t", ".wmv": "video/x-ms-wmv", ".mp3": "audio/mpeg", ".flac": "audio/flac",
	".m4a": "audio/mp4", ".ogg": "audio/ogg", ".opus": "audio/opus", ".wav": "audio/wav",
	".aac": "audio/aac", ".apk": "application/vnd.android.package-archive", ".zip": "application/zip",
	".rar": "application/vnd.rar", ".7z": "application/x-7z-compressed", ".pdf": "application/pdf",
	".txt": "text/plain",
}

// GuessType returns a mime type for a file name (octet-stream when unknown).
func GuessType(name string) string {
	ext := strings.ToLower(splitExt(name)[1])
	if t, ok := extMime[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		if i := strings.Index(t, ";"); i > 0 {
			t = t[:i]
		}
		return t
	}
	return "application/octet-stream"
}

// GuessExt returns an extension (with dot) for a mime type, "" if unknown.
func GuessExt(mt string) string {
	if e, ok := mimeExt[strings.ToLower(mt)]; ok {
		return e
	}
	if mt == "" {
		return ""
	}
	if exts, err := mime.ExtensionsByType(mt); err == nil && len(exts) > 0 {
		return exts[0]
	}
	return ""
}

// splitExt mimics Python's os.path.splitext -> [stem, ext].
func splitExt(p string) [2]string {
	slash := strings.LastIndex(p, "/")
	base := p[slash+1:]
	i := strings.LastIndex(base, ".")
	if i < 0 || strings.Trim(base[:i], ".") == "" {
		return [2]string{p, ""}
	}
	cut := slash + 1 + i
	return [2]string{p[:cut], p[cut:]}
}

func ValidExt(e string) bool { return extRe.MatchString(e) }

func runePrefix(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

func joinExt(stem, ext string) string {
	if ext != "" && !strings.HasSuffix(stem, ext) {
		return stem + ext
	}
	return stem
}

// GetName builds the best file name from the raw attribute name, mime,
// media kind and caption (port of the Python get_name()).
func GetName(raw, mt, kind, caption, uniqueID string) string {
	ext := GuessExt(mt)
	if ext == "" {
		switch {
		case kind == "photo" || strings.HasPrefix(mt, "image"):
			ext = ".jpg"
		case kind == "video" || kind == "video_note" || kind == "animation" || strings.HasPrefix(mt, "video"):
			ext = ".mp4"
		case kind == "audio" || strings.HasPrefix(mt, "audio"):
			ext = ".mp3"
		case kind == "voice":
			ext = ".ogg"
		}
	}
	if raw != "" {
		if re := splitExt(raw)[1]; ValidExt(re) {
			ext = re
		}
	}

	candidate, explicit := "", false
	if caption != "" {
		c := mdLinkRe.ReplaceAllString(caption, "[$1]")
		c = htmlLinkRe.ReplaceAllString(c, "$1")
		c = htmlTagRe.ReplaceAllString(c, "")
		for _, ln := range strings.Split(c, "\n") {
			if ln = strings.TrimSpace(ln); ln != "" {
				first := strings.ReplaceAll(ln, "\t", " ")
				first = strings.TrimSpace(namePrefixRe.ReplaceAllString(first, ""))
				if ValidExt(splitExt(first)[1]) {
					explicit = true
				}
				candidate = first
				break
			}
		}
	}

	if candidate != "" {
		candStem := candidate
		if explicit {
			candStem = splitExt(candidate)[0]
		}
		if raw == "" {
			fe := ext
			if explicit {
				fe = splitExt(candidate)[1]
			}
			return joinExt(candStem, fe)
		}
		rs := splitExt(raw)
		rawStem, rawExt := rs[0], rs[1]
		if !ValidExt(rawExt) {
			rawExt = ext
		}
		trunc := strings.HasPrefix(candStem, strings.TrimRight(rawStem, "._- ")) ||
			(len([]rune(rawStem)) >= 20 && strings.Contains(candStem, runePrefix(rawStem, 25))) ||
			(len([]rune(rawStem)) >= 45 && strings.HasPrefix(candStem, runePrefix(rawStem, 40)))
		lr := strings.ToLower(rawStem)
		generic := false
		for _, p := range []string{"video_", "file_", "vid_", "aud_", "img_", "doc_"} {
			if strings.HasPrefix(lr, p) {
				generic = true
			}
		}
		switch strings.ToLower(raw) {
		case "video.mp4", "file", "file.mkv", "video":
			generic = true
		}
		longer := explicit && len(candidate) > len(raw)
		if trunc || generic || longer {
			fe := rawExt
			if fe == "" {
				fe = ext
			}
			if explicit {
				fe = splitExt(candidate)[1]
			}
			return joinExt(candStem, fe)
		}
	}
	if raw != "" {
		return raw
	}
	if uniqueID != "" {
		k := kind
		if k == "document" {
			k = "file"
		}
		return k + "_" + uniqueID + ext
	}
	return kind + ext
}
