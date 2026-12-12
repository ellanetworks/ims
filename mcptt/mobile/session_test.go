package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/as"
	"github.com/ellanetworks/ims/internal/mcptt/registrar"
	"github.com/ellanetworks/ims/internal/mcptt/server"
	serversettings "github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/mcptt/client"
	"github.com/ellanetworks/ims/mcptt/client/clienttest"
	"github.com/ellanetworks/ims/mcptt/media"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/ellanetworks/ims/ue"
	"golang.org/x/sys/unix"
)

type platform struct {
	events  chan event
	onEvent func(event)

	mu     sync.Mutex
	wakes  map[int64]int64
	awake  []int64
	aka    []byte
	akaErr error
	logs   []int
}

func newPlatform() *platform {
	return &platform{events: make(chan event, 256), wakes: map[int64]int64{}}
}

func (p *platform) BindSocket(int) error                     { return nil }
func (p *platform) AllocateSPI(string) (int64, error)        { return 0, errors.New("no IPsec") }
func (p *platform) ReleaseSPI(int64)                         {}
func (p *platform) InstallSA(string) error                   { return nil }
func (p *platform) ProtectSocket(string, int, int) error     { return nil }
func (p *platform) RemoveSA(string) error                    { return nil }
func (p *platform) Authenticate(_, _ []byte) ([]byte, error) { return p.aka, p.akaErr }

func (p *platform) Log(level int, _ string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.logs = append(p.logs, level)
}

func (p *platform) Wake(id, ms int64) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.wakes[id] = ms
}

func (p *platform) CancelWake(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.wakes, id)
}

func (p *platform) KeepAwake(ms int64) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.awake = append(p.awake, ms)
}

func (p *platform) Event(s string) {
	var e event
	if err := json.Unmarshal([]byte(s), &e); err != nil {
		return
	}

	if p.onEvent != nil {
		p.onEvent(e)
	}

	p.events <- e
}

func (p *platform) await(t *testing.T, typ, kind string) event {
	t.Helper()

	timeout := time.After(10 * time.Second)

	for {
		select {
		case e := <-p.events:
			if e.Type == typ && (kind == "" || e.Kind == kind || e.Notice == kind || e.Reason == kind) {
				return e
			}
		case <-timeout:
			t.Fatalf("no %s %s event", typ, kind)
		}
	}
}

func (p *platform) awaitAll(t *testing.T, want ...string) map[string]event {
	t.Helper()

	got := map[string]event{}
	timeout := time.After(10 * time.Second)

	for len(got) < len(want) {
		select {
		case e := <-p.events:
			for _, w := range want {
				typ, kind, _ := strings.Cut(w, ":")
				if _, seen := got[w]; !seen && e.Type == typ && (kind == "" || e.Kind == kind || e.Notice == kind || e.Reason == kind) {
					got[w] = e
				}
			}
		case <-timeout:
			t.Fatalf("events %v of %v only", got, want)
		}
	}

	return got
}

func directServer(t *testing.T) netip.AddrPort {
	t.Helper()

	addr, _ := restartableServer(t)

	return addr
}

func restartableServer(t *testing.T) (netip.AddrPort, func()) {
	t.Helper()

	srv, addr := startDirect(t, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 0))

	restart := func() {
		_ = srv.Shutdown(t.Context())
		srv, _ = startDirect(t, addr)
	}

	t.Cleanup(func() { _ = srv.Shutdown(t.Context()) })

	return addr, restart
}

func holdPort(t *testing.T) (io.Closer, net.PacketConn) {
	t.Helper()

	for range 100 {
		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
		if err != nil {
			t.Fatal(err)
		}

		tcp := os.NewFile(uintptr(fd), "tcp")

		if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
			_ = tcp.Close()

			t.Fatal(err)
		}

		sa, err := unix.Getsockname(fd)
		if err != nil {
			_ = tcp.Close()

			t.Fatal(err)
		}

		ul, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp", fmt.Sprintf("127.0.0.1:%d", sa.(*unix.SockaddrInet4).Port))
		if err == nil {
			t.Cleanup(func() {
				_ = ul.Close()
				_ = tcp.Close()
			})

			return tcp, ul
		}

		_ = tcp.Close()
	}

	t.Fatal("no port free for both TCP and UDP")

	return nil, nil
}

func exampleSettings() serversettings.Settings {
	const fire = "sip:fire@mcptt.example.com"

	return serversettings.Settings{
		System: serversettings.System{
			ParticipatingPSI: "sip:mcptt-participating@mcptt.example.com", ControllingPSI: "sip:mcptt-controlling@mcptt.example.com",
		},
		ServiceConfiguration: serversettings.ServiceConfiguration{
			Domain: "mcptt.example.com",
			OnNetwork: serversettings.OnNetwork{
				NumLevelsPriorityHierarchy: new(4),
				TransmitTime:               serversettings.TransmitTime{TimeLimit: new(30 * time.Second)},
				FCTimersCounters: serversettings.FCTimersCounters{
					T1: new(4 * time.Second), T3: new(3 * time.Second), T7: new(2 * time.Second), T8: new(time.Second), C7: new(10),
				},
			},
		},
		Users: []serversettings.User{
			{MCPTTUserID: "sip:alice@mcptt.example.com", IMPUs: []string{"sip:alice@ims.example.com"}, ImplicitAffiliations: []string{fire}},
			{
				MCPTTUserID: "sip:bob@mcptt.example.com", IMPUs: []string{"sip:bob@ims.example.com", "tel:+15555550102"},
				ImplicitAffiliations: []string{fire}, MaxAffiliationsN2: new(4), MaxSimultaneousCallsN6: new(2),
			},
			{MCPTTUserID: "sip:carol@mcptt.example.com", IMPUs: []string{"sip:carol@ims.example.com"}, ImplicitAffiliations: []string{fire}},
		},
		Groups: []serversettings.Group{{
			URI: fire, InviteMembers: true, MaxParticipants: 100, Encodings: []string{"AMR-WB"}, T4: new(30 * time.Second),
			TNG3: 10 * time.Minute, TNG1: 5 * time.Second, TNG1Action: serversettings.Proceed,
			List: serversettings.List{Entries: []serversettings.Entry{
				{URI: "sip:alice@mcptt.example.com", UserPriority: 2, Required: true},
				{URI: "sip:bob@mcptt.example.com", UserPriority: 1},
				{URI: "sip:carol@mcptt.example.com", ReceiveOnly: true},
			}},
		}},
	}
}

type fixed struct{ s *serversettings.Snapshot }

func (f fixed) Current() *serversettings.Snapshot { return f.s }

func startDirect(t *testing.T, addr netip.AddrPort) (*server.Server, netip.AddrPort) {
	t.Helper()

	snap, err := serversettings.New(exampleSettings())
	if err != nil {
		t.Fatal(err)
	}

	relay, err := media.New(media.Config{
		Network: media.UDP{}, Addr: addr.Addr(), MinPort: 20000, MaxPort: 20999,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv, err := server.New(server.Config{
		UA:        ua.Config{Transaction: transaction.Config{}},
		Addresses: []netip.Addr{addr.Addr()},
		Port:      addr.Port(),
		Bind: func(l *transaction.Layer, local netip.AddrPort) (netip.AddrPort, error) {
			return l.Listen(t.Context(), local)
		},
		Prepare: func(locals []netip.AddrPort) func(context.Context, *sip.Request) error {
			return as.Prepare(t.Context(), locals, &sip.Resolver{})
		},
		Source: fixed{snap}, Mode: registrar.Direct, Media: relay,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv.Open()

	return srv, srv.Locals()[0]
}

func testSettings(server netip.AddrPort, name string, i int) settings {
	return settings{
		Version: schemaVersion,
		IMPI:    name + "@ims.example.com", IMPU: "sip:" + name + "@ims.example.com", HomeDomain: "mcptt.example.com",
		IMEI: "3569380356438" + strconv.Itoa(i), PCSCF: server.String(), Local: "127.0.0." + strconv.Itoa(i),
		MCPTTID: "sip:" + name + "@mcptt.example.com", ClientID: "urn:uuid:00000000-0000-1000-8000-00000000000" + strconv.Itoa(i),
		ParticipatingPSI: "sip:mcptt-participating@mcptt.example.com", Groups: []string{"sip:fire@mcptt.example.com"},
		plain: true, noRegEvent: true,
	}
}

func session(t *testing.T, server netip.AddrPort, name string, i int, opts ...func(*settings)) (*Session, *platform) {
	t.Helper()

	p := newPlatform()

	set := testSettings(server, name, i)
	for _, o := range opts {
		o(&set)
	}

	s, err := newSession(p, set)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Stop)

	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration %+v", e)
	}

	if e := p.await(t, "affiliation", ""); e.Status != 200 {
		t.Fatalf("affiliation %+v", e)
	}

	return s, p
}

// TS 24.379 clause 7.2.1
// TS 24.379 clause 9.2.1.2
// TS 24.379 clause 10.1.1.2.1
// TS 24.380 clause 6.2.4
func TestGroupCall(t *testing.T) {
	addr := directServer(t)
	alice, pa := session(t, addr, "alice", 2)
	bob, pb := session(t, addr, "bob", 3)

	if err := alice.Call("", "sip:fire@mcptt.example.com"); !errors.Is(err, errCallID) {
		t.Fatalf("Call without an ID: %v", err)
	}

	if err := alice.Call("a1", "sip:fire@mcptt.example.com"); err != nil {
		t.Fatal(err)
	}

	if err := alice.Call("a1", "sip:fire@mcptt.example.com"); !errors.Is(err, errCallID) {
		t.Fatalf("Call of an ID in use: %v", err)
	}

	pa.await(t, "call", "established")

	in := pb.await(t, "call", "incoming")
	if in.Group != "sip:fire@mcptt.example.com" || in.Caller != "sip:alice@mcptt.example.com" || !strings.HasPrefix(in.Call, "in-") {
		t.Fatalf("invitation %+v", in)
	}

	if err := alice.PressPTT("a1"); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "transmit", ""); e.On == nil || !*e.On || e.Mode == nil || *e.Mode != 2 {
		t.Fatalf("transmit %+v", e)
	}

	frame := clienttest.Silence(2)
	for range 10 {
		if err := alice.SendSpeech("a1", frame); err != nil {
			t.Fatal(err)
		}

		time.Sleep(20 * time.Millisecond)
	}

	if e := pb.awaitAll(t, "heard", "floor:taken")["heard"]; e.Call != in.Call {
		t.Fatalf("heard %+v", e)
	}

	var state struct {
		Registered bool        `json:"registered"`
		Calls      []callState `json:"calls"`
	}

	if err := json.Unmarshal([]byte(bob.State()), &state); err != nil {
		t.Fatal(err)
	}

	if !state.Registered || len(state.Calls) != 1 || state.Calls[0].ID != in.Call || state.Calls[0].Talker != "sip:alice@mcptt.example.com" {
		t.Fatalf("state %+v", state)
	}

	if got := bob.NextSpeech(in.Call); !bytes.Equal(got, frame) {
		t.Fatalf("bob plays % x, want % x", got, frame)
	}

	if err := alice.ReleasePTT("a1"); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "transmit", ""); e.On == nil || *e.On {
		t.Fatalf("transmit %+v after the release", e)
	}

	if err := alice.Leave("a1"); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "call", "ended"); e.Cause != "local" {
		t.Fatalf("ended %+v", e)
	}

	if err := alice.PressPTT("a1"); !errors.Is(err, errNoCall) {
		t.Fatalf("PressPTT of a call ended: %v", err)
	}

	if got := alice.NextSpeech("a1"); !bytes.Equal(got, noData) {
		t.Fatalf("speech of a call gone % x", got)
	}
}

// TS 24.379 clause 10.1.1.3.1.1
func TestRetryUnknown(t *testing.T) {
	saved := minBackoff
	minBackoff = 100 * time.Millisecond

	t.Cleanup(func() { minBackoff = saved })

	fast := func(s *settings) { s.t1 = 20 * time.Millisecond }

	addr, restart := restartableServer(t)
	alice, pa := session(t, addr, "alice", 2, fast)
	bob, pb := session(t, addr, "bob", 3, fast)

	restart()

	err := bob.currentUE().Reregister(t.Context())
	if err != nil && !errors.Is(err, transaction.ErrTimeout) && !errors.Is(err, transaction.ErrTransport) {
		t.Fatal(err)
	}

	if e := pb.await(t, "affiliation", ""); e.Status != 200 {
		t.Fatalf("bob's affiliation after his re-registration %+v", e)
	}

	if err := alice.Call("a1", "sip:fire@mcptt.example.com"); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "call", ""); e.Kind != "established" || e.Call != "a1" {
		t.Fatalf("call %+v, want a1 established", e)
	}

	pb.await(t, "call", "incoming")

	if err := alice.Leave("a1"); err != nil {
		t.Fatal(err)
	}

	pa.await(t, "call", "ended")
}

// TS 24.379 clause 6.3.8.1
func TestServerRestartEndsCalls(t *testing.T) {
	addr, restart := restartableServer(t)
	alice, pa := session(t, addr, "alice", 2)
	_, pb := session(t, addr, "bob", 3)

	if err := alice.Call("a1", "sip:fire@mcptt.example.com"); err != nil {
		t.Fatal(err)
	}

	pa.await(t, "call", "established")
	pb.await(t, "call", "established")

	restart()

	if e := pa.await(t, "call", "ended"); e.Cause != "remote" {
		t.Fatalf("alice's call ended %+v", e)
	}

	if e := pb.await(t, "call", "ended"); e.Cause != "remote" {
		t.Fatalf("bob's call ended %+v", e)
	}
}

// TS 24.229 clause 5.1.1.7
// RFC 3680 section 5.1
func TestDeregistrations(t *testing.T) {
	saved := minBackoff
	minBackoff = 100 * time.Millisecond

	t.Cleanup(func() { minBackoff = saved })

	addr := directServer(t)
	alice, pa := session(t, addr, "alice", 2)
	_, pb := session(t, addr, "bob", 3)

	alice.ueEvent(ue.Event{Deregistered: ue.DeregisteredProbation, RetryAfter: 0})

	if e := pa.await(t, "deregistered", ""); e.Reason != "probation" {
		t.Fatalf("deregistered %+v", e)
	}

	if e := pa.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration %+v after probation", e)
	}

	if err := alice.Call("a1", "sip:fire@mcptt.example.com"); err != nil {
		t.Fatal(err)
	}

	pa.await(t, "call", "established")
	pb.await(t, "call", "established")

	alice.ueEvent(ue.Event{Deregistered: ue.DeregisteredRejected})

	pa.await(t, "deregistered", "rejected")

	if e := pa.awaitAll(t, "call:ended", "stopped")["stopped"]; e.Reason != "rejected" {
		t.Fatalf("stopped %+v", e)
	}
}

// TS 24.229 clause 5.1.1.2
func TestSetNetwork(t *testing.T) {
	addr := directServer(t)
	alice, pa := session(t, addr, "alice", 2)

	if err := alice.SetNetwork("", "127.0.0.2", addr.String(), "3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=001010001000002"); err != nil {
		t.Fatal(err)
	}

	select {
	case e := <-pa.events:
		t.Fatalf("event %+v for another cell", e)
	case <-time.After(100 * time.Millisecond):
	}

	if err := alice.SetNetwork("", "127.0.0.4", addr.String(), ""); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration %+v from the new address", e)
	}

	if err := alice.SetNetwork("101", "127.0.0.4", addr.String(), ""); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration %+v on the new network", e)
	}
}

func TestEvents(t *testing.T) {
	addr := directServer(t)
	p := newPlatform()

	s, err := newSession(p, testSettings(addr, "alice", 2))
	if err != nil {
		t.Fatal(err)
	}

	stopped := make(chan struct{})

	p.onEvent = func(e event) {
		if e.Type == "affiliation" {
			go func() {
				s.Stop()
				close(stopped)
			}()
		}
	}

	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	if err := s.Start(); !errors.Is(err, errStarted) {
		t.Fatalf("second Start: %v", err)
	}

	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop from an event did not return")
	}

	e := p.await(t, "stopped", "")
	if e.Version != schemaVersion || e.Reason != "stop" {
		t.Fatalf("last event %+v", e)
	}

	if err := s.Start(); !errors.Is(err, errStopped) {
		t.Fatalf("Start after Stop: %v", err)
	}
}

func TestSettingsVersion(t *testing.T) {
	if _, err := NewSession(newPlatform(), `{"version": 2}`); err == nil {
		t.Fatal("settings of version 2 accepted")
	}
}

// TS 31.102 clause 7.1.2.1
func TestAuthenticate(t *testing.T) {
	p := newPlatform()
	u := uicc{p}

	res, ck, ik := bytes.Repeat([]byte{1}, 8), bytes.Repeat([]byte{2}, 16), bytes.Repeat([]byte{3}, 16)
	db := append(append(append(append([]byte{0xdb, 8}, res...), 16), ck...), append([]byte{16}, ik...)...)
	p.aka = append(db, 8, 9, 9, 9, 9, 9, 9, 9, 9)

	r, err := u.Authenticate(nil, nil)
	if err != nil || !bytes.Equal(r.RES, res) || !bytes.Equal(r.CK, ck) || !bytes.Equal(r.IK, ik) || r.AUTS != nil {
		t.Fatalf("DB: %+v, %v", r, err)
	}

	auts := bytes.Repeat([]byte{4}, 14)
	p.aka = append([]byte{0xdc, 14}, auts...)

	if r, err := u.Authenticate(nil, nil); err != nil || !bytes.Equal(r.AUTS, auts) {
		t.Fatalf("DC: %+v, %v", r, err)
	}

	p.aka = []byte{0x98, 0x62}

	if _, err := u.Authenticate(nil, nil); !errors.Is(err, ue.ErrMACFailure) {
		t.Fatalf("98 62: %v", err)
	}

	short := append(append([]byte{0xdb, 8}, res...), 8, 1, 2, 3, 4, 5, 6, 7, 8, 16)
	short = append(short, ik...)

	for _, bad := range [][]byte{{0xdb, 8, 1}, {0xdc, 13}, {0x6f, 0x00}, {}, short} {
		p.aka = bad
		if _, err := u.Authenticate(nil, nil); err == nil || errors.Is(err, ue.ErrMACFailure) {
			t.Errorf("% x: %v", bad, err)
		}
	}

	p.aka, p.akaErr = nil, errors.New("no ISIM")

	if _, err := u.Authenticate(nil, nil); err == nil || errors.Is(err, ue.ErrMACFailure) {
		t.Errorf("platform failure: %v", err)
	}
}

// TS 33.203 annex I
func TestSAJSON(t *testing.T) {
	set := ue.SASet{
		Local:     ue.Endpoint{Addr: netip.MustParseAddr("10.45.0.3"), PortC: 40000, PortS: 40001, SPIC: 1, SPIS: 2},
		Remote:    ue.Endpoint{Addr: netip.MustParseAddr("10.206.0.2"), PortC: 5064, PortS: 5063, SPIC: 3, SPIS: 4},
		Integrity: ue.HMACSHA196, Encryption: ue.EncryptionAESCBC,
	}
	keys := ue.Keys{IK: bytes.Repeat([]byte{0xab}, 16), CK: bytes.Repeat([]byte{0xcd}, 16)}

	s, err := setJSON(set, keys)
	if err != nil {
		t.Fatal(err)
	}

	var j saSetJSON
	if err := json.Unmarshal([]byte(s), &j); err != nil {
		t.Fatal(err)
	}

	if j.ID != "1-2" || j.IK != strings.Repeat("ab", 16)+"00000000" || j.CK != strings.Repeat("cd", 16) ||
		j.Remote.PortS != 5063 || j.Integrity != "hmac-sha-1-96" || j.Encryption != "aes-cbc" {
		t.Fatalf("SA set %s", s)
	}

	golden(t, "saset.json", []byte(s+"\n"))
}

func TestClock(t *testing.T) {
	p := newPlatform()
	c := newClock(p)

	fired := make(chan struct{}, 4)

	c.AfterFunc(time.Hour, func() { fired <- struct{}{} })

	var id int64

	p.mu.Lock()

	for k := range p.wakes {
		id = k
	}
	p.mu.Unlock()

	if id == 0 || id>>32 == 0 {
		t.Fatalf("alarm ID %x, want an epoch", id)
	}

	p.CancelWake(id)
	c.woken(id)
	c.woken(id)

	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("not fired")
	}

	p.mu.Lock()
	if len(p.awake) != 1 || p.awake[0] != awakeFor.Milliseconds() {
		t.Fatalf("kept awake %v", p.awake)
	}
	p.mu.Unlock()

	stopped := c.AfterFunc(2*time.Minute, func() { t.Error("a stopped timer fired") })
	if !stopped.Stop() {
		t.Fatal("not stopped")
	}

	other := newClock(p)
	other.AfterFunc(time.Hour, func() { t.Error("another clock's timer fired") })
	c.woken(other.epoch | 1)

	c.AfterFunc(time.Hour, func() { t.Error("a timer of a closed clock fired") })
	c.close()

	p.mu.Lock()
	if len(p.wakes) != 1 {
		t.Fatalf("alarms %v after close, want the other clock's only", p.wakes)
	}
	p.mu.Unlock()

	c.AfterFunc(time.Millisecond, func() { fired <- struct{}{} })

	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("a short timer did not fire")
	}

	if d := c.Now().Sub(c.base); d < 0 || d > time.Minute {
		t.Fatalf("clock at %s from its start", d)
	}
}

func TestLogLevels(t *testing.T) {
	p := newPlatform()
	h := newLogHandler(p, "warn")
	l := slog.New(h)

	l.Info("not this")
	l.Warn("this")
	l.Error("and this")

	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.logs) != 2 || p.logs[0] != 4 || p.logs[1] != 8 {
		t.Fatalf("levels %v", p.logs)
	}
}

// TS 24.229 clause 5.1.1.2.1
// RFC 5626 section 4.5
func TestRetryDelay(t *testing.T) {
	for failures, bound := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second} {
		for range 100 {
			if d := retryDelay(failures); d < bound/2 || d > bound {
				t.Fatalf("retryDelay(%d) %v, want in [%v, %v]", failures, d, bound/2, bound)
			}
		}
	}

	for failures := range 101 {
		bound := maxBackoff
		if failures < 6 {
			bound = min(maxBackoff, minBackoff<<failures)
		}

		if d := retryDelay(failures); d < bound/2 || d > bound {
			t.Fatalf("retryDelay(%d) %v, want in [%v, %v]", failures, d, bound/2, bound)
		}
	}

	for _, c := range []struct {
		value string
		want  time.Duration
		ok    bool
	}{
		{"120", 120 * time.Second, true},
		{"18000;duration=3600", 18000 * time.Second, true},
		{"120 (I'm in a meeting)", 120 * time.Second, true},
		{"soon", 0, false},
	} {
		res := &sip.Response{StatusCode: 480}
		res.Header = sip.Header{{Name: "Retry-After", Value: c.value}}

		if got, ok := retryAfter(&ue.ResponseError{Response: res}); got != c.want || ok != c.ok {
			t.Errorf("retryAfter(%q) %v %v, want %v %v", c.value, got, ok, c.want, c.ok)
		}
	}

	if _, ok := retryAfter(errors.New("timeout")); ok {
		t.Error("retryAfter of a timeout")
	}
}

// TS 24.229 clause 5.1.1.2.1
func TestRetryAfterRecovery(t *testing.T) {
	saved := minBackoff
	minBackoff = time.Minute

	t.Cleanup(func() { minBackoff = saved })

	held, stub := holdPort(t)
	addr := stub.LocalAddr().(*net.UDPAddr).AddrPort()

	answered := make(chan struct{}, 8)

	go func() {
		buf := make([]byte, 65535)

		for {
			n, from, err := stub.ReadFrom(buf)
			if err != nil {
				return
			}

			m, err := sip.Parse(buf[:n])
			req, ok := m.(*sip.Request)

			if err != nil || !ok || req.Method != "REGISTER" {
				continue
			}

			res := sip.NewResponse(req, 480, "Temporarily Unavailable")
			res.Header = append(res.Header, sip.Field{Name: "Retry-After", Value: "1"})
			_, _ = stub.WriteTo(res.Bytes(), from)

			answered <- struct{}{}
		}
	}()

	p := newPlatform()

	s, err := newSession(p, testSettings(addr, "alice", 2))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Stop)

	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("no REGISTER")
	}

	if e := p.await(t, "registration", ""); e.Registered || e.Error == "" {
		t.Fatalf("registration %+v, want the 480", e)
	}

	_ = stub.Close()
	_ = held.Close()
	start := time.Now()
	srv, _ := startDirect(t, addr)

	t.Cleanup(func() { _ = srv.Shutdown(t.Context()) })

	if e := p.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration %+v", e)
	}

	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("registered %v after the network back, want after the Retry-After", d)
	}
}

// TS 24.379 clause 10.1.1.4.2
func TestRetryNotAffiliated(t *testing.T) {
	srv, addr := startDirect(t, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 0))

	t.Cleanup(func() { _ = srv.Shutdown(t.Context()) })

	alice, pa := session(t, addr, "alice", 2)
	_, pb := session(t, addr, "bob", 3)

	id, err := sip.ParseURI("sip:alice@mcptt.example.com")
	if err != nil {
		t.Fatal(err)
	}

	srv.Participating().LogOff(context.Background(), srv.Agent().Layer().Clock().Now(), id, testSettings(addr, "alice", 2).ClientID)

	if err := alice.Call("a1", "sip:fire@mcptt.example.com"); err != nil {
		t.Fatal(err)
	}

	if e := pa.await(t, "affiliation", ""); e.Status != 200 {
		t.Fatalf("affiliation %+v", e)
	}

	if e := pa.await(t, "call", ""); e.Kind != "established" || e.Call != "a1" {
		t.Fatalf("call %+v, want a1 established", e)
	}

	pb.await(t, "call", "incoming")
}

func TestDefaultPSI(t *testing.T) {
	set := testSettings(netip.MustParseAddrPort("127.0.0.1:5060"), "alice", 2)
	set.ParticipatingPSI, set.HomeDomain = "", "ims.mnc001.mcc001.3gppnetwork.org"

	s, err := newSession(newPlatform(), set)
	if err != nil {
		t.Fatal(err)
	}

	if got := s.psi.String(); got != "sip:mcptt-participating@mcptt.ims.mnc001.mcc001.3gppnetwork.org" {
		t.Errorf("PSI %s", got)
	}
}

// TS 24.379 clause 7.2.2
// TS 24.379 clause 7.2.1A
// TS 33.180 clause 5.1.3.2.1
func TestSignIn(t *testing.T) {
	addr := directServer(t)
	p := newPlatform()

	set := testSettings(addr, "alice", 2)
	set.SignIn, set.MCPTTID = true, ""

	s, err := newSession(p, set)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Stop)

	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration without a token %+v", e)
	}

	alice := "sip:alice@mcptt.example.com"
	exp := time.Now().Add(time.Hour)

	if err := s.SignIn(alice, client.UnsignedToken("sip:bob@mcptt.example.com", set.ClientID, exp)); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "authorisation", ""); e.SignedIn || e.Status != 403 || !strings.HasPrefix(e.Warning, "101") {
		t.Fatalf("authorisation with another user's token %+v", e)
	}

	if err := s.SignIn(alice, client.UnsignedToken(alice, set.ClientID, exp)); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "authorisation", ""); !e.SignedIn || e.Status != 200 {
		t.Fatalf("authorisation %+v", e)
	}

	if e := p.await(t, "affiliation", ""); e.Status != 200 {
		t.Fatalf("affiliation %+v", e)
	}

	s.SetToken(client.UnsignedToken(alice, set.ClientID, exp.Add(time.Minute)))

	if e := p.await(t, "authorisation", ""); !e.SignedIn || e.Status != 200 {
		t.Fatalf("authorisation of the refreshed token %+v", e)
	}

	p.none(t, "affiliation")

	s.SignOut()

	if e := p.await(t, "authorisation", ""); e.SignedIn || e.Status != 200 {
		t.Fatalf("sign-out %+v", e)
	}

	if err := s.SignIn(alice, client.UnsignedToken(alice, set.ClientID, exp)); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "authorisation", ""); !e.SignedIn {
		t.Fatalf("authorisation again %+v", e)
	}

	if e := p.await(t, "affiliation", ""); e.Status != 200 {
		t.Fatalf("affiliation again %+v", e)
	}
}

func (p *platform) none(t *testing.T, typ string) {
	t.Helper()

	quiet := time.After(300 * time.Millisecond)

	for {
		select {
		case e := <-p.events:
			if e.Type == typ {
				t.Fatalf("unexpected %+v", e)
			}
		case <-quiet:
			return
		}
	}
}

func signInSession(t *testing.T) (*Session, *platform, settings) {
	t.Helper()

	addr := directServer(t)
	p := newPlatform()

	set := testSettings(addr, "alice", 2)
	set.SignIn, set.MCPTTID = true, ""

	s, err := newSession(p, set)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Stop)

	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "registration", ""); !e.Registered {
		t.Fatalf("registration without a token %+v", e)
	}

	return s, p, set
}

// TS 24.379 clause 7.2.2
func TestSignInRefused(t *testing.T) {
	s, p, set := signInSession(t)

	alice := "sip:alice@mcptt.example.com"
	exp := time.Now().Add(time.Hour)

	if err := s.SignIn(alice, client.UnsignedToken("sip:bob@mcptt.example.com", set.ClientID, exp)); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "authorisation", ""); e.SignedIn || e.Status != 403 {
		t.Fatalf("authorisation with another user's token %+v", e)
	}

	p.none(t, "affiliation")

	s.mu.Lock()
	id, token := s.set.MCPTTID, s.set.AccessToken
	s.mu.Unlock()

	c := s.currentClient()
	if s.signedIn() || id != "" || token != "" || len(c.RegisterBodies()) != 0 || c.MCPTTID().Host != "" {
		t.Fatalf("after the refusal: signed in %v, MCPTT ID %q %q, token %q, REGISTER bodies %d",
			s.signedIn(), id, c.MCPTTID(), token, len(c.RegisterBodies()))
	}

	s.SetToken(client.UnsignedToken(alice, set.ClientID, exp))
	p.none(t, "authorisation")

	if s.signedIn() || len(c.RegisterBodies()) != 0 {
		t.Fatal("a token refresh signed in a refused user")
	}
}

// TS 24.379 clause 9.2.1.2
func TestSwitchUnregistered(t *testing.T) {
	s, p, set := signInSession(t)

	alice := "sip:alice@mcptt.example.com"
	exp := time.Now().Add(time.Hour)

	if err := s.SignIn(alice, client.UnsignedToken(alice, set.ClientID, exp)); err != nil {
		t.Fatal(err)
	}

	if e := p.await(t, "affiliation", ""); e.Status != 200 {
		t.Fatalf("affiliation %+v", e)
	}

	s.mu.Lock()
	s.registered = false
	s.mu.Unlock()

	bob := "sip:bob@mcptt.example.com"
	if err := s.SignIn(bob, client.UnsignedToken(bob, set.ClientID, exp)); err != nil {
		t.Fatal(err)
	}

	c := s.currentClient()
	if c.MCPTTID().String() != bob {
		t.Fatalf("MCPTT ID %s", c.MCPTTID())
	}

	if err := c.Affiliate(context.Background(), nil, nil); !errors.Is(err, client.ErrNotPublished) {
		t.Errorf("the previous user's affiliation kept: %v", err)
	}
}

// TS 24.379 clause 7.2.2
// RFC 3261 section 20.33
func TestAuthorisedRetryAfter(t *testing.T) {
	var s Session

	res := &sip.Response{StatusCode: 500, Header: sip.Header{{Name: "Retry-After", Value: "5"}}}

	if e, ok := s.authorised(res, nil, true); ok || e.SignedIn || e.Status != 500 || e.RetryAfter != 5 {
		t.Errorf("500 with Retry-After: %+v %v", e, ok)
	}

	res = &sip.Response{StatusCode: 200, Header: sip.Header{{Name: "Retry-After", Value: "5"}}}

	if e, ok := s.authorised(res, nil, true); !ok || !e.SignedIn || e.RetryAfter != 0 {
		t.Errorf("200: %+v %v", e, ok)
	}
}
