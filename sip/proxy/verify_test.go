package proxy_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/siptest"
)

const foreignHop = "<sip:evil@198.51.100.7;lr>"

type replacements struct {
	mu    sync.Mutex
	names []string
}

func (r *replacements) add(_ context.Context, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.names = append(r.names, name)
}

func (r *replacements) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.names)
}

func newUntrustedScene(t *testing.T, seen *replacements) *scene {
	t.Helper()

	return newScene(t, sip.UDP, routerConfig{
		track: true,
		opts:  proxy.Options{RecordRoute: recordRoute, Untrusted: true, OnReplaced: seen.add},
	})
}

func (s *scene) untrustedInvite() (*sip.Request, *sip.Request, sip.Flow) {
	s.t.Helper()

	invite := s.request("INVITE")
	invite.Header.Add("Record-Route", "<sip:upstream@"+s.caller.Addr().String()+";lr>")
	s.send(invite)
	wantResponse(s.t, s.caller, 100)

	fwd, f := s.forwarded()

	return invite, fwd, f
}

func calleeAnswer(fwd *sip.Request, code int, rr []string) *sip.Response {
	res := sip.NewResponse(fwd, code, "")
	_ = res.Header.SetToTag("callee")
	res.Header.Add("Contact", "<sip:bob@192.0.2.20>")

	for _, v := range rr {
		res.Header.Add("Record-Route", v)
	}

	return res
}

func withoutLooseRouting(t *testing.T, v string) string {
	t.Helper()

	u, err := sip.ParseURI(strings.Trim(v, "<>"))
	if err != nil {
		t.Fatal(err)
	}

	u.Params.Del("lr")

	return "<" + u.String() + ">"
}

// TS 24.229 clause 5.2.6.4.4
// RFC 3261 section 12.1.1
func TestUntrustedRecordRouteReplacedBeforeTheDialogStoresIt(t *testing.T) {
	for _, code := range []int{180, 200} {
		seen := &replacements{}
		s := newUntrustedScene(t, seen)

		invite, fwd, f := s.untrustedInvite()
		d := s.r.nextDialog()
		sent := fwd.Header.Values("Record-Route")

		s.callee.Send(f.Transport, f.Remote, calleeAnswer(fwd, code, append([]string{foreignHop, withoutLooseRouting(t, sent[0])}, sent[1:]...)))

		res := wantResponse(t, s.caller, code)
		if got := res.Header.Values("Record-Route"); !slices.Equal(got, sent) {
			t.Errorf("%d Record-Route = %q, want the forwarded request's %q", code, got, sent)
		}

		bye := siptest.NewRequest("BYE", "sip:bob@192.0.2.20", sip.UDP, s.caller.Addr())
		bye.Header.Set("From", invite.Header.Get("From"))
		bye.Header.Set("To", res.Header.Get("To"))
		bye.Header.Set("Call-ID", invite.Header.CallID())

		if route, ok := d.RouteSet(bye); !ok || len(route) != 0 {
			t.Errorf("%d: dialog route toward the callee = %v, want none beyond the proxy", code, route)
		}

		if got := seen.list(); !slices.Equal(got, []string{"Record-Route"}) {
			t.Errorf("%d: replaced %q, want Record-Route", code, got)
		}
	}
}

// TS 24.229 clause 5.2.6.4.4
func TestUntrustedRecordRouteKeepsHopsBelowTheProxy(t *testing.T) {
	seen := &replacements{}
	s := newUntrustedScene(t, seen)

	_, fwd, f := s.untrustedInvite()
	want := append([]string{"<sip:edge@192.0.2.50;lr>"}, fwd.Header.Values("Record-Route")...)

	s.callee.Send(f.Transport, f.Remote, calleeAnswer(fwd, 200, want))

	if got := wantResponse(t, s.caller, 200).Header.Values("Record-Route"); !slices.Equal(got, want) {
		t.Errorf("Record-Route = %q, want the callee's %q", got, want)
	}

	if got := seen.list(); len(got) != 0 {
		t.Errorf("replaced %q, want nothing", got)
	}
}

// TS 24.229 clause 5.2.6.4.4
func TestUntrustedViaReplaced(t *testing.T) {
	for _, code := range []int{200, 486} {
		seen := &replacements{}
		s := newUntrustedScene(t, seen)

		invite, fwd, f := s.untrustedInvite()

		res := calleeAnswer(fwd, code, fwd.Header.Values("Record-Route"))
		res.Header.Add("Via", "SIP/2.0/UDP 198.51.100.7:5060;branch=z9hG4bKforged")
		s.callee.Send(f.Transport, f.Remote, res)

		got := wantResponse(t, s.caller, code)
		if g, w := got.Header.Elements("Via"), invite.Header.Elements("Via"); len(g) != len(w) || strings.Contains(strings.Join(g, ","), "198.51.100.7") {
			t.Errorf("%d Via = %q, want the caller's %q", code, g, w)
		}

		if names := seen.list(); !slices.Equal(names, []string{"Via"}) {
			t.Errorf("%d: replaced %q, want Via", code, names)
		}
	}
}

func TestTrustedResponseKeepsItsRecordRoute(t *testing.T) {
	s := newScene(t, sip.UDP, routerConfig{opts: proxy.Options{RecordRoute: recordRoute}})

	s.send(s.request("INVITE"))
	wantResponse(t, s.caller, 100)

	fwd, f := s.forwarded()
	s.callee.Send(f.Transport, f.Remote, calleeAnswer(fwd, 200, []string{foreignHop}))

	if got := wantResponse(t, s.caller, 200).Header.Values("Record-Route"); !slices.Equal(got, []string{foreignHop}) {
		t.Errorf("Record-Route = %q, want the callee's", got)
	}
}

// RFC 3261 section 16.7
func TestRetransmitted2xxRelayedAsProcessed(t *testing.T) {
	s := newScene(t, sip.UDP, routerConfig{opts: proxy.Options{RecordRoute: recordRoute, OnReply: func(_ context.Context, r proxy.Reply) proxy.Verdict {
		if r.Response != nil {
			r.Response.Header.Del("X-Secret")
			r.Response.Header.Set("X-Relayed", "yes")
		}

		return proxy.Relay
	}}})

	s.send(s.request("INVITE"))
	wantResponse(t, s.caller, 100)

	fwd, f := s.forwarded()

	ok := calleeAnswer(fwd, 200, fwd.Header.Values("Record-Route"))
	s.callee.Send(f.Transport, f.Remote, ok)

	first := wantResponse(t, s.caller, 200)

	again := ok.Clone()
	again.Header.Add("X-Secret", "leaked")
	again.Header.Set("Record-Route", foreignHop)
	s.callee.Send(f.Transport, f.Remote, again)

	second := wantResponse(t, s.caller, 200)

	for _, name := range []string{"X-Secret", "X-Relayed", "Record-Route"} {
		if g, w := second.Header.Values(name), first.Header.Values(name); !slices.Equal(g, w) {
			t.Errorf("retransmitted %s = %q, want the relayed 200's %q", name, g, w)
		}
	}
}
