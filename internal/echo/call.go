package echo

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/sdp"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/ua"
)

const (
	preconditionTimeout = 30 * time.Second

	idleTimeout = 20 * time.Second
)

type call struct {
	a     *AS
	in    *ua.Request
	media *session

	precondition bool

	mu       sync.Mutex
	answered bool
	since    time.Time
	over     bool
	timer    transaction.Timer
	idle     transaction.Timer
	sess     *ua.Session
}

// RFC 3261 section 13.3.1
// RFC 3312 section 6
func (a *AS) onInvite(ctx context.Context, r *ua.Request) ua.Handler {
	req := r.Message()

	body, ok := r.Offer()
	if !ok {
		_ = r.Reject(488)
		return ua.Handler{}
	}

	offer, err := sdp.Parse(body)
	if err != nil {
		_ = r.Reject(400)
		return ua.Handler{}
	}

	pool := a.pool(offerAddr(offer))
	if pool == nil {
		_ = r.Reject(488)
		return ua.Handler{}
	}

	precondition := (req.Header.HasOptionTag("Supported", sip.OptionTagPrecondition) ||
		req.Header.HasOptionTag("Require", sip.OptionTagPrecondition)) && offerQoS(offer)

	reliable := req.Header.HasOptionTag("Supported", sip.OptionTag100rel) ||
		req.Header.HasOptionTag("Require", sip.OptionTag100rel)

	if precondition && !reliable {
		if req.Header.HasOptionTag("Require", sip.OptionTagPrecondition) {
			_ = r.Reject(421, sip.Field{Name: "Require", Value: sip.OptionTag100rel})
			return ua.Handler{}
		}

		precondition = false
	}

	c := &call{a: a, in: r, precondition: precondition, sess: r.Session()}
	c.media = newSession(pool.addr, pool, a.clock.Now)
	c.media.qos = precondition

	if !a.track(c) {
		_ = r.Reject(503)
		return ua.Handler{}
	}

	answer, err := c.media.negotiate(offer)
	if err != nil {
		c.release()

		_ = r.Reject(rejection(err))

		return ua.Handler{}
	}

	a.log.DebugContext(ctx, "echo call", slog.String("call_id", req.Header.CallID()), slog.Bool("precondition", precondition))

	h := ua.Handler{Request: c.request, Ended: c.ended}

	if !precondition || c.media.met() {
		c.answer(c.reply(200, answer))
		return h
	}

	rp := c.reply(183, answer)
	rp.Reliable = true

	if err := r.Progress(rp); err != nil {
		c.release()

		_ = r.Reject(500)

		return ua.Handler{}
	}

	c.mu.Lock()
	c.timer = a.clock.AfterFunc(preconditionTimeout, c.unmet)
	c.mu.Unlock()

	return h
}

func offerAddr(offer *sdp.Session) netip.Addr {
	for i := range offer.Media {
		if e, err := offer.RTPEndpoint(i); err == nil && e.Addr.IsValid() {
			return e.Addr
		}
	}

	return netip.Addr{}
}

func rejection(err error) int {
	if errors.Is(err, ErrNoPorts) {
		return 503
	}

	return 488
}

func (c *call) reply(code int, answer *sdp.Session) ua.Reply {
	rp := ua.Reply{Code: code, Bodies: []sip.BodyPart{ua.SDP(answer.Bytes())}}

	if c.precondition {
		rp.Header = sip.Header{{Name: "Require", Value: sip.OptionTagPrecondition}}
	}

	return rp
}

// RFC 3312 section 6
func (c *call) answer(rp ua.Reply) {
	c.mu.Lock()

	if c.answered || c.over {
		c.mu.Unlock()
		return
	}

	c.answered, c.since = true, c.a.clock.Now()

	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}

	c.mu.Unlock()

	c.media.activate()

	if err := c.in.Respond(rp); err != nil {
		c.a.log.Warn("answer the echo call", slog.Any("error", err))
		return
	}

	c.watch()
}

// RFC 3312 section 8
func (c *call) unmet() {
	c.mu.Lock()

	if c.answered || c.over {
		c.mu.Unlock()
		return
	}

	c.timer = nil
	c.mu.Unlock()

	rp := ua.Reply{Code: 580}
	if body := c.media.failure(); body != nil {
		rp.Bodies = []sip.BodyPart{ua.SDP(body)}
	}

	_ = c.in.Respond(rp)
}

// RFC 3264 section 8
// RFC 3311 section 5.2
func (c *call) request(_ context.Context, _ *ua.Session, r *ua.Request) {
	if r.Refresh() {
		_ = r.AnswerUnchanged(ua.Change{})
		return
	}

	body, ok := r.Offer()
	if !ok {
		_ = r.RespondDefault()
		return
	}

	offer, err := sdp.Parse(body)
	if err != nil {
		_ = r.Reject(400)
		return
	}

	answer, err := c.media.negotiate(offer)
	if err != nil {
		_ = r.Reject(rejection(err))
		return
	}

	if err := r.Respond(c.reply(200, answer)); err != nil {
		return
	}

	c.mu.Lock()
	pending := !c.answered
	c.mu.Unlock()

	if pending && c.media.met() {
		c.answer(ua.Reply{Code: 200})
	}
}

func (c *call) watch() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.over {
		return
	}

	now := c.a.clock.Now()
	last := c.media.lastHeard()

	if last.Before(c.since) {
		last = c.since
	}

	if !c.media.twoWay() {
		last = now
		c.since = now
	}

	if wait := last.Add(idleTimeout).Sub(now); wait > 0 {
		c.idle = c.a.clock.AfterFunc(wait, c.watch)
		return
	}

	c.idle = nil

	go c.hangUp(context.Background())
}

// RFC 3261 section 15.1.1
func (c *call) hangUp(ctx context.Context) {
	c.mu.Lock()
	answered := c.answered
	c.mu.Unlock()

	if !answered {
		_ = c.in.Reject(480)
		return
	}

	if err := c.sess.Bye(ctx, ua.Change{}, nil); err != nil {
		c.release()
	}
}

func (c *call) ended(context.Context, *ua.Session, ua.End) {
	c.release()
}

func (c *call) release() {
	c.mu.Lock()

	if c.over {
		c.mu.Unlock()
		return
	}

	c.over = true

	for _, t := range []transaction.Timer{c.timer, c.idle} {
		if t != nil {
			t.Stop()
		}
	}

	c.mu.Unlock()

	c.media.close()
	c.a.untrack(c)
}
