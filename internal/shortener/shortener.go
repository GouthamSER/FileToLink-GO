// Package shortener shortens links via is.gd or a Shortzy-style "/api" shortener site.
package shortener

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Shortener converts long links.
type Shortener struct {
	ISGD      bool
	Shortlink bool
	BaseSite  string
	APIKey    string
	hc        *http.Client
}

// New builds a Shortener.
func New(isgd, shortlink bool, baseSite, apiKey string) *Shortener {
	return &Shortener{ISGD: isgd, Shortlink: shortlink, BaseSite: baseSite, APIKey: apiKey,
		hc: &http.Client{Timeout: 10 * time.Second}}
}

// Enabled reports whether any shortener is on.
func (s *Shortener) Enabled() bool { return s.ISGD || s.Shortlink }

// Short returns the shortened link, or the original on any failure.
func (s *Shortener) Short(ctx context.Context, link string) string {
	switch {
	case s.ISGD:
		body, err := s.get(ctx, "https://is.gd/create.php?format=simple&url="+url.QueryEscape(link))
		if err != nil {
			slog.Warn("is.gd shortlink error", "err", err)
			return link
		}
		if t := strings.TrimSpace(string(body)); strings.HasPrefix(t, "http") {
			return t
		}
	case s.Shortlink && s.BaseSite != "" && s.APIKey != "":
		base := strings.TrimRight(s.BaseSite, "/")
		if !strings.Contains(base, "://") {
			base = "https://" + base
		}
		body, err := s.get(ctx, base+"/api?api="+url.QueryEscape(s.APIKey)+"&url="+url.QueryEscape(link))
		if err != nil {
			slog.Error("shortlink conversion failed", "err", err)
			return link
		}
		var r struct {
			Status       string `json:"status"`
			ShortenedURL string `json:"shortenedUrl"`
		}
		if json.Unmarshal(body, &r) == nil && r.ShortenedURL != "" {
			return r.ShortenedURL
		}
	}
	return link
}

func (s *Shortener) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
