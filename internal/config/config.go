// Package config loads all runtime settings from environment variables
// (same variable names as the original Python FileToLink bot).
package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Admin is either a numeric Telegram user id or a @username.
type Admin struct {
	ID       int64
	Username string // lower-case, no leading @
}

// Config holds every setting.
type Config struct {
	Session  string
	APIID    int
	APIHash  string
	BotToken string

	Port        int
	AutoRestart bool
	OnHeroku    bool
	URL         string // always ends with exactly one "/"

	PingInterval time.Duration

	LogChannel  int64 // raw env value, e.g. -1001234567890
	FsubChannel int64
	Admins      []Admin

	DatabaseURI  string
	DatabaseName string

	ISGD         bool
	Shortlink    bool
	ShortlinkURL string
	ShortlinkAPI string

	MoviSrc string
	MoviSRI string

	// Extra bot tokens (MULTI_TOKEN1..N) used as stream workers.
	MultiTokens []string

	// HashSecret signs the ?hash= part of every link.
	HashSecret string

	// Streaming tunables.
	StreamConcurrency int
	StreamPrefetch    int
	ClientMaxFetches  int
	DCConns           int
	BufferMB          int
	MemLimitMB        int
	MaxActiveStreams  int
	MaxStreamsPerIP   int
}

var idPattern = regexp.MustCompile(`^\d+$`)

// env reads a variable and tolerates `docker --env-file` quirks: that format keeps
// inline "# comments" and surrounding quotes as part of the value.
func env(k string) string {
	v := os.Getenv(k)
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	}
	return v
}

func getenv(k, def string) string {
	if v := env(k); v != "" {
		return v
	}
	return def
}

func getBool(k string, def bool) bool {
	v := strings.ToLower(env(k))
	if v == "" {
		return def
	}
	return v == "true" || v == "1" || v == "yes"
}

func getInt(k string, def int) int {
	v, err := strconv.Atoi(env(k))
	if err != nil || v < 1 {
		return def
	}
	return v
}

// Load reads .env (if present) then the process environment.
func Load() (*Config, error) {
	_ = godotenv.Load()

	c := &Config{
		Session:      getenv("SESSION", "FileToLinkGO"),
		APIHash:      env("API_HASH"),
		BotToken:     env("BOT_TOKEN"),
		Port:         getInt("PORT", 8080),
		AutoRestart:  getBool("AUTO_RESTART", false),
		DatabaseURI:  env("DATABASE_URI"),
		DatabaseName: getenv("DATABASE_NAME", "FileToLink"),
		ISGD:         getBool("ISGD", false),
		Shortlink:    getBool("SHORTLINK", false),
		ShortlinkURL: env("SHORTLINK_URL"),
		ShortlinkAPI: env("SHORTLINK_API"),
		MoviSrc:      getenv("MOVI_SRC", "https://cdn.jsdelivr.net/npm/movi-player@0.4.1/dist/element.js"),
		PingInterval: time.Duration(getInt("PING_INTERVAL", 600)) * time.Second,

		StreamConcurrency: getInt("STREAM_CONCURRENCY", 8),
		StreamPrefetch:    getInt("STREAM_PREFETCH", 3),
		ClientMaxFetches:  getInt("CLIENT_MAX_FETCHES", 12),
		DCConns:           getInt("DC_CONNS", 3),
		BufferMB:          getInt("BUFFER_MB", 96),
		MemLimitMB:        getInt("MEM_LIMIT_MB", 494),
		MaxActiveStreams:  getInt("MAX_ACTIVE_STREAMS", 24),
		MaxStreamsPerIP:   getInt("MAX_STREAMS_PER_IP", 16),
	}
	// MOVI_SRI: unset -> pinned default; set to "" -> integrity check disabled.
	if _, ok := os.LookupEnv("MOVI_SRI"); ok {
		c.MoviSRI = env("MOVI_SRI")
	} else {
		c.MoviSRI = "sha384-MiadXwbnxmwu8zgutuLZHSnaqFF26QjXlnmi3y5MvCedBkHThmEs5+F+ZeRx9m+y"
	}

	c.APIID, _ = strconv.Atoi(env("API_ID"))
	if c.APIID == 0 || c.APIHash == "" || c.BotToken == "" {
		return nil, fmt.Errorf("missing required env vars: API_ID, API_HASH, BOT_TOKEN must all be set")
	}

	_, c.OnHeroku = os.LookupEnv("DYNO")

	// Auto-fix URL: strip any sub-path, force exactly one trailing slash.
	if u := strings.TrimSpace(env("URL")); u != "" {
		if !strings.Contains(u, "://") {
			u = "https://" + u
		}
		if p, err := url.Parse(u); err == nil && p.Host != "" {
			c.URL = p.Scheme + "://" + p.Host + "/"
		}
	}

	c.LogChannel, _ = strconv.ParseInt(strings.TrimSpace(env("LOG_CHANNEL")), 10, 64)
	if c.LogChannel == 0 {
		return nil, fmt.Errorf("missing required env var: LOG_CHANNEL must be set")
	}
	c.FsubChannel, _ = strconv.ParseInt(strings.TrimSpace(getenv("FSUB_CHANNEL", "0")), 10, 64)

	for _, a := range strings.Fields(env("ADMINS")) {
		if idPattern.MatchString(a) {
			id, _ := strconv.ParseInt(a, 10, 64)
			c.Admins = append(c.Admins, Admin{ID: id})
		} else {
			c.Admins = append(c.Admins, Admin{Username: strings.ToLower(strings.TrimPrefix(a, "@"))})
		}
	}

	// MULTI_TOKEN1, MULTI_TOKEN2 ... (sorted by name like the Python version).
	var keys []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "MULTI_TOKEN") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if t := strings.TrimSpace(env(k)); t != "" {
			c.MultiTokens = append(c.MultiTokens, t)
		}
	}

	// Links are signed with this secret; defaults to API_HASH (stable across restarts).
	c.HashSecret = getenv("HASH_SECRET", c.APIHash)
	return c, nil
}

// IsAdmin reports whether the user is an admin (by id or @username).
func (c *Config) IsAdmin(id int64, username string) bool {
	username = strings.ToLower(strings.TrimPrefix(username, "@"))
	for _, a := range c.Admins {
		if a.ID != 0 && a.ID == id {
			return true
		}
		if a.Username != "" && username != "" && a.Username == username {
			return true
		}
	}
	return false
}

// AdminIDs returns numeric admin ids only.
func (c *Config) AdminIDs() []int64 {
	var out []int64
	for _, a := range c.Admins {
		if a.ID != 0 {
			out = append(out, a.ID)
		}
	}
	return out
}

// ChannelID converts a Bot-API style id (-100xxxxxxxxxx) to the raw MTProto channel id.
func ChannelID(v int64) int64 {
	const base = 1000000000000
	switch {
	case v < -base:
		return -v - base
	case v < 0:
		return -v
	default:
		return v
	}
}
