package db

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var sipT0 = time.Date(2026, 12, 7, 15, 4, 5, 123456789, time.UTC)

func sipMessage(at time.Time, callID string) SIPMessage {
	raw := []byte("MESSAGE sip:b@example.org SIP/2.0\r\nCall-ID: " + callID + "\r\n\r\n")

	return SIPMessage{
		Timestamp: at, Direction: SIPReceived, Role: "pcscf", Interface: "Gm", Transport: "udp",
		Local: netip.MustParseAddrPort("10.0.0.5:5060"), Remote: netip.MustParseAddrPort("10.45.0.3:5060"),
		Method: "MESSAGE", CallID: callID, ICID: "icid-" + callID, From: "sip:alice@example.org", To: "sip:b@example.org",
		RequestURI: "sip:b@example.org", IMPI: "alice@example.org", Size: len(raw), Raw: raw,
	}
}

func insertSIP(t *testing.T, d *DB, msgs ...SIPMessage) {
	t.Helper()

	if err := d.InsertSIPMessages(t.Context(), msgs); err != nil {
		t.Fatal(err)
	}
}

func TestSIPMessagesRoundTrip(t *testing.T) {
	d := openTestDB(t)

	want := sipMessage(sipT0, "c1")
	res := sipMessage(sipT0.Add(time.Millisecond), "c1")
	res.Direction, res.Method, res.Status, res.Reason, res.ICID, res.IMPI, res.TrunkID = SIPSent, "MESSAGE", 202, "Accepted", "", "", "trunk-1"
	insertSIP(t, d, want, res)

	got, total, err := d.ListSIPMessages(t.Context(), SIPMessageFilter{}, 1, 10)
	if err != nil || total != 2 || len(got) != 2 {
		t.Fatalf("ListSIPMessages = %d of %d, %v", len(got), total, err)
	}

	if got[0].Status != 202 || got[0].Reason != "Accepted" || got[0].TrunkID != "trunk-1" || got[0].ICID != "" || got[0].Raw != nil {
		t.Errorf("newest = %+v, want the 202 without its raw bytes", got[0])
	}

	one, err := d.GetSIPMessage(t.Context(), got[1].ID)
	if err != nil {
		t.Fatal(err)
	}

	want.ID = one.ID
	if one.Timestamp != want.Timestamp || one.Local != want.Local || one.Remote != want.Remote ||
		string(one.Raw) != string(want.Raw) || one.Interface != "Gm" || one.IMPI != want.IMPI || one.Status != 0 {
		t.Errorf("GetSIPMessage = %+v, want %+v", one, want)
	}

	if _, err := d.GetSIPMessage(t.Context(), 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetSIPMessage(999) = %v, want ErrNotFound", err)
	}
}

func TestSIPMessagesFilter(t *testing.T) {
	d := openTestDB(t)

	a := sipMessage(sipT0, "a")
	b := sipMessage(sipT0.Add(time.Minute), "b")
	b.Direction, b.Status, b.Role, b.Interface, b.TrunkID, b.IMPI, b.From = SIPSent, 486, "ibcf", "", "t1", "", "tel:+15145550199"
	c := sipMessage(sipT0.Add(2*time.Minute), "c")
	c.Method = "INVITE"
	insertSIP(t, d, a, b, c)

	for _, tc := range []struct {
		name string
		f    SIPMessageFilter
		want []string
	}{
		{"all", SIPMessageFilter{}, []string{"c", "b", "a"}},
		{"window", SIPMessageFilter{Start: sipT0.Add(time.Second), End: sipT0.Add(2 * time.Minute)}, []string{"b"}},
		{"call", SIPMessageFilter{CallID: "a"}, []string{"a"}},
		{"icid", SIPMessageFilter{ICID: "icid-c"}, []string{"c"}},
		{"search impi", SIPMessageFilter{Search: "alice"}, []string{"c", "a"}},
		{"search number", SIPMessageFilter{Search: "5550199"}, []string{"b"}},
		{"search like escaped", SIPMessageFilter{Search: "%"}, nil},
		{"method", SIPMessageFilter{Method: "invite"}, []string{"c"}},
		{"status class", SIPMessageFilter{StatusMin: 400, StatusMax: 499}, []string{"b"}},
		{"role", SIPMessageFilter{Role: "ibcf"}, []string{"b"}},
		{"interface", SIPMessageFilter{Interface: "Gm"}, []string{"c", "a"}},
		{"trunk", SIPMessageFilter{TrunkID: "t1"}, []string{"b"}},
		{"direction", SIPMessageFilter{Direction: SIPReceived}, []string{"c", "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, total, err := d.ListSIPMessages(t.Context(), tc.f, 1, 10)
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for _, m := range got {
				ids = append(ids, m.CallID)
			}

			if strings.Join(ids, ",") != strings.Join(tc.want, ",") || total != len(tc.want) {
				t.Errorf("got %v (total %d), want %v", ids, total, tc.want)
			}
		})
	}
}

func TestSIPMessagesPaging(t *testing.T) {
	d := openTestDB(t)

	for i := range 5 {
		insertSIP(t, d, sipMessage(sipT0.Add(time.Duration(i)*time.Second), string(rune('a'+i))))
	}

	got, total, err := d.ListSIPMessages(t.Context(), SIPMessageFilter{}, 2, 2)
	if err != nil || total != 5 || len(got) != 2 || got[0].CallID != "c" || got[1].CallID != "b" {
		t.Fatalf("page 2 = %+v of %d, %v", got, total, err)
	}
}

func TestSIPMessagesPruneByAge(t *testing.T) {
	d := openTestDB(t)

	insertSIP(t, d, sipMessage(sipT0, "old"), sipMessage(sipT0.Add(time.Hour), "new"))

	n, err := d.PruneSIPMessages(t.Context(), sipT0.Add(time.Minute), 0)
	if err != nil || n != 1 {
		t.Fatalf("PruneSIPMessages = %d, %v, want 1", n, err)
	}

	got, _, _ := d.ListSIPMessages(t.Context(), SIPMessageFilter{}, 1, 10)
	if len(got) != 1 || got[0].CallID != "new" {
		t.Errorf("left %+v, want the new message only", got)
	}

	assertSIPBodies(t, d, 1)
}

func assertSIPBodies(t *testing.T, d *DB, want int) {
	t.Helper()

	var n int
	if err := d.sipMessages.reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sip_message_bodies`).Scan(&n); err != nil || n != want {
		t.Errorf("bodies = %d, %v, want %d", n, err, want)
	}
}

func TestSIPMessagesPruneBySize(t *testing.T) {
	d := openTestDB(t)

	body := strings.Repeat("x", 4000)

	var batch []SIPMessage

	for i := range 3000 {
		m := sipMessage(sipT0.Add(time.Duration(i)*time.Millisecond), "c")
		m.Raw = []byte(body)
		batch = append(batch, m)
	}

	insertSIP(t, d, batch...)

	before, err := d.SIPMessagesSize(t.Context())
	if err != nil || before < 10<<20 {
		t.Fatalf("size = %d, %v, want over 10 MiB", before, err)
	}

	const limit = 4 << 20

	n, err := d.PruneSIPMessages(t.Context(), sipT0.Add(-time.Hour), limit)
	if err != nil || n == 0 {
		t.Fatalf("PruneSIPMessages = %d, %v", n, err)
	}

	pages, _, size, err := d.sipMessages.pages(t.Context())
	if err != nil || pages*size > limit {
		t.Errorf("database after prune = %d bytes, %v, want at most %d", pages*size, err, limit)
	}

	got, total, err := d.ListSIPMessages(t.Context(), SIPMessageFilter{}, 1, 1)
	if err != nil || total == 0 || total != 3000-int(n) || !got[0].Timestamp.Equal(sipT0.Add(2999*time.Millisecond)) {
		t.Errorf("kept %d (newest %v), %v, want the newest messages", total, got, err)
	}

	assertSIPBodies(t, d, total)
}

func TestSIPMessagesClear(t *testing.T) {
	d := openTestDB(t)

	insertSIP(t, d, sipMessage(sipT0, "a"), sipMessage(sipT0, "b"))

	n, err := d.ClearSIPMessages(t.Context())
	if err != nil || n != 2 {
		t.Fatalf("ClearSIPMessages = %d, %v, want 2", n, err)
	}

	if _, total, err := d.ListSIPMessages(t.Context(), SIPMessageFilter{}, 1, 10); err != nil || total != 0 {
		t.Errorf("after clear: %d, %v", total, err)
	}

	insertSIP(t, d, sipMessage(sipT0, "c"))

	if _, total, _ := d.ListSIPMessages(t.Context(), SIPMessageFilter{}, 1, 10); total != 1 {
		t.Errorf("insert after clear: %d messages, want 1", total)
	}
}

func TestSIPMessagesCorruptFileReplaced(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, sipMessagesFile), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := openSIPMessages(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = s.close() })

	var n int
	if err := s.reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sip_messages`).Scan(&n); err != nil || n != 0 {
		t.Errorf("fresh store: %d, %v", n, err)
	}
}
