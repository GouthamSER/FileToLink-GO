// Package worker is the MTProto streaming engine: one Worker per bot token,
// a Pool that load-balances between them, and chunked parallel file fetching.
package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/GouthamSER/FileToLink-GO/internal/media"
)

// ChunkSize is the Telegram upload.getFile part size (1 MiB, must divide 1 MiB).
const ChunkSize = 1024 * 1024

const (
	cacheTTL     = 30 * time.Minute
	fetchTimeout = 20 * time.Second
	fetchRetries = 8
)

// Errors surfaced to the HTTP layer.
var (
	ErrNotFound = errors.New("file not found")
)

// Tuning holds the streaming knobs.
type Tuning struct {
	Concurrency  int // chunks in flight per stream
	Prefetch     int // chunks buffered per stream
	ClientFetchs int // max simultaneous getFile calls per worker
}

// Worker wraps one logged-in bot client.
type Worker struct {
	ID     int
	Client *telegram.Client
	API    *tg.Client
	HomeDC int

	tune Tuning
	load atomic.Int64

	gateMu    sync.Mutex // worker-wide FLOOD_WAIT gate
	gateUntil time.Time
	sem       chan struct{}

	chanMu    sync.RWMutex
	logCh     *tg.InputChannel
	logChanID int64

	cacheMu sync.Mutex
	cache   map[int]*media.FileInfo
}

// New creates a Worker. Call Init once the client is authorized.
func New(id int, c *telegram.Client, t Tuning) *Worker {
	return &Worker{
		ID: id, Client: c, API: tg.NewClient(c), tune: t,
		sem:   make(chan struct{}, t.ClientFetchs),
		cache: map[int]*media.FileInfo{},
	}
}

// Init resolves the log channel (access hash is per account) and the home DC.
func (w *Worker) Init(ctx context.Context, logChannelID int64) error {
	w.HomeDC = w.Client.Config().ThisDC
	slog.Info("worker ready", "id", w.ID, "home_dc", w.HomeDC)
	ch, err := ResolveChannel(ctx, w.API, logChannelID)
	if err != nil {
		return fmt.Errorf("resolve log channel: %w", err)
	}
	w.chanMu.Lock()
	w.logCh, w.logChanID = ch, logChannelID
	w.chanMu.Unlock()
	go w.cleaner(ctx)
	return nil
}

// ResolveChannel fetches a channel with a zero access hash (allowed for bots that are
// members) and returns a usable InputChannel carrying the real hash.
func ResolveChannel(ctx context.Context, api *tg.Client, channelID int64) (*tg.InputChannel, error) {
	res, err := api.ChannelsGetChannels(ctx, []tg.InputChannelClass{&tg.InputChannel{ChannelID: channelID}})
	if err != nil {
		return nil, err
	}
	for _, c := range res.GetChats() {
		if ch, ok := c.(*tg.Channel); ok && ch.ID == channelID {
			return &tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, nil
		}
	}
	return nil, errors.New("channel not found - is the bot a member/admin?")
}

// LogChannel returns the resolved log channel.
func (w *Worker) LogChannel() *tg.InputChannel {
	w.chanMu.RLock()
	defer w.chanMu.RUnlock()
	return w.logCh
}

// Load is the number of active streams on this worker.
func (w *Worker) Load() int64 { return w.load.Load() }

func (w *Worker) cleaner(ctx context.Context) {
	t := time.NewTicker(cacheTTL)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.cacheMu.Lock()
			for id, fi := range w.cache {
				if time.Since(fi.Fetched) > cacheTTL {
					delete(w.cache, id)
				}
			}
			w.cacheMu.Unlock()
		}
	}
}

// Forget drops a cached message (after revoke).
func (w *Worker) Forget(msgID int) {
	w.cacheMu.Lock()
	delete(w.cache, msgID)
	w.cacheMu.Unlock()
}

// FileInfo returns (cached) file info for a log-channel message.
func (w *Worker) FileInfo(ctx context.Context, msgID int) (*media.FileInfo, error) {
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock() // serialises first-time lookups of the same message
	if fi, ok := w.cache[msgID]; ok && time.Since(fi.Fetched) < cacheTTL {
		return fi, nil
	}
	fi, err := w.fetchInfo(ctx, msgID)
	if err != nil {
		return nil, err
	}
	w.cache[msgID] = fi
	return fi, nil
}

func (w *Worker) refresh(ctx context.Context, msgID int) (*media.FileInfo, error) {
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	fi, err := w.fetchInfo(ctx, msgID)
	if err != nil {
		return nil, err
	}
	w.cache[msgID] = fi
	return fi, nil
}

func (w *Worker) fetchInfo(ctx context.Context, msgID int) (*media.FileInfo, error) {
	ch := w.LogChannel()
	if ch == nil {
		return nil, errors.New("worker not initialised")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := w.API.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: ch,
		ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: msgID}},
	})
	if err != nil {
		return nil, err
	}
	mod, ok := res.AsModified()
	if !ok {
		return nil, ErrNotFound
	}
	for _, m := range mod.GetMessages() {
		msg, ok := m.(*tg.Message)
		if !ok || msg.ID != msgID {
			continue
		}
		fi, err := media.FromMessage(msg)
		if err != nil {
			return nil, ErrNotFound
		}
		if fi.Size <= 0 && !fi.Photo {
			return nil, ErrNotFound
		}
		return fi, nil
	}
	return nil, ErrNotFound
}

// api returns the invoker for upload.getFile. Files on another DC answer FILE_MIGRATE_x;
// gotd's client catches that itself, opens (and caches) an authorised connection to the
// target DC and re-sends the request. Using the plain client is the well-trodden path -
// an explicit client.MediaOnly() pool hung forever when dialing media-only DC addresses.
func (w *Worker) api(_ context.Context, _ int) (*tg.Client, error) { return w.API, nil }

// waitGate blocks while a FLOOD_WAIT is active for this bot token.
func (w *Worker) waitGate(ctx context.Context) error {
	for {
		w.gateMu.Lock()
		d := time.Until(w.gateUntil)
		w.gateMu.Unlock()
		if d <= 0 {
			return nil
		}
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// setGate pauses EVERY fetch on this worker. Telegram's flood limit is per bot token, so
// letting each in-flight request retry on its own only piles more requests onto the limit.
func (w *Worker) setGate(d time.Duration) {
	until := time.Now().Add(d)
	w.gateMu.Lock()
	if until.After(w.gateUntil) {
		w.gateUntil = until
	}
	w.gateMu.Unlock()
}

type chunk struct {
	data []byte
	err  error
}

// Stream writes bytes [from, until] (inclusive) of the file to dst. Chunks are fetched
// in parallel but delivered strictly in order. The caller owns load accounting.
//
// begin (optional) runs once, right before the first byte is written, i.e. after the
// first chunk was fetched OK. The HTTP layer sends headers there, so fetch failures
// still become a proper error response instead of a hung tab.
func (w *Worker) Stream(ctx context.Context, fi *media.FileInfo, from, until int64, dst io.Writer, flush func(), begin func() error) error {
	began := false
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	first := from / ChunkSize
	last := until / ChunkSize
	firstCut := int(from - first*ChunkSize)
	lastCut := int(until%ChunkSize) + 1

	cur := fi
	var curMu sync.RWMutex
	getInfo := func() *media.FileInfo { curMu.RLock(); defer curMu.RUnlock(); return cur }
	setInfo := func(n *media.FileInfo) { curMu.Lock(); cur = n; curMu.Unlock() }

	pending := make(chan chan chunk, w.tune.Concurrency+w.tune.Prefetch)
	streamSem := make(chan struct{}, w.tune.Concurrency)

	go func() {
		defer close(pending)
		for idx := first; idx <= last; idx++ {
			ch := make(chan chunk, 1)
			select {
			case pending <- ch:
			case <-ctx.Done():
				return
			}
			select {
			case streamSem <- struct{}{}:
			case <-ctx.Done():
				ch <- chunk{err: ctx.Err()}
				return
			}
			go func(off int64) {
				defer func() { <-streamSem }()
				data, err := w.fetch(ctx, getInfo, setInfo, off)
				ch <- chunk{data: data, err: err}
			}(idx * ChunkSize)
		}
	}()

	for idx := first; idx <= last; idx++ {
		ch, ok := <-pending
		if !ok {
			return ctx.Err()
		}
		var c chunk
		select {
		case c = <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		if c.err != nil {
			return c.err
		}
		data := c.data
		if idx == first {
			if firstCut > len(data) {
				return io.ErrUnexpectedEOF
			}
			data = data[firstCut:]
			if idx == last {
				n := lastCut - firstCut
				if n < len(data) {
					data = data[:n]
				}
			}
		} else if idx == last && lastCut < len(data) {
			data = data[:lastCut]
		}
		if len(data) == 0 {
			return io.ErrUnexpectedEOF
		}
		if !began {
			began = true
			if begin != nil {
				if err := begin(); err != nil {
					return err
				}
			}
		}
		if _, err := dst.Write(data); err != nil {
			return err
		}
		if flush != nil {
			flush()
		}
	}
	return nil
}

func (w *Worker) fetch(ctx context.Context, getInfo func() *media.FileInfo, setInfo func(*media.FileInfo), offset int64) ([]byte, error) {
	var lastErr error
	floods := 0
	refreshed := false
	delay := time.Second
	for attempt := 0; attempt < fetchRetries; {
		fi := getInfo()
		t0 := time.Now()
		data, err := w.fetchOnce(ctx, fi, offset)
		if err == nil {
			if offset == 0 {
				slog.Info("first chunk ok", "worker", w.ID, "msg", fi.MsgID, "dc", fi.DCID, "ms", time.Since(t0).Milliseconds())
			}
			return data, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// FLOOD_WAIT is rate limiting, not a failure: pause the whole worker, retry for free.
		if d, ok := tgerr.AsFloodWait(err); ok {
			if floods++; floods > 60 {
				return nil, err
			}
			slog.Debug("flood wait", "worker", w.ID, "wait", d)
			w.setGate(d + 200*time.Millisecond)
			continue
		}
		slog.Warn("chunk fetch failed", "worker", w.ID, "msg", fi.MsgID, "dc", fi.DCID, "home_dc", w.HomeDC,
			"offset", offset, "attempt", attempt+1, "ms", time.Since(t0).Milliseconds(), "err", err)
		attempt++
		if !refreshed && tgerr.Is(err, "FILE_REFERENCE_EXPIRED", "FILE_REFERENCE_INVALID") {
			refreshed = true
			if n, rerr := w.refresh(ctx, fi.MsgID); rerr == nil {
				setInfo(n)
				continue
			}
		}
		if tgerr.Is(err, "LOCATION_INVALID", "OFFSET_INVALID", "FILE_ID_INVALID") {
			return nil, err
		}
		select { // transient: back off and retry
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		delay = min(delay*2, 10*time.Second)
	}
	return nil, lastErr
}

// fetchOnce returns ONE complete chunk. Telegram may answer a getFile with fewer bytes
// than asked; passing that on would silently truncate/corrupt the download, so we top up
// until the chunk is full (same guard as the Python version). Only at EOF is it short.
func (w *Worker) fetchOnce(ctx context.Context, fi *media.FileInfo, offset int64) ([]byte, error) {
	expected := ChunkSize
	if fi.Size > 0 {
		if rem := fi.Size - offset; rem < int64(expected) {
			expected = int(rem)
		}
	}
	if expected <= 0 {
		return nil, io.ErrUnexpectedEOF
	}
	buf := make([]byte, 0, expected)
	for len(buf) < expected {
		pos := offset + int64(len(buf))
		// keep every request inside one 1 MiB-aligned block (Telegram requirement)
		limit := ChunkSize - int(pos%ChunkSize)
		part, err := w.getPart(ctx, fi, pos, limit)
		if err != nil {
			return nil, err
		}
		if len(part) == 0 {
			return nil, fmt.Errorf("empty getFile reply at offset %d (have %d/%d)", pos, len(buf), expected)
		}
		buf = append(buf, part...)
	}
	return buf[:expected], nil
}

func (w *Worker) getPart(ctx context.Context, fi *media.FileInfo, offset int64, limit int) ([]byte, error) {
	if err := w.waitGate(ctx); err != nil {
		return nil, err
	}
	select {
	case w.sem <- struct{}{}:
		defer func() { <-w.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	api, err := w.api(ctx, fi.DCID)
	if err != nil {
		return nil, err
	}
	rctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	res, err := api.UploadGetFile(rctx, &tg.UploadGetFileRequest{
		Location: fi.Loc,
		Offset:   offset,
		Limit:    limit,
	})
	if err != nil {
		return nil, err
	}
	f, ok := res.(*tg.UploadFile)
	if !ok {
		return nil, errors.New("unexpected CDN redirect")
	}
	return f.Bytes, nil
}

// ───────────────────────── pool ─────────────────────────

// Pool load-balances streams between workers.
type Pool struct {
	mu      sync.RWMutex
	workers map[int]*Worker
}

// NewPool creates an empty pool.
func NewPool() *Pool { return &Pool{workers: map[int]*Worker{}} }

// Add registers a ready worker.
func (p *Pool) Add(w *Worker) { p.mu.Lock(); p.workers[w.ID] = w; p.mu.Unlock() }

// Remove unregisters a worker.
func (p *Pool) Remove(id int) { p.mu.Lock(); delete(p.workers, id); p.mu.Unlock() }

// Len is the number of ready workers.
func (p *Pool) Len() int { p.mu.RLock(); defer p.mu.RUnlock(); return len(p.workers) }

// Acquire atomically picks the least-busy worker and reserves a slot on it.
// Call the returned release func when the stream ends.
func (p *Pool) Acquire() (*Worker, func(), bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var best *Worker
	for _, w := range p.workers {
		if best == nil || w.Load() < best.Load() || (w.Load() == best.Load() && w.ID < best.ID) {
			best = w
		}
	}
	if best == nil {
		return nil, nil, false
	}
	best.load.Add(1)
	return best, func() { best.load.Add(-1) }, true
}

// Forget drops a message from every worker's metadata cache (used on revoke).
func (p *Pool) Forget(msgID int) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, w := range p.workers {
		w.Forget(msgID)
	}
}

// Loads returns id -> active streams.
func (p *Pool) Loads() map[int]int64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[int]int64, len(p.workers))
	for id, w := range p.workers {
		out[id] = w.Load()
	}
	return out
}

// Active is the total number of live streams.
func (p *Pool) Active() int64 {
	var n int64
	for _, v := range p.Loads() {
		n += v
	}
	return n
}
