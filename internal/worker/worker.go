// Package worker is the MTProto streaming engine: one Worker per bot token,
// a Pool that load-balances between them, and chunked parallel file fetching.
package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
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

// startPart is the piece size for the first MiB of a response. A player seeking (VLC) gets
// data after 256 KiB instead of 1 MiB, and nothing before that piece is downloaded.
const startPart = 256 * 1024

// unit is one piece of the file to fetch; off is a multiple of size.
type unit struct {
	off  int64
	size int
}

func plan(from, until int64) func(yield func(unit) bool) {
	return func(yield func(unit) bool) {
		block := from - from%ChunkSize + ChunkSize
		for o := from - from%startPart; o < block && o <= until; o += startPart {
			if !yield(unit{o, startPart}) {
				return
			}
		}
		for o := block; o <= until; o += ChunkSize {
			if !yield(unit{o, ChunkSize}) {
				return
			}
		}
	}
}

const (
	cacheTTL     = 30 * time.Minute
	fetchTimeout = 12 * time.Second
	coldTimeout  = 75 * time.Second
	headerDelay  = 1500 * time.Millisecond
	slowChunk    = 5 * time.Second  // a download waiting this long for data is logged
	rpcTimeout   = 60 * time.Second // hard limit of one getFile inside gotd
	ownSlots     = 2                // chunks every stream may buffer outside the shared budget
	slowPenalty  = 20 * time.Second // a bot that timed out is avoided this long
	deadAfter    = 6                // consecutive timeouts before a DC pool is rebuilt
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
	DCConns      int // TCP connections per bot to each foreign DC
	BufferChunks int // global budget of 1 MiB chunks buffered/in flight over ALL streams (memory cap)
}

// Worker wraps one logged-in bot client.
type Worker struct {
	ID     int
	Client *telegram.Client
	API    *tg.Client
	HomeDC int

	tune     Tuning
	load     atomic.Int64
	inflight atomic.Int64 // getFile chunks currently being fetched through this worker

	baseCtx context.Context
	dcMu    sync.Mutex
	dcs     map[int]*dcConn // dedicated multi-connection pools to other DCs

	gateMu    sync.Mutex // worker-wide FLOOD_WAIT gate
	gateUntil time.Time
	sem       chan struct{} // home DC: getFile calls somebody is waiting for
	raw       chan struct{} // home DC: all running calls, including abandoned ones

	chanMu    sync.RWMutex
	logCh     *tg.InputChannel
	logChanID int64

	slowUntil atomic.Int64 // unix nanos; see penalize

	cacheMu sync.Mutex // guards cache and lookups; never held across network calls
	cache   map[int]*media.FileInfo
	lookups map[int]*lookup
}

// lookup is one in-progress metadata fetch shared by all callers of the same message.
type lookup struct {
	done chan struct{}
	fi   *media.FileInfo
	err  error
}

// New creates a Worker. Call Init once the client is authorized.
func New(id int, c *telegram.Client, t Tuning) *Worker {
	return &Worker{
		ID: id, Client: c, API: tg.NewClient(c), tune: t,
		sem:   make(chan struct{}, t.ClientFetchs),
		raw:   make(chan struct{}, 2*t.ClientFetchs),
		cache: map[int]*media.FileInfo{}, lookups: map[int]*lookup{},
		dcs: map[int]*dcConn{},
	}
}

// dcConn is a worker's own connection pool to a foreign DC. gotd's built-in path keeps
// ONE connection per foreign DC behind a global lock, so every parallel chunk queued on it
// ("acquire connection: context deadline exceeded"). Here we build a real pool once
// (auth export/import included) in the background and share it between all chunks.
//
// Pool connections are exclusive: one getFile at a time per connection. So the number of
// connections IS the worker's concurrency towards that DC, and sem enforces it (requests
// queue on sem instead of timing out inside gotd's "acquire connection").
type dcConn struct {
	ready chan struct{}
	api   *tg.Client
	sem   chan struct{} // calls somebody is waiting for
	raw   chan struct{} // all running calls; its size is the number of pool connections
	err   error
	inv   telegram.CloseInvoker
	fails atomic.Int32 // consecutive timeouts
}

func (w *Worker) penalize()  { w.slowUntil.Store(time.Now().Add(slowPenalty).UnixNano()) }
func (w *Worker) slow() bool { return time.Now().UnixNano() < w.slowUntil.Load() }

// dropDC discards a pool that only times out, so the next request builds a fresh one.
func (w *Worker) dropDC(dc int, e *dcConn) {
	w.dcMu.Lock()
	same := w.dcs[dc] == e
	if same {
		delete(w.dcs, dc)
	}
	w.dcMu.Unlock()
	if same && e.inv != nil {
		slog.Warn("dc pool unresponsive, rebuilding", "worker", w.ID, "dc", dc)
		go func() { _ = e.inv.Close() }()
	}
}

// openSem limits how many DC pools are being set up at once (each needs an auth
// export/import plus RSA/DH key exchanges: heavy on a small CPU, and Telegram rate-limits it).
var openSem = make(chan struct{}, 2)

func (w *Worker) isWarm(dc int) bool {
	if dc == 0 || dc == w.HomeDC {
		return true
	}
	w.dcMu.Lock()
	e := w.dcs[dc]
	w.dcMu.Unlock()
	if e == nil {
		return false
	}
	select {
	case <-e.ready:
		return e.err == nil
	default:
		return false
	}
}

func (w *Worker) markWarm(int) {}

func (w *Worker) gated() bool {
	w.gateMu.Lock()
	defer w.gateMu.Unlock()
	return time.Now().Before(w.gateUntil)
}

// Init resolves the log channel (access hash is per account) and the home DC.
func (w *Worker) Init(ctx context.Context, logChannelID int64) error {
	w.HomeDC = w.Client.Config().ThisDC
	w.baseCtx = ctx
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
	delete(w.lookups, msgID) // a lookup already running must not re-cache it
	w.cacheMu.Unlock()
}

// FileInfo returns (cached) file info for a log-channel message.
func (w *Worker) FileInfo(ctx context.Context, msgID int) (*media.FileInfo, error) {
	return w.lookupInfo(ctx, msgID, false)
}

func (w *Worker) refresh(ctx context.Context, msgID int) (*media.FileInfo, error) {
	return w.lookupInfo(ctx, msgID, true)
}

// lookupInfo serves from cache or joins the single in-flight fetch for msgID. Only callers
// of the same message wait for each other, and each can give up through its own ctx.
func (w *Worker) lookupInfo(ctx context.Context, msgID int, force bool) (*media.FileInfo, error) {
	w.cacheMu.Lock()
	if fi, ok := w.cache[msgID]; ok && !force && time.Since(fi.Fetched) < cacheTTL {
		w.cacheMu.Unlock()
		return fi, nil
	}
	l := w.lookups[msgID]
	if l == nil {
		l = &lookup{done: make(chan struct{})}
		w.lookups[msgID] = l
		base := w.baseCtx
		if base == nil {
			base = context.Background()
		}
		go func() {
			l.fi, l.err = w.fetchInfo(base, msgID)
			w.cacheMu.Lock()
			if w.lookups[msgID] == l {
				delete(w.lookups, msgID)
				if l.err == nil {
					w.cache[msgID] = l.fi
				}
			}
			w.cacheMu.Unlock()
			close(l.done)
		}()
	}
	w.cacheMu.Unlock()
	select {
	case <-l.done:
		return l.fi, l.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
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

// dcFor returns the (shared, lazily created) pool entry for a foreign DC, waiting until it
// is ready or ctx ends. Setup runs in the background so a cancelled HTTP request cannot
// kill it; failures are retried and the entry is dropped so the next call starts over.
func (w *Worker) dcFor(ctx context.Context, dc int) (*dcConn, error) {
	w.dcMu.Lock()
	e := w.dcs[dc]
	if e == nil {
		n := max(w.tune.DCConns, 1)
		e = &dcConn{ready: make(chan struct{}), sem: make(chan struct{}, n), raw: make(chan struct{}, 2*n)}
		w.dcs[dc] = e
		go w.openDC(dc, e)
	}
	w.dcMu.Unlock()
	select {
	case <-e.ready:
		return e, e.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// opening reports whether a pool for dc is currently being set up on this worker.
func (w *Worker) opening(dc int) bool {
	w.dcMu.Lock()
	e := w.dcs[dc]
	w.dcMu.Unlock()
	if e == nil {
		return false
	}
	select {
	case <-e.ready:
		return false
	default:
		return true
	}
}

// capacity is how many getFile calls this worker can run at once towards dc.
func (w *Worker) capacity(dc int) int {
	if dc == 0 || dc == w.HomeDC {
		return max(w.tune.ClientFetchs, 1)
	}
	return max(w.tune.DCConns, 1)
}

func (w *Worker) openDC(dc int, e *dcConn) {
	base := w.baseCtx
	if base == nil {
		base = context.Background()
	}
	t0 := time.Now()
	var err error
	for try := 1; try <= 3; try++ {
		select {
		case openSem <- struct{}{}:
		case <-base.Done():
			err = base.Err()
		}
		if err != nil && base.Err() != nil {
			break
		}
		ctx, cancel := context.WithTimeout(base, 90*time.Second)
		var inv telegram.CloseInvoker
		inv, err = w.Client.DC(ctx, dc, int64(cap(e.raw)))
		if err == nil {
			// Pool connections are created on demand; open them all now, in parallel,
			// so the key exchanges don't happen in the middle of a download.
			var wg sync.WaitGroup
			c := tg.NewClient(inv)
			for i := 1; i < cap(e.sem); i++ {
				wg.Add(1)
				go func() { defer wg.Done(); _, _ = c.HelpGetNearestDC(ctx) }()
			}
			wg.Wait()
			e.api, e.inv = c, inv
		}
		cancel()
		<-openSem
		if err == nil {
			slog.Info("dc pool ready", "worker", w.ID, "dc", dc, "conns", cap(e.sem), "ms", time.Since(t0).Milliseconds())
			break
		}
		slog.Warn("dc pool failed", "worker", w.ID, "dc", dc, "try", try, "err", firstLine(err))
		if base.Err() != nil {
			break
		}
		time.Sleep(time.Duration(try) * 2 * time.Second)
	}
	if err != nil {
		e.err = err
		w.dcMu.Lock()
		delete(w.dcs, dc) // next request starts over
		w.dcMu.Unlock()
	}
	close(e.ready)
}

// waitGate blocks while a FLOOD_WAIT is active for this bot token.
// errGated is returned instead of waiting when this bot is rate-limited for a while: the
// caller re-picks another bot right away, so one FLOOD_WAIT can't stall a whole stream.
var errGated = errors.New("worker rate-limited (flood wait)")

const gateMaxWait = time.Second

func (w *Worker) gateRemaining() time.Duration {
	w.gateMu.Lock()
	defer w.gateMu.Unlock()
	return time.Until(w.gateUntil)
}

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
// in parallel, each on the best available worker of the pool (not just the one that owns
// the HTTP request), and delivered strictly in order. primary is the worker that
// reserved this stream; it is the fallback whenever no other worker is usable.
//
// begin (optional) runs once, right before the first byte is written, i.e. after the
// first chunk was fetched OK. The HTTP layer sends headers there, so fetch failures
// still become a proper error response instead of a hung tab.
func (p *Pool) Stream(ctx context.Context, primary *Worker, fi *media.FileInfo, from, until int64, dst io.Writer, flush func(), begin func() error) error {
	began := false
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cur := fi
	var curMu sync.RWMutex
	getInfo := func() *media.FileInfo { curMu.RLock(); defer curMu.RUnlock(); return cur }
	setInfo := func(n *media.FileInfo) { curMu.Lock(); cur = n; curMu.Unlock() }

	// Bring the other bots' DC connections up in the background (one at a time) so
	// later chunks can be spread over them without paying the slow auth export/import.
	if fi.DCID != 0 && p.Len() > 1 {
		p.warmUp(fi.DCID, fi.MsgID)
	}

	conc := primary.tune.Concurrency
	if n := p.Len(); n > 1 { // more bots = more useful parallelism
		conc = max(min(conc*2, conc+n), min(3*n, 24))
	}
	budget := p.bufSlots(primary.tune.BufferChunks)
	// A single stream may not hog the whole budget: at least ~4 streams can run at full depth.
	depth := max(min(conc+primary.tune.Prefetch, cap(budget)/4), 2)
	conc = min(conc, depth)
	pending := make(chan chan chunk, depth)
	streamSem := make(chan struct{}, conc)

	// Memory budget accounting. Every stream owns ownSlots chunks, so it always moves even
	// when other (slow or paused) clients hold the whole shared budget. Anything beyond
	// that comes from the shared budget. Slots return once a chunk was written out.
	own := make(chan struct{}, ownSlots)
	var held int // shared tokens held by this stream
	var heldMu sync.Mutex
	closed := false
	shared := func() {
		heldMu.Lock()
		defer heldMu.Unlock()
		if closed {
			<-budget
			return
		}
		held++
	}
	take := func() {
		select {
		case own <- struct{}{}:
			return
		default:
		}
		select {
		case own <- struct{}{}:
		case budget <- struct{}{}:
			shared()
		case <-ctx.Done():
		}
	}
	give := func() {
		heldMu.Lock()
		defer heldMu.Unlock()
		if held > 0 {
			held--
			<-budget
			return
		}
		select {
		case <-own:
		default:
		}
	}
	defer func() {
		cancel()
		heldMu.Lock()
		closed = true
		for ; held > 0; held-- {
			<-budget
		}
		heldMu.Unlock()
	}()

	go func() {
		defer close(pending)
		for u := range plan(from, until) {
			ch := make(chan chunk, 1)
			select {
			case pending <- ch:
			case <-ctx.Done():
				return
			}
			take()
			select {
			case streamSem <- struct{}{}:
			case <-ctx.Done():
				ch <- chunk{err: ctx.Err()}
				return
			}
			go func() {
				defer func() { <-streamSem }()
				data, err := p.fetch(ctx, primary, getInfo, setInfo, u)
				ch <- chunk{data: data, err: err}
			}()
		}
	}()

	for u := range plan(from, until) {
		ch, ok := <-pending
		if !ok {
			return ctx.Err()
		}
		var c chunk
		var late <-chan time.Time
		if !began && begin != nil {
			// First chunk slow (cold DC connection)? Send headers anyway after a moment so the
			// browser starts the download instead of spinning on a blank tab.
			t := time.NewTimer(headerDelay)
			defer t.Stop()
			late = t.C
		}
		asked := time.Now()
	wait:
		select {
		case c = <-ch:
		case <-late:
			late = nil
			began = true
			if err := begin(); err != nil {
				return err
			}
			goto wait
		case <-ctx.Done():
			return ctx.Err()
		}
		if c.err != nil {
			return c.err
		}
		if d := time.Since(asked); d > slowChunk {
			slog.Warn("slow chunk", "msg", fi.MsgID, "offset", u.off, "waited_ms", d.Milliseconds())
		}
		data := c.data
		lo := max(from-u.off, 0)
		hi := min(until-u.off+1, int64(len(data)))
		if lo >= hi {
			return io.ErrUnexpectedEOF
		}
		data = data[lo:hi]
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
		give()
	}
	return nil
}

// pick chooses the worker for one chunk. Workers whose DC pool is ready win, least loaded
// (relative to their connection count) first. If none is ready yet, use one that is already
// opening its pool - never start another pool per request, that stampede is what choked the
// CPU. Only when nothing is ready or opening does primary start the first one.
// exclude is a worker that just failed; gated (FLOOD_WAIT) workers are penalised.
func (p *Pool) pick(primary *Worker, dc int, exclude *Worker) *Worker {
	p.mu.RLock()
	defer p.mu.RUnlock()
	score := func(w *Worker) int64 {
		sc := w.inflight.Load() * 100 / int64(w.capacity(dc))
		if w.gated() {
			sc += 100000
		}
		if w == exclude {
			sc += 50000
		}
		if w.slow() {
			sc += 20000
		}
		return sc
	}
	var best *Worker
	var bestScore int64
	for _, w := range p.workers {
		if !w.isWarm(dc) {
			continue
		}
		if sc := score(w); best == nil || sc < bestScore {
			best, bestScore = w, sc
		}
	}
	if best != nil {
		return best
	}
	for _, w := range p.workers {
		if !w.opening(dc) {
			continue
		}
		if sc := score(w); best == nil || sc < bestScore {
			best, bestScore = w, sc
		}
	}
	if best != nil {
		return best
	}
	return primary
}

// WarmUp opens the DC connections of every bot ahead of the first download.
func (p *Pool) WarmUp(dc, msgID int) {
	if dc != 0 {
		p.warmUp(dc, msgID)
	}
}

// warmUp opens the DC connection on every cold worker, sequentially, in the background.
func (p *Pool) warmUp(dc, msgID int) {
	p.warmMu.Lock()
	if p.warming[dc] {
		p.warmMu.Unlock()
		return
	}
	var cold []*Worker
	p.mu.RLock()
	for _, w := range p.workers {
		if !w.isWarm(dc) {
			cold = append(cold, w)
		}
	}
	p.mu.RUnlock()
	if len(cold) == 0 {
		p.warmMu.Unlock()
		return
	}
	p.warming[dc] = true
	p.warmMu.Unlock()

	go func() {
		defer func() { p.warmMu.Lock(); delete(p.warming, dc); p.warmMu.Unlock() }()
		queue := make(chan *Worker, len(cold))
		for _, w := range cold {
			queue <- w
		}
		close(queue)
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ { // openSem caps real parallelism too
			wg.Add(1)
			go func() {
				defer wg.Done()
				for w := range queue {
					ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
					t0 := time.Now()
					_, err := w.dcFor(ctx, dc)
					cancel()
					if err != nil {
						slog.Warn("warm-up failed", "worker", w.ID, "dc", dc, "ms", time.Since(t0).Milliseconds(), "err", firstLine(err))
						continue
					}
					slog.Info("warm-up ok", "worker", w.ID, "dc", dc, "ms", time.Since(t0).Milliseconds())
				}
			}()
		}
		wg.Wait()
	}()
}

func isConnDead(err error) bool {
	return (strings.Contains(err.Error(), "engine was closed") ||
		strings.Contains(err.Error(), "connection dead") ||
		strings.Contains(err.Error(), "engine forcibly closed"))
}

func firstLine(err error) string {
	s := err.Error()
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}

// hedgeAfter: a chunk still pending after this long is requested a second time on another
// ready bot; the first answer wins. Without it one stuck bot (slow route, queued behind a
// flood wait) freezes the in-order stream while later chunks pile up - the "stuck, then
// suddenly fast" effect.
const hedgeAfter = 4 * time.Second

func (p *Pool) attempt(ctx context.Context, wk *Worker, fi *media.FileInfo, u unit) ([]byte, *Worker, error) {
	type result struct {
		data []byte
		err  error
		wk   *Worker
	}
	actx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the loser
	out := make(chan result, 2)
	run := func(w *Worker, f *media.FileInfo) {
		w.inflight.Add(1)
		d, err := w.fetchOnce(actx, f, u)
		w.inflight.Add(-1)
		out <- result{d, err, w}
	}
	go run(wk, fi)
	running := 1
	var first *result
	timer := time.NewTimer(hedgeAfter)
	defer timer.Stop()
	for {
		select {
		case r := <-out:
			running--
			if r.err == nil {
				return r.data, r.wk, nil
			}
			if first == nil {
				first = &r
			}
			if running == 0 {
				return nil, first.wk, first.err
			}
		case <-timer.C:
			alt := p.pickOther(fi.DCID, wk)
			if alt == nil {
				continue
			}
			running++
			// lookup runs aside: it must never delay the first bot's answer
			go func() {
				afi := fi
				if alt != wk {
					var err error
					if afi, err = alt.FileInfo(actx, fi.MsgID); err != nil {
						out <- result{nil, err, alt}
						return
					}
				}
				slog.Debug("hedging slow chunk", "offset", u.off, "slow", wk.ID, "alt", alt.ID)
				run(alt, afi)
			}()
		case <-ctx.Done():
			return nil, wk, ctx.Err()
		}
	}
}

// pickOther returns a ready, healthy bot with a free slot, preferring any bot over "not".
// With no other choice "not" itself is returned (the retry uses another pool connection).
func (p *Pool) pickOther(dc int, not *Worker) *Worker {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var best *Worker
	var bestLoad int64
	for _, w := range p.workers {
		if !w.isWarm(dc) || w.gated() || (w != not && w.slow()) {
			continue
		}
		l := w.inflight.Load()
		if l >= int64(w.capacity(dc)) {
			continue
		}
		if best == nil || (best == not && w != not) || (w != not && l < bestLoad) {
			best, bestLoad = w, l
		}
	}
	return best
}

func (p *Pool) fetch(ctx context.Context, primary *Worker, getInfo func() *media.FileInfo, setInfo func(*media.FileInfo), u unit) ([]byte, error) {
	offset := u.off
	var lastErr error
	floods, dead := 0, 0
	attempt := 0
	delay := time.Second
	var floodStart time.Time
	var bad *Worker
	refreshed := map[*Worker]bool{}
	for attempt < fetchRetries {
		base := getInfo()
		wk := p.pick(primary, base.DCID, bad)
		fi := base
		if wk != primary { // each bot needs its own file reference / access hash
			wfi, err := wk.FileInfo(ctx, base.MsgID)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if !errors.Is(err, ErrNotFound) {
					wk.penalize() // can't read the message: don't pick it again for a while
				}
				bad, wk = wk, primary
			} else {
				fi = wfi
			}
		}
		t0 := time.Now()
		data, used, err := p.attempt(ctx, wk, fi, u)
		if used != nil {
			wk = used // errors and logs belong to the bot that actually answered
		}
		if err == nil {
			if offset == 0 {
				slog.Info("first chunk ok", "worker", wk.ID, "msg", fi.MsgID, "dc", fi.DCID, "ms", time.Since(t0).Milliseconds())
			}
			return data, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// This bot is gated for a while: move on to another one immediately.
		if errors.Is(err, errGated) {
			if floodStart.IsZero() {
				floodStart = time.Now()
			}
			if time.Since(floodStart) > 3*time.Minute {
				return nil, err
			}
			bad = wk
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		// FLOOD_WAIT is rate limiting, not a failure: pause that worker, retry elsewhere.
		if d, ok := tgerr.AsFloodWait(err); ok {
			if floods++; floods > 60 {
				return nil, err
			}
			slog.Debug("flood wait", "worker", wk.ID, "wait", d)
			wk.setGate(d + 200*time.Millisecond)
			bad = wk
			continue
		}
		// A pooled connection died under us (reconnect in progress): not the chunk's fault.
		// Retry right away, elsewhere if possible, without burning an attempt.
		if isConnDead(err) && dead < 40 {
			dead++
			slog.Debug("connection died, retrying", "worker", wk.ID, "offset", offset, "err", firstLine(err))
			bad = wk
			select {
			case <-time.After(300 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		slog.Warn("chunk fetch failed", "worker", wk.ID, "msg", fi.MsgID, "dc", fi.DCID, "home_dc", wk.HomeDC,
			"offset", offset, "attempt", attempt+1, "ms", time.Since(t0).Milliseconds(), "err", firstLine(err))
		attempt++
		bad = wk
		if errors.Is(err, context.DeadlineExceeded) {
			wk.penalize()
		}
		if tgerr.Is(err, "LOCATION_INVALID", "OFFSET_INVALID", "FILE_ID_INVALID") {
			return nil, err
		}
		if !refreshed[wk] && tgerr.Is(err, "FILE_REFERENCE_EXPIRED", "FILE_REFERENCE_INVALID") {
			refreshed[wk] = true
			if n, rerr := wk.refresh(ctx, fi.MsgID); rerr == nil {
				if wk == primary {
					setInfo(n)
				}
				continue
			}
		}
		select { // transient: back off and retry (on another worker when possible)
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
func (w *Worker) fetchOnce(ctx context.Context, fi *media.FileInfo, u unit) ([]byte, error) {
	offset, expected := u.off, u.size
	if fi.Size > 0 {
		if rem := fi.Size - offset; rem < int64(expected) {
			expected = int(rem)
		}
	}
	if expected <= 0 {
		return nil, io.ErrUnexpectedEOF
	}
	var buf []byte
	for len(buf) < expected {
		pos := offset + int64(len(buf))
		// keep every request inside one 1 MiB-aligned block (Telegram requirement)
		limit := ChunkSize - int(pos%ChunkSize)
		if buf == nil {
			limit = u.size
		}
		part, err := w.getPart(ctx, fi, pos, limit)
		if err != nil {
			return nil, err
		}
		if len(part) == 0 {
			return nil, fmt.Errorf("empty getFile reply at offset %d (have %d/%d)", pos, len(buf), expected)
		}
		if buf == nil {
			if len(part) >= expected {
				w.markWarm(fi.DCID)
				return part[:expected], nil
			}
			buf = make([]byte, 0, expected)
		}
		buf = append(buf, part...)
	}
	w.markWarm(fi.DCID)
	return buf[:expected], nil
}

func (w *Worker) getPart(ctx context.Context, fi *media.FileInfo, offset int64, limit int) ([]byte, error) {
	if w.gateRemaining() > gateMaxWait {
		return nil, errGated
	}
	if err := w.waitGate(ctx); err != nil {
		return nil, err
	}
	api, sem, raw := w.API, w.sem, w.raw
	var pool *dcConn
	if fi.DCID != 0 && fi.DCID != w.HomeDC {
		timeout := fetchTimeout
		if !w.isWarm(fi.DCID) {
			timeout = coldTimeout // first use of a DC: auth export/import is slow on small hosts
		}
		sctx, scancel := context.WithTimeout(ctx, timeout)
		e, err := w.dcFor(sctx, fi.DCID)
		scancel()
		if err != nil {
			return nil, err
		}
		api, sem, raw, pool = e.api, e.sem, e.raw, e
	}
	select { // one getFile per pool connection; wait here, not inside gotd
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Giving up on a call (seek, cancel) frees its sem slot at once, so the next request
	// starts on a spare connection; raw stays held until the call really ends.
	release := sync.OnceFunc(func() { <-sem })
	defer release()
	select {
	case raw <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	// The RPC is deliberately NOT tied to ctx: gotd's pool loses a connection slot for good
	// if a request is cancelled while its connection is still being (re)created. We stop
	// waiting on our side; the call finishes in the background and then frees its slot.
	type reply struct {
		res tg.UploadFileClass
		err error
	}
	out := make(chan reply, 1)
	base := context.WithoutCancel(ctx)
	go func() {
		defer func() { <-raw }()
		rctx, cancel := context.WithTimeout(base, rpcTimeout)
		defer cancel()
		res, err := api.UploadGetFile(rctx, &tg.UploadGetFileRequest{
			Location: fi.Loc,
			Offset:   offset,
			Limit:    limit,
		})
		out <- reply{res, err}
	}()
	t := time.NewTimer(fetchTimeout)
	defer t.Stop()
	select {
	case r := <-out:
		if r.err != nil {
			return nil, r.err
		}
		if pool != nil {
			pool.fails.Store(0)
		}
		f, ok := r.res.(*tg.UploadFile)
		if !ok {
			return nil, errors.New("unexpected CDN redirect")
		}
		return f.Bytes, nil
	case <-t.C:
		if pool != nil && pool.fails.Add(1) >= deadAfter {
			w.dropDC(fi.DCID, pool)
		}
		return nil, fmt.Errorf("getFile: %w", context.DeadlineExceeded)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ───────────────────────── pool ─────────────────────────

// Pool load-balances streams between workers.
type Pool struct {
	mu      sync.RWMutex
	workers map[int]*Worker

	warmMu  sync.Mutex
	warming map[int]bool

	bufOnce sync.Once
	buf     chan struct{} // memory budget: one token per buffered 1 MiB chunk
}

// bufSlots returns the shared chunk budget (created on first use from the tuning).
func (p *Pool) bufSlots(n int) chan struct{} {
	p.bufOnce.Do(func() { p.buf = make(chan struct{}, max(n, 8)) })
	return p.buf
}

// NewPool creates an empty pool.
func NewPool() *Pool { return &Pool{workers: map[int]*Worker{}, warming: map[int]bool{}} }

// Add registers a ready worker.
func (p *Pool) Add(w *Worker) { p.mu.Lock(); p.workers[w.ID] = w; p.mu.Unlock() }

// Remove unregisters a worker.
func (p *Pool) Remove(id int) { p.mu.Lock(); delete(p.workers, id); p.mu.Unlock() }

// Len is the number of ready workers.
func (p *Pool) Len() int { p.mu.RLock(); defer p.mu.RUnlock(); return len(p.workers) }

// Acquire atomically picks the least-busy worker and reserves a slot on it.
// Call the returned release func when the stream ends.
func (p *Pool) Acquire() (*Worker, func(), bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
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
