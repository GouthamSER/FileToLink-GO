package web

import (
	"embed"
	"html/template"
	"net/url"
	"path"
	"strings"

	"github.com/GouthamSER/FileToLink-GO/internal/media"
	"github.com/GouthamSER/FileToLink-GO/internal/util"
)

//go:embed templates/*.html
var tplFS embed.FS

var tpls = template.Must(template.ParseFS(tplFS, "templates/*.html"))

var (
	videoExts = set("mp4", "mkv", "webm", "avi", "mov", "flv", "m4v", "3gp", "ts", "m2ts", "wmv", "ogv")
	audioExts = set("mp3", "aac", "wav", "flac", "ogg", "m4a", "opus", "wma")
)

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

type pageData struct {
	FileName, FileNameRaw, FileURL, WatchURL, MoviURL, MoviCDN, MoviSRI string
	DLURL, FileSize, FileUniqueID, FileExt, MimeType, MediaType         string
	IsVideo, IsAudio                                                    bool
}

type nodeData struct {
	ID     int
	Active int64
	Pct    int64
}

type homeData struct {
	Uptime        string
	TotalClients  int
	MultiClient   bool
	ActiveStreams int64
	Clients       []nodeData
}

// buildPage prepares template data for the dl / watch pages.
func (s *Server) buildPage(fi *media.FileInfo, id int, hash string) (tmpl string, data pageData) {
	raw := fi.Name
	if raw == "" {
		raw = "file_" + hash
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(raw), "."))
	mt := fi.Mime
	if mt == "" {
		mt = media.GuessType(raw)
	}
	tag := strings.ToLower(strings.TrimSpace(strings.SplitN(mt, "/", 2)[0]))
	isVideo := tag == "video" || videoExts[ext]
	isAudio := tag == "audio" || audioExts[ext]
	mtype := "file"
	if isVideo {
		mtype = "video"
	} else if isAudio {
		mtype = "audio"
	}

	q := url.PathEscape(raw)
	mk := func(prefix string) string {
		return s.cfg.URL + prefix + itoa(id) + "/" + q + "?hash=" + hash
	}
	data = pageData{
		FileName:     strings.ReplaceAll(raw, "_", " "),
		FileNameRaw:  raw,
		FileURL:      mk(""),
		DLURL:        mk(""),
		WatchURL:     mk("watch/"),
		MoviURL:      mk("movi/"),
		MoviCDN:      s.cfg.MoviSrc,
		MoviSRI:      s.cfg.MoviSRI,
		FileSize:     util.HumanBytes(fi.Size),
		FileUniqueID: media.Hash(s.cfg.HashSecret, fi.MediaID) + itoa(id),
		FileExt:      "FILE",
		MimeType:     mt,
		MediaType:    mtype,
		IsVideo:      isVideo,
		IsAudio:      isAudio,
	}
	if ext != "" {
		data.FileExt = strings.ToUpper(ext)
	}
	return "dl.html", data
}
