package scscf

import (
	"net/netip"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/as"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/siptest"
)

func TestEchoDialled(t *testing.T) {
	home := homedomain.New("ims.example.com", "ims.mnc001.mcc001.3gppnetwork.org")
	numbering := Numbering{CountryCode: "1", NationalPrefix: "1", InternationalPrefix: "011", MinNationalDigits: 7}

	tests := []struct {
		number string
		uri    string
		want   bool
	}{
		{"1234", "tel:1234;phone-context=ims.example.com", true},
		{"1234", "tel:12-34;phone-context=ims.example.com", true},
		{"1234", "tel:1234", true},
		{"1234", "sip:1234;phone-context=ims.example.com@ims.example.com;user=phone", true},
		{"1234", "sip:1234@ims.mnc001.mcc001.3gppnetwork.org", true},
		{"1234", "tel:1234;phone-context=example.org", false},
		{"1234", "sip:1234@example.org", false},
		{"1234", "tel:12345;phone-context=ims.example.com", false},
		{"1234", "sip:alice@ims.example.com", false},
		{"+15550001234", "tel:+15550001234", true},
		{"+15550001234", "tel:+1-555-000-1234", true},
		{"+15550001234", "sip:+15550001234@ims.example.com;user=phone", true},
		{"+15550001234", "tel:15550001234;phone-context=ims.example.com", true},
		{"+15550001234", "tel:5550001234;phone-context=ims.example.com", true},
		{"+15550001234", "tel:01115550001234;phone-context=ims.example.com", true},
		{"+15550001234", "tel:+15550001235", false},
		{"15550001234", "tel:15550001234;phone-context=ims.example.com", true},
		{"", "tel:1234", false},
	}

	for _, tt := range tests {
		t.Run(tt.number+" "+tt.uri, func(t *testing.T) {
			u, err := sip.ParseURI(tt.uri)
			if err != nil {
				t.Fatal(err)
			}

			normalised := u
			if n, _, ok := numbering.normalise(u, home); ok {
				normalised = n
			}

			e := Echo{Number: tt.number, Host: "echo.ims.example.com"}
			if got := e.dialled(u, normalised, numbering, home); got != tt.want {
				t.Fatalf("dialled = %v, want %v", got, tt.want)
			}
		})
	}
}

func newEchoHarness(t *testing.T, number string) (*sessionHarness, *siptest.Socket) {
	t.Helper()

	echo := siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0))

	sh := newSessionHarnessWith(t, func(h *harness) {
		r := &as.Resolver{DNS: &sip.Resolver{DNS: h.dns}}
		r.Set("echo."+homeDomain, []sip.Server{{Transport: sip.UDP, Addr: echo.Addr()}})

		h.cfg.Resolver = r
		h.numbering = Numbering{CountryCode: "1", NationalPrefix: "1", InternationalPrefix: "011", MinNationalDigits: 7}
		h.echo = Echo{Number: number, Host: "echo." + homeDomain}
		h.restart()
	})

	return sh, echo
}

// TS 23.228 clause 5.4.12.1
func TestOriginatingEchoNumber(t *testing.T) {
	tests := []struct {
		name, number, uri, want string
	}{
		{"short code", "1234", "tel:1234;phone-context=" + homeDomain, "tel:1234;phone-context=" + homeDomain},
		{"E.164 dialled nationally", "+15550001234", "tel:5550001234;phone-context=" + homeDomain, "tel:+15550001234"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh, echo := newEchoHarness(t, tt.number)

			sh.orig.Send(sip.UDP, sh.scscf, sh.originating("INVITE", tt.uri, "<"+testMSISDN+">"))

			got, _ := echo.RecvRequest()

			if got.URI.String() != tt.want {
				t.Errorf("Request-URI = %s, want %s", got.URI, tt.want)
			}

			if rs := routes(got); len(rs) != 1 || rs[0].Host != "echo."+homeDomain {
				t.Errorf("Route = %v, want the echo server", rs)
			}

			if rr := got.Header.Get("Record-Route"); rr == "" {
				t.Error("no Record-Route: the S-CSCF must stay on the path")
			}
		})
	}
}

func TestOriginatingEchoNumberOff(t *testing.T) {
	sh, echo := newEchoHarness(t, "")

	sh.orig.Send(sip.UDP, sh.scscf, sh.originating("INVITE", "tel:1234;phone-context="+homeDomain, "<"+testMSISDN+">"))

	if res := final(t, sh.orig); res.StatusCode != 404 {
		t.Fatalf("got %q, want 404", res.StartLine())
	}

	if r, ok := echo.RecvWithin(100 * time.Millisecond); ok {
		t.Fatalf("the echo server got %v", r)
	}
}

func TestTerminatingRequestNotSentToEcho(t *testing.T) {
	sh, echo := newEchoHarness(t, "+15551230001")

	req := sh.terminating("INVITE", testTel)
	req.Header.Add("P-Served-User", "<"+testTel+">")
	sh.icscf.Send(sip.UDP, sh.scscf, req)

	if got, _ := sh.term.RecvRequest(); got.URI.String() != sh.ue.contact {
		t.Fatalf("Request-URI = %s, want the contact %s", got.URI, sh.ue.contact)
	}

	if r, ok := echo.RecvWithin(100 * time.Millisecond); ok {
		t.Fatalf("the echo server got %v", r)
	}
}
