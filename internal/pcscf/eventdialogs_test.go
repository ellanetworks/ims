package pcscf

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/reginfo"
	"github.com/ellanetworks/ims/sip/siptest"
)

func outsider(t *testing.T) *siptest.Socket {
	t.Helper()

	return siptest.NewSocket(t, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.9"), 0))
}

func ueFacingEntry(t *testing.T, rr []string) string {
	t.Helper()

	for _, e := range rr {
		if strings.Contains(e, ";"+ueFacing) {
			return e
		}
	}

	t.Fatalf("no UE-facing entry in %q", rr)

	return ""
}

func (d *ueDialog) subsequent(u *ue, method, cseq, uri string, routes ...string) *sip.Request {
	r := siptest.NewRequest(method, uri, sip.UDP, u.us.Addr())
	r.Header.Set("From", "<"+testIMPU+">;tag="+d.ueTag)
	r.Header.Set("To", "<"+testIMPU+">;tag="+d.scscfTag)
	r.Header.Set("Call-ID", d.sub.Header.CallID())
	r.Header.Set("CSeq", cseq+" "+method)
	r.Header.Set("Contact", ueContact(u))
	r.Header.Add("Route", strings.Join(routes, ", "))

	return r
}

func (s *ipsecScene) subscribeThroughCore(t *testing.T, u *ue, coreRR, expires string) *ueDialog {
	t.Helper()

	ueSubscribe(t, u, s.ps, nil)

	sub, f := s.scscf.RecvRequest()

	d := &ueDialog{sub: sub, scscfTag: sip.NewTag()}
	from, _ := sub.Header.From()
	d.ueTag = from.Tag()

	res := sip.NewResponse(sub, 200, "")
	_ = res.Header.SetToTag(d.scscfTag)
	res.Header.Add("Contact", "<sip:notifier@"+s.scscf.Addr().String()+">")
	res.Header.Add("Record-Route", coreRR)

	for _, rr := range sub.Header.Values("Record-Route") {
		res.Header.Add("Record-Route", rr)
	}

	res.Header.Add("Expires", expires)
	s.scscf.Send(f.Transport, f.Remote, res)

	ok, _ := u.us.RecvResponse()
	wantStatus(t, ok, 200)

	d.rr = ok.Header.Values("Record-Route")

	return d
}

// TS 24.229 clause 5.2.6.3.5
// TS 24.229 clause 5.2.6.3.9
func TestRequestsOnNoDialogAreForbidden(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)
	d := s.subscribeUE(t, u)
	evil := outsider(t)

	for _, method := range []string{"MESSAGE", "SUBSCRIBE", "REFER", "NOTIFY", "INFO", "INVITE", "BYE"} {
		r := siptest.NewRequest(method, "sip:victim@"+evil.Addr().String(), sip.UDP, u.us.Addr())
		r.Header.Set("From", "<"+testIMPU+">;tag="+sip.NewTag())
		r.Header.Set("To", "<sip:victim@example.org>;tag="+sip.NewTag())
		r.Header.Set("Call-ID", sip.NewTag())
		r.Header.Set("CSeq", "1 "+method)
		r.Header.Set("Contact", ueContact(u))
		r.Header.Add("Route", ueFacingEntry(t, d.rr))
		u.uc.Send(sip.UDP, s.ps, r)

		wantStatus(t, finalResponse(t, u.us), 403)
	}

	ack := d.subsequent(u, "ACK", "1", "sip:victim@"+evil.Addr().String(), ueFacingEntry(t, d.rr))
	ack.Header.Set("To", "<"+testIMPU+">;tag="+sip.NewTag())
	u.uc.Send(sip.UDP, s.ps, ack)

	evil.RecvNone(quiet)
	s.scscf.RecvNone(quiet)
}

// TS 24.229 clause 5.2.6.3.4
// TS 24.229 clause 5.2.6.3.9
func TestSubscriptionRoutesAreTheDialogs(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)

	core := "<sip:mo@" + s.scscf.Addr().String() + ";lr>"
	d := s.subscribeThroughCore(t, u, core, "600000")
	evil := outsider(t)

	routes := slices.Clone(d.rr)
	slices.Reverse(routes)

	m := d.subsequent(u, "MESSAGE", "2", "sip:victim@"+evil.Addr().String(), append(routes, "<sip:"+evil.Addr().String()+";lr>")...)
	u.uc.Send(sip.UDP, s.ps, m)

	got, f := s.scscf.RecvRequest()
	if got.Method != "MESSAGE" || !slices.Equal(uris(got.Header.Routes()), []string{strings.Trim(core, "<>")}) {
		t.Fatalf("S-CSCF got %s with Route %q, want the MESSAGE on the dialog's route", got.StartLine(), got.Header.Values("Route"))
	}

	if want := d.sub.Header.ICID(); got.Header.ICID() != want {
		t.Errorf("icid %q, want the initial request's %q", got.Header.ICID(), want)
	}

	s.scscf.Send(f.Transport, f.Remote, sip.NewResponse(got, 200, ""))
	wantStatus(t, finalResponse(t, u.us), 200)
	evil.RecvNone(quiet)
}

// RFC 3261 section 12.2.1.1
func TestSubscriptionWithoutRoutesGoesToTheRemoteTarget(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)
	d := s.subscribeUE(t, u)
	evil := outsider(t)

	u.uc.Send(sip.UDP, s.ps, d.subsequent(u, "MESSAGE", "2", "sip:victim@"+evil.Addr().String(), ueFacingEntry(t, d.rr),
		"<sip:"+evil.Addr().String()+";lr>"))

	got, _ := s.scscf.RecvRequest()
	if got.Method != "MESSAGE" || got.Header.Has("Route") {
		t.Fatalf("S-CSCF got %s with Route %q, want the MESSAGE at the remote target", got.StartLine(), got.Header.Values("Route"))
	}

	evil.RecvNone(quiet)
}

// RFC 6665 section 4.4.1
func TestSubscriptionEndsWithATerminatedNotify(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)
	d := s.subscribeUE(t, u)

	n := siptest.NewRequest("NOTIFY", strings.Trim(ueContact(u), "<>"), sip.UDP, s.scscf.Addr())
	n.Header.Set("From", "<"+testIMPU+">;tag="+d.scscfTag)
	n.Header.Set("To", "<"+testIMPU+">;tag="+d.ueTag)
	n.Header.Set("Call-ID", d.sub.Header.CallID())
	n.Header.Set("CSeq", "1 NOTIFY")
	n.Header.Add("Route", strings.Join(d.rr, ", "))
	n.Header.Add("Event", "reg")
	n.Header.Add("Subscription-State", "terminated;reason=timeout")
	s.scscf.Send(sip.UDP, s.pcscf, n)

	notify, f := u.us.RecvRequest()
	u.us.Send(sip.UDP, f.Remote, sip.NewResponse(notify, 200, ""))
	wantStatus(t, first(s.scscf.RecvResponse()), 200)

	routes := slices.Clone(d.rr)
	slices.Reverse(routes)

	u.uc.Send(sip.UDP, s.ps, d.subsequent(u, "SUBSCRIBE", "2", "sip:"+s.scscf.Addr().String(), routes...))
	wantStatus(t, finalResponse(t, u.us), 403)
	s.scscf.RecvNone(quiet)
}

// RFC 6665 section 4.1.2.4
// RFC 6665 section 4.4.1
func TestForkedNotifyCreatesADialog(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)
	d := s.subscribeUE(t, u)

	fork := "<sip:fork@" + s.scscf.Addr().String() + ";lr>"
	forkTag := sip.NewTag()

	n := siptest.NewRequest("NOTIFY", strings.Trim(ueContact(u), "<>"), sip.UDP, s.scscf.Addr())
	n.Header.Set("From", "<"+testIMPU+">;tag="+forkTag)
	n.Header.Set("To", "<"+testIMPU+">;tag="+d.ueTag)
	n.Header.Set("Call-ID", d.sub.Header.CallID())
	n.Header.Set("CSeq", "1 NOTIFY")
	n.Header.Set("Contact", "<sip:other@"+s.scscf.Addr().String()+">")
	n.Header.Add("Route", strings.Join(d.rr, ", "))
	n.Header.Add("Record-Route", fork)
	n.Header.Add("Event", "reg")
	n.Header.Add("Subscription-State", "active;expires=600")
	s.scscf.Send(sip.UDP, s.pcscf, n)

	notify, f := u.us.RecvRequest()
	u.us.Send(sip.UDP, f.Remote, sip.NewResponse(notify, 200, ""))
	wantStatus(t, first(s.scscf.RecvResponse()), 200)

	routes := notify.Header.Values("Record-Route")
	forked := &ueDialog{sub: d.sub, ueTag: d.ueTag, scscfTag: forkTag}

	u.uc.Send(sip.UDP, s.ps, forked.subsequent(u, "SUBSCRIBE", "2", "sip:other@"+s.scscf.Addr().String(), routes...))

	got, _ := s.scscf.RecvRequest()
	if got.Method != "SUBSCRIBE" || !slices.Equal(uris(got.Header.Routes()), []string{strings.Trim(fork, "<>")}) {
		t.Fatalf("S-CSCF got %s with Route %q, want the forked dialog's route", got.StartLine(), got.Header.Values("Route"))
	}
}

// TS 24.229 clause 5.2.6.4.3
// TS 24.229 clause 5.2.6.3.9
func TestTerminatingSubscriptionDialog(t *testing.T) {
	s, u := newIPsecRegScene(t)
	token, _ := s.registerOverIPsec(u)
	evil := outsider(t)

	path := "sip:" + token + "@" + s.pcscf.String() + ";lr"
	sub := s.coreRequest(u, "SUBSCRIBE", path, func(r *sip.Request) {
		r.Header.Add("Event", "conference")
		r.Header.Add("Expires", "600")
	})
	s.scscf.Send(sip.UDP, s.pcscf, sub)

	got, f := u.us.RecvRequest()
	if got.Method != "SUBSCRIBE" {
		t.Fatalf("UE got %s, want the SUBSCRIBE", got.StartLine())
	}

	ueTag := sip.NewTag()
	res := sip.NewResponse(got, 200, "")
	_ = res.Header.SetToTag(ueTag)
	res.Header.Add("Contact", ueContact(u))
	res.Header.Add("Expires", "600")

	for _, rr := range got.Header.Values("Record-Route") {
		res.Header.Add("Record-Route", rr)
	}

	u.us.Send(sip.UDP, f.Remote, res)
	wantStatus(t, first(s.scscf.RecvResponse()), 200)

	notify := func(cseq, state string) *sip.Request {
		from, _ := sub.Header.From()

		n := siptest.NewRequest("NOTIFY", "sip:caller@"+s.scscf.Addr().String(), sip.UDP, u.us.Addr())
		n.Header.Set("From", "<"+testIMPU+">;tag="+ueTag)
		n.Header.Set("To", from.String())
		n.Header.Set("Call-ID", sub.Header.CallID())
		n.Header.Set("CSeq", cseq+" NOTIFY")
		n.Header.Set("Contact", ueContact(u))
		n.Header.Add("Route", strings.Join(append(got.Header.Values("Record-Route"), "<sip:"+evil.Addr().String()+";lr>"), ", "))
		n.Header.Add("Event", "conference")
		n.Header.Add("Subscription-State", state)

		return n
	}

	u.uc.Send(sip.UDP, s.ps, notify("1", "active;expires=600"))

	fwd, ff := s.scscf.RecvRequest()
	if fwd.Method != "NOTIFY" || !slices.Equal(uris(fwd.Header.Routes()), []string{"sip:mt@" + s.scscf.Addr().String() + ";lr"}) {
		t.Fatalf("S-CSCF got %s with Route %q, want the NOTIFY on the stored route", fwd.StartLine(), fwd.Header.Values("Route"))
	}

	if fwd.Header.ICID() != "AB12" {
		t.Errorf("icid %q, want the initial request's AB12", fwd.Header.ICID())
	}

	s.scscf.Send(ff.Transport, ff.Remote, sip.NewResponse(fwd, 200, ""))
	wantStatus(t, finalResponse(t, u.us), 200)

	u.uc.Send(sip.UDP, s.ps, notify("2", "terminated;reason=noresource"))

	fwd, ff = s.scscf.RecvRequest()
	s.scscf.Send(ff.Transport, ff.Remote, sip.NewResponse(fwd, 200, ""))
	wantStatus(t, finalResponse(t, u.us), 200)

	u.uc.Send(sip.UDP, s.ps, notify("3", "active;expires=600"))
	wantStatus(t, finalResponse(t, u.us), 403)
	s.scscf.RecvNone(quiet)
	evil.RecvNone(quiet)
}

// TS 24.229 clause 5.2.6.3.9
// RFC 3261 section 13.2.2.4
func TestCallRequestsWithAnUnknownTagAreForbidden(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)

	evil := outsider(t)

	c := s.originatingCall(t, u)
	ok := c.answer(t, 200, sip.NewTag(), nil)

	u.uc.Send(sip.UDP, s.ps, c.request("ACK", "1", ok))
	s.scscf.RecvRequest()

	for _, method := range []string{"INFO", "ACK"} {
		r := c.request(method, "1", ok)
		r.Header.Set("To", "<"+callee+">;tag="+sip.NewTag())
		r.Header.Set("Route", r.Header.Get("Route")+", <sip:"+evil.Addr().String()+";lr>")
		u.uc.Send(sip.UDP, s.ps, r)

		if method != "ACK" {
			wantStatus(t, finalResponse(t, u.us), 403)
		}
	}

	evil.RecvNone(quiet)
	s.scscf.RecvNone(quiet)
}

// RFC 3261 section 13.2.2.4
func TestSecondAnswerKeepsItsRoutes(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)

	evil := outsider(t)

	c := s.originatingCall(t, u)
	c.answer(t, 200, sip.NewTag(), nil)
	second := c.answer(t, 200, sip.NewTag(), nil)

	for _, method := range []string{"ACK", "BYE"} {
		r := c.request(method, "1", second)
		r.Header.Set("Route", r.Header.Get("Route")+", <sip:"+evil.Addr().String()+";lr>")
		u.uc.Send(sip.UDP, s.ps, r)

		got, _ := s.scscf.RecvRequest()
		if got.Method != method || !slices.Equal(uris(got.Header.Routes()), []string{"sip:mt@" + s.scscf.Addr().String() + ";lr"}) {
			t.Fatalf("S-CSCF got %s with Route %q, want the %s on the second answer's route", got.StartLine(),
				got.Header.Values("Route"), method)
		}
	}

	evil.RecvNone(quiet)
}

func TestSubscriptionDialogsSurviveRestart(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)

	core := "<sip:mo@" + s.scscf.Addr().String() + ";lr>"
	d := s.subscribeThroughCore(t, u, core, "600000")

	restart(t, s)

	routes := slices.Clone(d.rr)
	slices.Reverse(routes)

	u.uc.Send(sip.UDP, s.ps, d.subsequent(u, "SUBSCRIBE", "2", "sip:notifier@"+s.scscf.Addr().String(), routes...))

	got, _ := s.scscf.RecvRequest()
	if got.Method != "SUBSCRIBE" || !slices.Equal(uris(got.Header.Routes()), []string{strings.Trim(core, "<>")}) {
		t.Fatalf("S-CSCF got %s with Route %q, want the re-SUBSCRIBE on the restored route", got.StartLine(), got.Header.Values("Route"))
	}

	if want := d.sub.Header.ICID(); got.Header.ICID() != want {
		t.Errorf("icid %q, want the initial request's %q", got.Header.ICID(), want)
	}
}

// RFC 6665 section 4.1.2.1
func TestSubscriptionDialogExpires(t *testing.T) {
	clock := fakeClock{siptest.NewClock()}
	s, u := newIPsecRegScene(t, func(c *Config) { c.Clock = clock })
	s.registerOverIPsec(u)
	d := s.subscribeThroughCore(t, u, "<sip:mo@"+s.scscf.Addr().String()+";lr>", "60")

	routes := slices.Clone(d.rr)
	slices.Reverse(routes)

	clock.Advance(59 * time.Second)

	u.uc.Send(sip.UDP, s.ps, d.subsequent(u, "MESSAGE", "2", "sip:notifier@"+s.scscf.Addr().String(), routes...))

	if got, _ := s.scscf.RecvRequest(); got.Method != "MESSAGE" {
		t.Fatalf("S-CSCF got %s, want the MESSAGE before the subscription expires", got.StartLine())
	}

	clock.Advance(2 * time.Second)

	if _, ok := s.p.regs.get(regKey{impi: testIMPI, ue: ueAddr}); !ok {
		t.Fatal("registration expired with the subscription")
	}

	u.uc.Send(sip.UDP, s.ps, d.subsequent(u, "SUBSCRIBE", "3", "sip:notifier@"+s.scscf.Addr().String(), routes...))
	wantStatus(t, finalResponse(t, u.us), 403)

	if stored, _ := s.store.ListPCSCFDialogs(context.Background()); len(stored) != 0 {
		t.Errorf("stored dialogs = %+v, want none", stored)
	}
}

func TestSubscriptionDialogsEndWithTheRegistration(t *testing.T) {
	s, u := newIPsecRegScene(t)
	_, o := s.registerOverIPsec(u)
	d := s.subscribeUE(t, u)

	mine := "sip:ue@" + u.us.Addr().String()

	info := regDoc(0, reginfo.Terminated, reginfo.Terminated, map[string]reginfo.RegState{mine: reginfo.Terminated})
	for i := range info.Registrations {
		info.Registrations[i].Contacts[0].Event = reginfo.Deactivated
	}

	wantStatus(t, o.notify(t, "terminated;reason=deactivated", info), 200)

	if stored, _ := s.store.ListPCSCFDialogs(context.Background()); len(stored) != 0 {
		t.Errorf("stored dialogs = %+v, want none", stored)
	}

	routes := slices.Clone(d.rr)
	slices.Reverse(routes)

	u.uc.Send(sip.UDP, s.ps, d.subsequent(u, "SUBSCRIBE", "2", "sip:"+s.scscf.Addr().String(), routes...))
	wantStatus(t, finalResponse(t, u.us), 403)
	s.scscf.RecvNone(quiet)
}
