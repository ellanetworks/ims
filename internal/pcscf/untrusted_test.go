package pcscf

import (
	"bytes"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/siptest"
)

const foreignHop = "<sip:evil@198.51.100.7;lr>"

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(b)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

func newLoggedScene(t *testing.T) (*ipsecScene, *ue, *lockedLog) {
	t.Helper()

	logs := &lockedLog{}
	s, u := newIPsecRegScene(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })

	return s, u, logs
}

func (s *ipsecScene) terminatingRequest(t *testing.T, u *ue, token, method string) (*sip.Request, sip.Flow) {
	t.Helper()

	s.scscf.Send(sip.UDP, s.pcscf, s.coreRequest(u, method, "sip:"+token+"@"+s.pcscf.String()+";lr", func(r *sip.Request) {
		switch method {
		case "SUBSCRIBE":
			r.Header.Add("Event", "dialog")
		case "REFER":
			r.Header.Add("Refer-To", "<sip:third@"+homeDomain+">")
		}
	}))

	if method == "INVITE" {
		wantStatus(t, first(s.scscf.RecvResponse()), 100)
	}

	got, f := u.us.RecvRequest()
	if got.Method != method {
		t.Fatalf("UE got %s, want the %s", got.Method, method)
	}

	return got, f
}

func ueResponse(u *ue, req *sip.Request, code int, tag string, rr []string) *sip.Response {
	res := sip.NewResponse(req, code, "")
	_ = res.Header.SetToTag(tag)
	res.Header.Add("Contact", ueContact(u))

	for _, v := range rr {
		res.Header.Add("Record-Route", v)
	}

	return res
}

func recordRouteValues(h sip.Header) []string {
	var out []string
	for _, u := range uris(h.RecordRoutes()) {
		out = append(out, "<"+u+">")
	}

	return out
}

func withoutParam(t *testing.T, v, name string) string {
	t.Helper()

	u := mustURI(t, strings.Trim(v, "<>"))
	u.Params.Del(name)

	return "<" + u.String() + ">"
}

// TS 24.229 clause 5.2.6.4.4
// RFC 3261 section 12.1.1
func TestTerminatingDialogRecordRouteRestored(t *testing.T) {
	tampers := []struct {
		name string
		edit func(t *testing.T, sent []string) []string
	}{
		{"replaced", func(*testing.T, []string) []string { return []string{foreignHop} }},
		{"omitted", func(*testing.T, []string) []string { return nil }},
		{"foreign hop at the core end", func(_ *testing.T, sent []string) []string { return append(slices.Clone(sent), foreignHop) }},
		{"foreign hop between the S-CSCF and the P-CSCF", func(_ *testing.T, sent []string) []string {
			return slices.Insert(slices.Clone(sent), 2, foreignHop)
		}},
		{"P-CSCF entries reordered", func(_ *testing.T, sent []string) []string {
			out := slices.Clone(sent)
			out[0], out[1] = out[1], out[0]

			return out
		}},
		{"UE-facing parameter stripped", func(t *testing.T, sent []string) []string {
			out := slices.Clone(sent)
			out[0] = withoutParam(t, out[0], ueFacing)

			return out
		}},
		{"loose routing stripped from the S-CSCF", func(t *testing.T, sent []string) []string {
			out := slices.Clone(sent)
			out[2] = withoutParam(t, out[2], "lr")

			return out
		}},
	}

	for _, method := range []string{"INVITE", "SUBSCRIBE", "REFER"} {
		codes := []int{200}
		if method == "INVITE" {
			codes = []int{180, 200}
		}

		for _, code := range codes {
			for _, tc := range tampers {
				t.Run(method+"/"+strconv.Itoa(code)+"/"+tc.name, func(t *testing.T) {
					s, u, logs := newLoggedScene(t)
					token, _ := s.registerOverIPsec(u)

					got, f := s.terminatingRequest(t, u, token, method)
					sent := recordRouteValues(got.Header)

					u.us.Send(sip.UDP, f.Remote, ueResponse(u, got, code, sip.NewTag(), tc.edit(t, sent)))

					res, _ := s.scscf.RecvResponse()
					wantStatus(t, res, code)

					if rr := recordRouteValues(res.Header); !slices.Equal(rr, sent) {
						t.Errorf("Record-Route = %q, want the request's %q", rr, sent)
					}

					if l := logs.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "header=Record-Route") ||
						!strings.Contains(l, "impi="+testIMPI) {
						t.Errorf("log:\n%s\nwant a warning naming the header and the IMPI", l)
					}
				})
			}
		}
	}
}

// TS 24.229 clause 5.2.6.4.4
func TestTerminatingDialogRecordRouteKeepsUESideHops(t *testing.T) {
	s, u, logs := newLoggedScene(t)
	token, _ := s.registerOverIPsec(u)

	got, f := s.terminatingRequest(t, u, token, "INVITE")
	sent := recordRouteValues(got.Header)
	want := append([]string{"<sip:edge@192.0.2.50;lr>"}, sent...)

	u.us.Send(sip.UDP, f.Remote, ueResponse(u, got, 200, sip.NewTag(), want))

	res, _ := s.scscf.RecvResponse()
	wantStatus(t, res, 200)

	if rr := recordRouteValues(res.Header); !slices.Equal(rr, want) {
		t.Errorf("Record-Route = %q, want the UE's %q", rr, want)
	}

	if l := logs.String(); strings.Contains(l, "level=WARN") {
		t.Errorf("log:\n%s\nwant no warning", l)
	}
}

// TS 24.229 clause 5.2.6.4.4
// TS 24.229 clause 5.2.6.4.8
// TS 24.229 clause 5.2.6.4.10
func TestResponseFromUEViaRestored(t *testing.T) {
	tampers := []struct {
		name string
		edit func(t *testing.T, vias []string) []string
	}{
		{"foreign Via appended", func(_ *testing.T, vias []string) []string {
			return append(slices.Clone(vias), "SIP/2.0/UDP 198.51.100.7:5060;branch=z9hG4bKforged")
		}},
		{"S-CSCF Via altered", func(t *testing.T, vias []string) []string {
			out := slices.Clone(vias)

			v, err := sip.ParseVia(out[1])
			if err != nil {
				t.Fatal(err)
			}

			v.Params.Set("received", "198.51.100.7")
			out[1] = v.String()

			return out
		}},
	}

	cases := []struct {
		name string
		run  func(t *testing.T, s *ipsecScene, u *ue, token string, edit func([]string) []string) (sent *sip.Request, res *sip.Response)
	}{
		{"INVITE 200", func(t *testing.T, s *ipsecScene, u *ue, token string, edit func([]string) []string) (*sip.Request, *sip.Response) {
			got, f := s.terminatingRequest(t, u, token, "INVITE")
			res := ueResponse(u, got, 200, sip.NewTag(), recordRouteValues(got.Header))
			setVias(res, edit(got.Header.Elements("Via")))
			u.us.Send(sip.UDP, f.Remote, res)

			return got, first(s.scscf.RecvResponse())
		}},
		{"INVITE 486", func(t *testing.T, s *ipsecScene, u *ue, token string, edit func([]string) []string) (*sip.Request, *sip.Response) {
			got, f := s.terminatingRequest(t, u, token, "INVITE")
			res := ueResponse(u, got, 486, sip.NewTag(), nil)
			setVias(res, edit(got.Header.Elements("Via")))
			u.us.Send(sip.UDP, f.Remote, res)

			return got, first(s.scscf.RecvResponse())
		}},
		{"MESSAGE 200", func(t *testing.T, s *ipsecScene, u *ue, token string, edit func([]string) []string) (*sip.Request, *sip.Response) {
			got, f := s.terminatingRequest(t, u, token, "MESSAGE")
			res := ueResponse(u, got, 200, sip.NewTag(), nil)
			setVias(res, edit(got.Header.Elements("Via")))
			u.us.Send(sip.UDP, f.Remote, res)

			return got, first(s.scscf.RecvResponse())
		}},
		{"in-dialog BYE 200", func(t *testing.T, s *ipsecScene, u *ue, token string, edit func([]string) []string) (*sip.Request, *sip.Response) {
			got, f := s.terminatingRequest(t, u, token, "INVITE")
			u.us.Send(sip.UDP, f.Remote, ueResponse(u, got, 200, sip.NewTag(), recordRouteValues(got.Header)))

			ok := first(s.scscf.RecvResponse())
			wantStatus(t, ok, 200)

			rr := uris(got.Header.RecordRoutes())
			bye := siptest.NewRequest("BYE", ueContactURI(u), sip.UDP, s.scscf.Addr())
			bye.Header.Set("From", got.Header.Get("From"))
			bye.Header.Set("To", ok.Header.Get("To"))
			bye.Header.Set("Call-ID", got.Header.CallID())
			bye.Header.Set("CSeq", "2 BYE")
			bye.Header.Add("Route", "<"+rr[1]+">, <"+rr[0]+">")
			s.scscf.Send(sip.UDP, s.pcscf, bye)

			inDialog, bf := u.us.RecvRequest()
			if inDialog.Method != "BYE" {
				t.Fatalf("UE got %s, want the BYE", inDialog.Method)
			}

			res := sip.NewResponse(inDialog, 200, "")
			setVias(res, edit(inDialog.Header.Elements("Via")))
			u.us.Send(sip.UDP, bf.Remote, res)

			return inDialog, first(s.scscf.RecvResponse())
		}},
	}

	for _, c := range cases {
		for _, tc := range tampers {
			t.Run(c.name+"/"+tc.name, func(t *testing.T) {
				s, u, logs := newLoggedScene(t)
				token, _ := s.registerOverIPsec(u)

				sent, res := c.run(t, s, u, token, func(v []string) []string { return tc.edit(t, v) })
				if res == nil {
					t.Fatal("S-CSCF got no response")
				}

				if got, want := res.Header.Elements("Via"), sent.Header.Elements("Via")[1:]; !slices.Equal(got, want) {
					t.Errorf("Via = %q, want the request's %q", got, want)
				}

				if l := logs.String(); !strings.Contains(l, "header=Via") || !strings.Contains(l, "impi="+testIMPI) {
					t.Errorf("log:\n%s\nwant a warning naming Via and the IMPI", l)
				}
			})
		}
	}
}

func setVias(res *sip.Response, vias []string) {
	res.Header.Del("Via")

	fields := make([]sip.Field, len(vias))
	for i, v := range vias {
		fields[i] = sip.Field{Name: "Via", Value: v}
	}

	res.Header.InsertTop(fields...)
}

func ueContactURI(u *ue) string {
	return strings.Trim(ueContact(u), "<>")
}

// RFC 3261 section 16.7
func TestTerminatingRetransmitted2xxRelayedAsProcessed(t *testing.T) {
	s, u := newIPsecRegScene(t)
	token, _ := s.registerOverIPsec(u)

	got, f := s.terminatingRequest(t, u, token, "INVITE")
	tag := sip.NewTag()

	u.us.Send(sip.UDP, f.Remote, ueResponse(u, got, 200, tag, recordRouteValues(got.Header)))

	ok := first(s.scscf.RecvResponse())
	wantStatus(t, ok, 200)

	forged := ueResponse(u, got, 200, tag, []string{foreignHop})
	forged.Header.Add("P-Asserted-Identity", "<sip:mallory@"+homeDomain+">")
	forged.Header.Add("P-Charging-Vector", "icid-value=forged")
	u.us.Send(sip.UDP, f.Remote, forged)

	again := first(s.scscf.RecvResponse())
	wantStatus(t, again, 200)

	for _, name := range []string{"Record-Route", "P-Asserted-Identity", "P-Charging-Vector"} {
		if g, w := again.Header.Values(name), ok.Header.Values(name); !slices.Equal(g, w) {
			t.Errorf("retransmitted %s = %q, want the relayed 200's %q", name, g, w)
		}
	}
}
