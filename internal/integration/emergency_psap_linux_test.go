//go:build linux && (amd64 || arm64)

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/ellanetworks/ims/testue"
)

const (
	psapImageEnv = "ELLA_PSAP_IMAGE"
	psapNumber   = "+15550911"
)

var psapAPI = netip.AddrPortFrom(psapSIP.Addr(), 5040)

var psapBinary = sync.OnceValues(func() (string, error) {
	image := os.Getenv(psapImageEnv)

	dir, err := os.MkdirTemp("", "ella-psap-")
	if err != nil {
		return "", err
	}

	out, err := exec.CommandContext(context.Background(), "docker", "create", image).Output()
	if err != nil {
		return "", fmt.Errorf("docker create %s: %w", image, err)
	}

	id := strings.TrimSpace(string(out))

	defer func() { _ = exec.CommandContext(context.Background(), "docker", "rm", id).Run() }()

	bin := filepath.Join(dir, "psap")
	if out, err := exec.CommandContext(context.Background(), "docker", "cp", id+":/usr/bin/psap", bin).CombinedOutput(); err != nil {
		return "", fmt.Errorf("docker cp: %w: %s", err, out)
	}

	return bin, nil
})

type psap struct {
	t     *testing.T
	token string
}

type psapCall struct {
	ID         int64          `json:"id"`
	Trunk      string         `json:"trunk"`
	Service    string         `json:"service"`
	Number     string         `json:"number"`
	State      string         `json:"state"`
	Locations  []psapLocation `json:"locations"`
	AnsweredBy string         `json:"answered_by"`
	EndCode    *int           `json:"end_code"`
}

type psapLocation struct {
	Shape *struct {
		Type      string `json:"type"`
		Positions []struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"positions"`
		Radius float64 `json:"radius"`
	} `json:"shape"`
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	LocSrc     string  `json:"loc_src"`
}

func startPSAP(t *testing.T) *psap {
	t.Helper()

	if os.Getenv(psapImageEnv) == "" {
		t.Skip(psapImageEnv + " is not set")
	}

	bin, err := psapBinary()
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	cfg := fmt.Sprintf("element_id: psap.example.org\nlogging:\n  level: debug\ndb:\n  path: %s\napi:\n  address: %s\n  port: %d\nsip:\n  addresses:\n    - %s\n  port: %d\n",
		filepath.Join(dir, "psap.db"), psapAPI.Addr(), psapAPI.Port(), psapSIP.Addr(), psapSIP.Port())

	if err := os.WriteFile(filepath.Join(dir, "psap.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	var log bytes.Buffer

	cmd := exec.CommandContext(ctx, bin, "--config", filepath.Join(dir, "psap.yaml"))
	cmd.Stdout, cmd.Stderr = &log, &log

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		cancel()

		_ = cmd.Wait()

		if t.Failed() {
			t.Logf("Ella PSAP log:\n%s", log.String())
		}
	})

	p := &psap{t: t}

	for deadline := time.Now().Add(10 * time.Second); ; {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+psapAPI.String()+"/api/v1/status", nil)
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("Ella PSAP did not start:\n%s", log.String())
		}

		time.Sleep(100 * time.Millisecond)
	}

	var init struct {
		Token string `json:"token"`
	}

	p.do(http.MethodPost, "/api/v1/init", map[string]string{"email": "admin@example.com", "password": "correct horse"}, &init)
	p.token = init.Token

	p.do(http.MethodPost, "/api/v1/sip-trunks", map[string]any{
		"name": "ella-ims", "enabled": true, "inbound_cidrs": []string{"127.0.0.0/8"},
		"callback_uri": "sip:" + ibcfExternal.String() + ";transport=tcp", "callback_number": psapNumber,
	}, nil)

	return p
}

func (p *psap) do(method, path string, body, out any) {
	p.t.Helper()

	var r *bytes.Reader

	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}

		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, "http://"+psapAPI.String()+path, r)
	if err != nil {
		p.t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}

	defer func() { _ = res.Body.Close() }()

	if res.StatusCode == http.StatusNoContent {
		return
	}

	var env struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}

	if err := json.NewDecoder(res.Body).Decode(&env); err != nil || res.StatusCode >= 300 {
		p.t.Fatalf("%s %s = %d %s: %v", method, path, res.StatusCode, env.Error, err)
	}

	if out != nil {
		if err := json.Unmarshal(env.Result, out); err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *psap) nextCall() psapCall {
	p.t.Helper()

	var l struct {
		Items []psapCall `json:"items"`
	}

	p.do(http.MethodGet, "/api/v1/calls?order=desc&limit=1&wait=15", nil, &l)

	if len(l.Items) == 0 {
		p.t.Fatal("no call at Ella PSAP")
	}

	return l.Items[0]
}

func (p *psap) waitState(id int64, want string) psapCall {
	p.t.Helper()

	var c psapCall

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		p.do(http.MethodGet, fmt.Sprintf("/api/v1/calls/%d", id), nil, &c)

		if c.State == want {
			return c
		}
	}

	p.t.Fatalf("call %d is %s, want %s", id, c.State, want)

	return c
}

func wantNetworkLocation(t *testing.T, c psapCall) {
	t.Helper()

	for _, l := range c.Locations {
		if l.LocSrc != domain || l.Shape == nil {
			continue
		}

		if s := l.Shape; s.Type != "Circle" || len(s.Positions) != 1 || s.Positions[0].Latitude != 45.5 ||
			s.Positions[0].Longitude != -73.25 || s.Radius != 300 || l.Method != "Cell" || l.Confidence != 90 {
			t.Errorf("network location %+v, shape %+v, want a 300 m circle at 45.5 -73.25 by Cell at 90 %%", l, *s)
		}

		return
	}

	t.Errorf("locations %+v, want the network location from %s", c.Locations, domain)
}

const browserOffer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\n" +
	"m=audio 9 UDP/TLS/RTP/SAVPF 0\r\nc=IN IP4 127.0.0.1\r\na=mid:0\r\na=ice-ufrag:ellaims1\r\n" +
	"a=ice-pwd:ellaimsellaimsellaimsel\r\n" +
	"a=fingerprint:sha-256 00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF\r\n" +
	"a=setup:actpass\r\na=sendrecv\r\na=rtcp-mux\r\na=rtpmap:0 PCMU/8000\r\n" +
	"a=candidate:1 1 udp 2130706431 127.0.0.1 9 typ host\r\na=end-of-candidates\r\n"

type psapCaller struct {
	cancel   func() error
	answered func() *sip.Response
	bye      func() error
	byed     func()
}

func registeredCaller(t *testing.T, ctx context.Context, c *testue.Call) psapCaller {
	return psapCaller{
		cancel: func() error { return c.Cancel(ctx) },
		answered: func() *sip.Response {
			res, err := c.Wait(ctx)
			if err != nil {
				t.Fatalf("Wait: %v", err)
			}

			return res
		},
		bye:  func() error { return c.Bye(ctx) },
		byed: func() { ended(t, c, testue.RemoteBye) },
	}
}

func unregisteredCaller(ctx context.Context, phone *carrier) psapCaller {
	o := phone.anonymousEmergencyCall()

	var s *ua.Session

	return psapCaller{
		cancel: func() error { return o.Cancel(ctx, ua.Change{}) },
		answered: func() *sip.Response {
			e := phone.next("established")
			s = e.s

			res, _ := e.msg.(*sip.Response)

			return res
		},
		bye:  func() error { return s.Bye(ctx, ua.Change{}, nil) },
		byed: func() { phone.next("bye") },
	}
}

// TS 24.229 clause 5.11.2
// RFC 6442 section 4.1
// RFC 7852 section 6.1
func TestEmergencyCallToEllaPSAP(t *testing.T) {
	for name, tc := range map[string]struct {
		iface        string
		registration string
		callback     string
		end          string
	}{
		"Rx emergency registration": {policyRx, "emergency", "+15550001", "psap"},
		"Rx normal registration":    {policyRx, "normal", "+15550001", "cancel"},
		"Rx unregistered":           {policyRx, "none", "+" + unregisteredMSISDN, "psap"},
		"N5 emergency registration": {policyN5, "emergency", "+15550001", "caller"},
		"N5 unregistered":           {policyN5, "none", "+" + unregisteredMSISDN, "cancel"},
	} {
		t.Run(name, func(t *testing.T) {
			p := startPSAP(t)
			s := newEmergencyCallScene(t, tc.iface)
			ctx := s.ctx()

			var caller psapCaller

			switch tc.registration {
			case "emergency":
				u := s.emergencyUE(0, subscriberAt(0))
				s.register(u)

				caller = registeredCaller(t, ctx, invite(t, u, settings.SOSURN, testue.CallOptions{}))
			case "normal":
				caller = registeredCaller(t, ctx, invite(t, s.caller(0, false, testue.Config{}), "tel:911;phone-context="+domain, testue.CallOptions{}))
			default:
				caller = unregisteredCaller(ctx, s.unregisteredPhone(3))
			}

			c := p.nextCall()

			if c.Trunk != "ella-ims" || c.Service != settings.SOSURN || c.Number != tc.callback || c.State != "ringing" {
				t.Errorf("call %+v, want a ringing %s call from %s on the ella-ims trunk", c, settings.SOSURN, tc.callback)
			}

			wantNetworkLocation(t, c)

			if tc.end == "cancel" {
				if err := caller.cancel(); err != nil {
					t.Fatalf("Cancel: %v", err)
				}

				p.waitState(c.ID, "abandoned")

				return
			}

			p.do(http.MethodPost, fmt.Sprintf("/api/v1/calls/%d/answer", c.ID), map[string]string{"sdp": browserOffer}, nil)

			res := caller.answered()
			if res == nil || res.StatusCode != 200 {
				t.Fatalf("final %v, want 200", res)
			}

			if pai := res.Header.Values("P-Asserted-Identity"); len(pai) != 1 || pai[0] != "<tel:112>" {
				t.Errorf("P-Asserted-Identity %q, want the emergency number", pai)
			}

			if !strings.Contains(string(res.Body), "m=audio ") || strings.Contains(string(res.Body), "m=audio 0 ") {
				t.Errorf("SDP answer %q, want an accepted audio stream", res.Body)
			}

			if a := p.waitState(c.ID, "answered"); a.AnsweredBy != "admin@example.com" {
				t.Errorf("answered by %q, want admin@example.com", a.AnsweredBy)
			}

			if tc.end == "psap" {
				p.do(http.MethodPost, fmt.Sprintf("/api/v1/calls/%d/hangup", c.ID), nil, nil)
				caller.byed()
			} else if err := caller.bye(); err != nil {
				t.Fatalf("Bye: %v", err)
			}

			p.waitState(c.ID, "ended")
		})
	}
}

func (p *psap) callback(of int64) int64 {
	p.t.Helper()

	var cb struct {
		ID int64 `json:"id"`
	}

	p.do(http.MethodPost, fmt.Sprintf("/api/v1/calls/%d/callback", of), map[string]string{"sdp": browserOffer}, &cb)

	return cb.ID
}

func incomingCallback(t *testing.T, u *testue.UE) *testue.Call {
	t.Helper()

	select {
	case c := <-u.MMTel().Calls():
		return c
	case <-time.After(15 * time.Second):
		t.Fatal("no callback at the caller")
		return nil
	}
}

// RFC 9027
// TS 24.229 clause 4.4.14
// TS 24.229 clause 5.4.3.3
func TestPSAPCallback(t *testing.T) {
	for name, emergency := range map[string]bool{"normal registration": false, "emergency registration": true} {
		t.Run(name, func(t *testing.T) {
			p := startPSAP(t)
			s := newEmergencyCallScene(t, policyRx)
			ctx := s.ctx()

			var (
				u      *testue.UE
				target = "tel:911;phone-context=" + domain
			)

			if emergency {
				u = s.emergencyUE(0, subscriberAt(0))
				s.register(u)

				target = settings.SOSURN
			} else {
				u = s.caller(0, false, testue.Config{})
			}

			call := invite(t, u, target, testue.CallOptions{})
			c := p.nextCall()

			p.do(http.MethodPost, fmt.Sprintf("/api/v1/calls/%d/answer", c.ID), map[string]string{"sdp": browserOffer}, nil)

			if res, err := call.Wait(ctx); err != nil || res.StatusCode != 200 {
				t.Fatalf("Wait = %v, %v, want 200", res, err)
			}

			if err := call.Bye(ctx); err != nil {
				t.Fatalf("Bye: %v", err)
			}

			p.waitState(c.ID, "ended")

			id := p.callback(c.ID)

			if emergency {
				if cb := p.waitState(id, "unanswered"); cb.EndCode == nil || *cb.EndCode != 480 {
					t.Errorf("callback %+v, want 480 for a caller with only an emergency registration", cb)
				}

				return
			}

			cb := incomingCallback(t, u)

			if pai := cb.Invite().Header.Values("P-Asserted-Identity"); len(pai) != 1 || !strings.Contains(pai[0], psapNumber) {
				t.Errorf("P-Asserted-Identity %q, want the PSAP's number %s", pai, psapNumber)
			}

			if err := cb.Answer(ctx); err != nil {
				t.Fatalf("Answer: %v", err)
			}

			p.waitState(id, "answered")

			if err := cb.Bye(ctx); err != nil {
				t.Fatalf("Bye: %v", err)
			}

			p.waitState(id, "ended")
		})
	}
}
