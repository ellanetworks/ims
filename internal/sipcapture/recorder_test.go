package sipcapture

import (
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
)

type fakeStore struct {
	mu       sync.Mutex
	msgs     []db.SIPMessage
	before   time.Time
	maxBytes int64
	pruned   chan struct{}
}

func (f *fakeStore) InsertSIPMessages(_ context.Context, msgs []db.SIPMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.msgs = append(f.msgs, msgs...)

	return nil
}

func (f *fakeStore) PruneSIPMessages(_ context.Context, before time.Time, maxBytes int64) (int64, error) {
	f.mu.Lock()
	f.before, f.maxBytes = before, maxBytes
	f.mu.Unlock()

	select {
	case f.pruned <- struct{}{}:
	default:
	}

	return 0, nil
}

func (f *fakeStore) SIPMessagesSize(context.Context) (int64, error) { return 0, nil }

func (f *fakeStore) recorded() []db.SIPMessage {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]db.SIPMessage(nil), f.msgs...)
}

var (
	t0     = time.Date(2026, 12, 7, 15, 4, 5, 0, time.UTC)
	pcscf  = netip.MustParseAddrPort("10.0.0.5:5060")
	ibcf   = netip.MustParseAddrPort("10.0.0.5:5090")
	ue     = netip.MustParseAddrPort("10.45.0.3:5060")
	peer   = netip.MustParseAddrPort("10.0.0.6:5080")
	trunkA = netip.MustParseAddrPort("203.0.113.9:5060")
)

const register = "REGISTER sip:ims.example.org SIP/2.0\r\n" +
	"Via: SIP/2.0/UDP 10.45.0.3:5060;branch=z9hG4bK1\r\n" +
	"From: <sip:alice@ims.example.org>;tag=1\r\nTo: <sip:alice@ims.example.org>\r\n" +
	"Call-ID: reg1\r\nCSeq: 2 REGISTER\r\nMax-Forwards: 70\r\n" +
	"Authorization: Digest username=\"alice@ims.example.org\", realm=\"ims.example.org\", nonce=\"n\", " +
	"uri=\"sip:ims.example.org\", response=\"r\"\r\n" +
	"P-Charging-Vector: icid-value=abc123\r\nContent-Length: 0\r\n\r\n"

const ringing = "SIP/2.0 180 Ringing\r\n" +
	"Via: SIP/2.0/UDP 10.0.0.5:5090;branch=z9hG4bK2\r\n" +
	"From: <sip:alice@ims.example.org>;tag=1\r\nTo: <tel:+15145550100>;tag=2\r\n" +
	"Call-ID: inv1\r\nCSeq: 1 INVITE\r\nP-Asserted-Identity: <tel:+15145550100>\r\nContent-Length: 0\r\n\r\n"

func newRecorder(t *testing.T, store *fakeStore, queue int) *Recorder {
	t.Helper()

	return New(Config{
		Store: store, QueueSize: queue, BatchSize: 1, FlushInterval: time.Hour, PruneInterval: time.Hour,
		Now: func() time.Time { return t0 },
		Trunk: func(f sip.Flow) string {
			if f.Remote == trunkA {
				return "trunk-a"
			}

			return ""
		},
	})
}

func run(t *testing.T, r *Recorder) func() {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		r.Run(ctx)
		close(done)
	}()

	return func() {
		cancel()
		<-done
	}
}

func TestRecordsBoundaryMessages(t *testing.T) {
	store := &fakeStore{}
	r := newRecorder(t, store, 16)
	stop := run(t, r)

	raw := []byte(register)
	r.Capture(RolePCSCF, sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}, false, raw)
	copy(raw, "XXXXXXXX")
	r.Capture(RoleIBCF, sip.Flow{Transport: sip.TCP, Local: ibcf, Remote: trunkA}, true, []byte(ringing))
	stop()

	got := store.recorded()
	if len(got) != 2 {
		t.Fatalf("recorded %d messages, want 2", len(got))
	}

	reg := got[0]
	if reg.Role != RolePCSCF || reg.Interface != "Gm" || reg.Direction != db.SIPReceived || reg.Transport != "udp" ||
		reg.Method != "REGISTER" || reg.Status != 0 || reg.CallID != "reg1" || reg.ICID != "abc123" ||
		reg.IMPI != "alice@ims.example.org" || reg.From != "sip:alice@ims.example.org" ||
		reg.RequestURI != "sip:ims.example.org" || reg.Remote != ue || !reg.Timestamp.Equal(t0) ||
		string(reg.Raw) != register || reg.Size != len(register) {
		t.Errorf("REGISTER recorded as %+v", reg)
	}

	res := got[1]
	if res.Role != RoleIBCF || res.Interface != "" || res.Direction != db.SIPSent || res.Transport != "tcp" ||
		res.Method != "INVITE" || res.Status != 180 || res.Reason != "Ringing" || res.TrunkID != "trunk-a" || res.Asserted != "tel:+15145550100" ||
		res.To != "tel:+15145550100" || res.IMPI != "" {
		t.Errorf("180 recorded as %+v", res)
	}
}

func TestSkipsInternalAndUnknown(t *testing.T) {
	store := &fakeStore{}
	r := newRecorder(t, store, 16)
	r.SetInternal([]netip.Addr{peer.Addr()})
	stop := run(t, r)

	r.Capture(RolePCSCF, sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: peer}, true, []byte(register))
	r.Capture("", sip.Flow{Transport: sip.UDP, Local: netip.MustParseAddrPort("10.0.0.5:9999"), Remote: ue}, false,
		[]byte(register))
	r.Capture(RolePCSCF, sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}, false, []byte("not SIP"))
	stop()

	if got := store.recorded(); len(got) != 0 {
		t.Errorf("recorded %+v, want nothing", got)
	}
}

func TestDisabled(t *testing.T) {
	store := &fakeStore{}
	r := newRecorder(t, store, 16)
	r.Apply(settings.SIPMessages{Enabled: false, RetentionDays: 1, MaxSizeGB: 1})
	stop := run(t, r)

	r.Capture(RolePCSCF, sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}, false, []byte(register))
	stop()

	if got := store.recorded(); len(got) != 0 {
		t.Errorf("recorded %d messages while disabled", len(got))
	}
}

func TestThrottled(t *testing.T) {
	store := &fakeStore{}
	r := newRecorder(t, store, 1)

	f := sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}
	for range 3 {
		r.Capture(RolePCSCF, f, false, []byte(register))
	}

	if s := r.Status(); !s.Throttled || s.Dropped != 2 {
		t.Fatalf("status = %+v, want throttled with 2 dropped", s)
	}

	r.settle()

	if !r.Status().Throttled {
		t.Fatal("throttle cleared in the interval that dropped")
	}

	r.settle()

	if s := r.Status(); s.Throttled || s.Dropped != 2 {
		t.Errorf("status = %+v, want no longer throttled after a quiet interval", s)
	}
}

func TestPrunesWithLimits(t *testing.T) {
	store := &fakeStore{pruned: make(chan struct{}, 1)}
	r := newRecorder(t, store, 16)
	r.Apply(settings.SIPMessages{Enabled: true, RetentionDays: 3, MaxSizeGB: 2})
	stop := run(t, r)

	<-store.pruned
	stop()

	store.mu.Lock()
	defer store.mu.Unlock()

	if !store.before.Equal(t0.Add(-72*time.Hour)) || store.maxBytes != 2<<30 {
		t.Errorf("pruned before %v with %d bytes, want 3 days and 2 GiB", store.before, store.maxBytes)
	}
}

func TestCaptureDoesNotAllocateWhenSkipped(t *testing.T) {
	r := newRecorder(t, &fakeStore{}, 16)
	r.SetInternal([]netip.Addr{peer.Addr()})

	raw := []byte(register)
	internal := sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: peer}

	if n := testing.AllocsPerRun(100, func() { r.Capture(RolePCSCF, internal, true, raw) }); n != 0 {
		t.Errorf("internal message: %v allocations, want 0", n)
	}

	r.Apply(settings.SIPMessages{Enabled: false, RetentionDays: 1, MaxSizeGB: 1})

	external := sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}

	if n := testing.AllocsPerRun(100, func() { r.Capture(RolePCSCF, external, false, raw) }); n != 0 {
		t.Errorf("disabled: %v allocations, want 0", n)
	}
}

func TestFirstPruneUsesStoredSettings(t *testing.T) {
	store := &fakeStore{pruned: make(chan struct{}, 1)}

	var stored atomic.Pointer[settings.SIPMessages]

	r := New(Config{
		Store: store, BatchSize: 1, FlushInterval: time.Hour, PruneInterval: time.Hour,
		Now: func() time.Time { return t0 },
		Settings: func() settings.SIPMessages {
			if s := stored.Load(); s != nil {
				return *s
			}

			return settings.DefaultSIPMessages()
		},
	})
	stored.Store(&settings.SIPMessages{Enabled: true, RetentionDays: 30, MaxSizeGB: 100})

	stop := run(t, r)

	<-store.pruned
	stop()

	store.mu.Lock()
	defer store.mu.Unlock()

	if !store.before.Equal(t0.Add(-30*24*time.Hour)) || store.maxBytes != 100<<30 {
		t.Errorf("first prune before %v with %d bytes, want 30 days and 100 GiB", store.before, store.maxBytes)
	}
}
