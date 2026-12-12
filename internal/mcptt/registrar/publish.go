package registrar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/mcptt/identity"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/pocsettings"
	"github.com/ellanetworks/ims/sip/ua"
)

const registrationPending = 5 * time.Second

// RFC 3261 section 20.1
const accepted = pocsettings.ContentType + ", " + mcpttinfo.ContentType + ", multipart/mixed"

// TS 24.379 clause 7.3.3
// TS 24.379 clause 7.3.4
// TS 24.379 clause 7.3.5
// RFC 3903 section 6
func (g *Registrar) HandleSettings(ctx context.Context, r *ua.Request, ids []sip.URI) {
	req := r.Message()
	snap := g.cfg.Source.Current()
	now := g.cfg.Clock.Now()

	if settings.Key(req.URI) != settings.Key(snap.ParticipatingPSI()) {
		g.reply(r, snap, &refusal{code: 404})
		return
	}

	if len(ids) == 0 {
		g.reply(r, snap, &refusal{code: 403})
		return
	}

	secs, err := req.Header.Expires()

	switch {
	case !req.Header.Has("Expires"):
		secs = math.MaxUint32
	case err != nil:
		g.reply(r, snap, &refusal{code: 400})
		return
	}

	etag, _, err := req.Header.SIPIfMatch()
	if err != nil {
		g.reply(r, snap, &refusal{code: 400})
		return
	}

	p, f := params(req)
	if f != nil {
		g.reply(r, snap, f)
		return
	}

	mode, found, f := answerMode(req)
	if f != nil {
		g.reply(r, snap, f)
		return
	}

	if etag != "" && !g.matches(ids, etag, now) {
		g.reply(r, snap, &refusal{code: 412})
		return
	}

	if secs == 0 {
		g.signOff(ctx, r, snap, ids, p, etag, now)
		return
	}

	if len(req.Body) > 0 && !found {
		g.reply(r, snap, &refusal{code: 415}, sip.Field{Name: "Accept", Value: accepted})
		return
	}

	st := Settings{AnswerMode: mode, ETag: newETag(), Expires: now.Add(time.Duration(secs) * time.Second)}
	ok := sip.Header{{Name: "SIP-ETag", Value: st.ETag}, {Name: "Expires", Value: strconv.FormatUint(uint64(secs), 10)}}

	switch {
	case p != nil && p.AccessToken != nil:
		g.authoriseBy(ctx, r, snap, ids, p, etag, st, ok, now)
	case p != nil && p.RequestURI != nil:
		g.settingsOnly(ctx, r, snap, ids, p, etag, st, ok, now)
	case p == nil && etag != "":
		g.modify(ctx, r, snap, ids, etag, found, st, ok, now)
	default:
		g.reply(r, snap, &refusal{code: 400})
	}
}

// TS 24.379 clause 7.3.3
func (g *Registrar) authoriseBy(ctx context.Context, r *ua.Request, snap *settings.Snapshot, ids []sip.URI, p *mcpttinfo.Params,
	etag string, st Settings, ok sip.Header, now time.Time,
) {
	token := TokenOf(r.Message())

	g.mu.Lock()
	src, ambiguous := g.registration(ids, token, now)

	var impus []sip.URI
	if src != nil {
		impus = slices.Clone(src.IMPUs)
	}

	g.mu.Unlock()

	switch {
	case ambiguous:
		g.ambiguous(ctx, r, snap, ids)
		return
	case src == nil:
		g.unregistered(ctx, r, snap, ids)
		return
	}

	a, f := g.authoriseParams(ctx, snap, p, impus)
	if f != nil {
		g.reply(r, snap, f)
		return
	}

	var ch change

	g.mu.Lock()

	if g.bindings[src.key] != src {
		src, ambiguous = g.registration(ids, token, now)
	}

	switch {
	case ambiguous:
		g.mu.Unlock()
		g.ambiguous(ctx, r, snap, ids)

		return
	case src == nil || !sameIMPUs(src.IMPUs, impus):
		g.mu.Unlock()
		g.unregistered(ctx, r, snap, ids)

		return
	case etag != "" && g.published(ids, etag, now) == nil:
		g.mu.Unlock()
		g.reply(r, snap, &refusal{code: 412})

		return
	}

	b := src.registration()
	b.key, b.user = bindingKey{src.key.impu, a.client}, settings.Key(a.user.ID())
	b.MCPTTID, b.ClientID, b.Since, b.Settings = a.user.ID(), a.client, now, st

	if src.unauthorised() {
		g.unbind(src, &ch, "")
	}

	g.bind(b, &ch)
	bodies := g.devices(b.user)
	ch.implicit = a

	g.mu.Unlock()

	_ = r.Respond(ua.Reply{Code: 200, Header: ok, Bodies: bodies})

	g.authorised(ctx, a, b.IMPU)
	g.apply(ctx, g.cfg.StrandOf(b.key.impu), now, &ch)
}

func sameIMPUs(a, b []sip.URI) bool {
	keys := func(us []sip.URI) map[string]bool {
		out := map[string]bool{}
		for _, u := range us {
			out[settings.Key(u)] = true
		}

		return out
	}

	return maps.Equal(keys(a), keys(b))
}

// RFC 3261 section 20.33
// RFC 3261 section 21.5.1
func (g *Registrar) unregistered(ctx context.Context, r *ua.Request, snap *settings.Snapshot, ids []sip.URI) {
	g.cfg.Logger.InfoContext(ctx, "MCPTT service authorisation before the registration", slog.Any("impus", ids))
	g.reply(r, snap, &refusal{code: 500}, sip.Field{Name: "Retry-After", Value: strconv.Itoa(int(registrationPending / time.Second))})
}

// TS 24.229 clause 5.7.1.3B
// TS 24.379 clause 7.3.3
// RFC 3261 section 21.4.4
func (g *Registrar) ambiguous(ctx context.Context, r *ua.Request, snap *settings.Snapshot, ids []sip.URI) {
	g.cfg.Logger.InfoContext(ctx, "MCPTT service authorisation without a registration token for one of several registrations",
		slog.Any("impus", ids))
	g.reply(r, snap, failed)
}

// TS 24.379 clause 7.3.4
func (g *Registrar) settingsOnly(ctx context.Context, r *ua.Request, snap *settings.Snapshot, ids []sip.URI, p *mcpttinfo.Params,
	etag string, st Settings, ok sip.Header, now time.Time,
) {
	v, ok1 := p.RequestURI.URI()
	client, ok2 := p.ClientID.Text()
	client = strings.TrimSpace(client)

	id, err := sip.ParseURI(v)
	if !ok1 || !ok2 || client == "" || err != nil {
		g.reply(r, snap, &refusal{code: 400})
		return
	}

	g.mu.Lock()

	b := g.clients[client]
	if b == nil || b.user != settings.Key(id) || !now.Before(b.Expires) || !b.serves(ids, g.watches[b.key.impu]) {
		g.mu.Unlock()
		g.reply(r, snap, &refusal{code: 404, warning: identity.WarnUserUnknown})

		return
	}

	if etag != "" && g.published(ids, etag, now) != b {
		g.mu.Unlock()
		g.reply(r, snap, &refusal{code: 412})

		return
	}

	b.Settings = st
	g.dirty[b.storeKey()] = true

	g.mu.Unlock()

	_ = r.Respond(ua.Reply{Code: 200, Header: ok})

	g.persist(ctx)
}

// RFC 3903 section 4.3
// RFC 3903 section 4.4
func (g *Registrar) modify(ctx context.Context, r *ua.Request, snap *settings.Snapshot, ids []sip.URI, etag string, replace bool,
	st Settings, ok sip.Header, now time.Time,
) {
	g.mu.Lock()

	b := g.published(ids, etag, now)
	if b == nil {
		g.mu.Unlock()
		g.reply(r, snap, &refusal{code: 412})

		return
	}

	if replace {
		b.Settings.AnswerMode = st.AnswerMode
	}

	b.Settings.ETag, b.Settings.Expires = st.ETag, st.Expires
	g.dirty[b.storeKey()] = true

	g.mu.Unlock()

	_ = r.Respond(ua.Reply{Code: 200, Header: ok})

	g.persist(ctx)
}

// TS 24.379 clause 7.3.5
func (g *Registrar) signOff(ctx context.Context, r *ua.Request, snap *settings.Snapshot, ids []sip.URI, p *mcpttinfo.Params, etag string,
	now time.Time,
) {
	var client string
	if p != nil {
		client, _ = p.ClientID.Text()
		client = strings.TrimSpace(client)
	}

	chs := map[string]*change{}

	g.mu.Lock()

	var published *binding

	if etag != "" {
		if published = g.published(ids, etag, now); published == nil {
			g.mu.Unlock()
			g.reply(r, snap, &refusal{code: 412})

			return
		}
	}

	for _, b := range g.bindings {
		switch {
		case b.unauthorised() || !b.serves(ids, g.watches[b.key.impu]):
		case published != nil && b != published:
		case published == nil && client != "" && b.key.client != client:
		default:
			ch := chs[b.key.impu]
			if ch == nil {
				ch = &change{}
				chs[b.key.impu] = ch
			}

			g.unbind(b, ch, causeSignedOff)
			g.keep(b, ch)
		}
	}

	g.mu.Unlock()

	_ = r.Respond(ua.Reply{Code: 200, Header: sip.Header{{Name: "Expires", Value: "0"}}})

	for ik, ch := range chs {
		g.apply(ctx, g.cfg.StrandOf(ik), now, ch)
	}
}

// TS 24.379 clause 7.3.3
// TS 24.229 clause 5.7.1.3B
func (g *Registrar) registration(ids []sip.URI, token string, now time.Time) (*binding, bool) {
	var (
		best  *binding
		found []*binding
	)

	for _, b := range g.bindings {
		if !now.Before(b.Expires) || !b.serves(ids, g.watches[b.key.impu]) {
			continue
		}

		if token != "" && b.reg.token == token {
			return b, false
		}

		found = append(found, b)

		if best == nil || b.unauthorised() && !best.unauthorised() ||
			b.unauthorised() == best.unauthorised() && b.Expires.After(best.Expires) {
			best = b
		}
	}

	if slices.ContainsFunc(found, func(b *binding) bool { return !b.sameUE(best) }) {
		return nil, true
	}

	return best, false
}

// RFC 3261 section 10.3
// TS 24.229 clause 5.4.1.7
func (b *binding) sameUE(o *binding) bool {
	switch {
	case b == o:
		return true
	case b.direct || o.direct:
		return b.direct && o.direct && slices.ContainsFunc(b.contacts, func(c contact) bool {
			return slices.ContainsFunc(o.contacts, func(d contact) bool { return c.addr.URI.Equivalent(d.addr.URI) })
		})
	case !b.reg.known() && !o.reg.known():
		return true
	}

	return b.reg.same(o.reg)
}

func (g *Registrar) matches(ids []sip.URI, etag string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.published(ids, etag, now) != nil
}

// RFC 3903 section 6
func (g *Registrar) published(ids []sip.URI, etag string, now time.Time) *binding {
	for _, b := range g.clients {
		if b.Settings.ETag == etag && now.Before(b.Settings.Expires) && b.serves(ids, g.watches[b.key.impu]) {
			return b
		}
	}

	return nil
}

// RFC 4354 section 6
func answerMode(req *sip.Request) (pocsettings.AnswerMode, bool, *refusal) {
	part, ok, err := req.Content().Find(pocsettings.ContentType)

	switch {
	case err != nil:
		return "", false, &refusal{code: 400}
	case !ok:
		return "", false, nil
	}

	doc, err := pocsettings.Decode(part.Body)
	if err != nil {
		return "", true, &refusal{code: 400}
	}

	for _, e := range doc.Entities {
		if e.AnswerMode != nil {
			return e.AnswerMode.AnswerMode, true, nil
		}
	}

	return "", true, nil
}

// TS 24.379 clause 4.4.1
func (g *Registrar) reply(r *ua.Request, snap *settings.Snapshot, f *refusal, header ...sip.Field) {
	if f.warning != "" {
		header = append(header, identity.Warning(snap.ServiceConfiguration().Domain, f.warning))
		g.cfg.Logger.InfoContext(r.Context(), "PUBLISH refused", slog.Int("code", f.code), slog.String("warning", f.warning))
	}

	_ = r.Respond(ua.Reply{Code: f.code, Header: header})
}

// RFC 3903 section 6
func newETag() string {
	var b [12]byte

	_, _ = rand.Read(b[:])

	return hex.EncodeToString(b[:])
}
