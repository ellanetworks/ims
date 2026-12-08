package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/sipcapture"
)

var sipT0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

const sipInviteBody = "--b1\r\nContent-Type: application/sdp\r\n\r\nv=0\r\n" +
	"--b1\r\nContent-Type: text/plain\r\n\r\nhello\r\n--b1--\r\n"

var sipInvite = "INVITE sip:bob@example.org SIP/2.0\r\n" +
	"Via: SIP/2.0/UDP 10.45.0.3:5060;branch=z9hG4bK1\r\n" +
	"From: <sip:alice@example.org>;tag=1\r\nTo: <sip:bob@example.org>\r\n" +
	"Call-ID: call-1\r\nCSeq: 1 INVITE\r\nMax-Forwards: 70\r\n" +
	"Content-Type: multipart/mixed;boundary=b1\r\nContent-Length: " + strconv.Itoa(len(sipInviteBody)) + "\r\n\r\n" +
	sipInviteBody

type sipMessagesFake struct {
	*db.DB
	status sipcapture.Status
}

func (f sipMessagesFake) RecorderStatus() sipcapture.Status { return f.status }

type sipMessagesAPI struct {
	handler http.Handler
	store   *db.DB
	logs    bytes.Buffer
	ids     map[string]int64
}

func newSIPMessagesAPI(t *testing.T) *sipMessagesAPI {
	t.Helper()

	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "ims.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = d.Close() })

	for v := d.Schema() + 1; v <= db.SchemaVersion(); v++ {
		if err := d.Migrate(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}

	local, ue := netip.MustParseAddrPort("10.0.0.5:5060"), netip.MustParseAddrPort("10.45.0.3:5060")
	trunk := netip.MustParseAddrPort("203.0.113.9:5060")

	invite := db.SIPMessage{
		Timestamp: sipT0, Direction: db.SIPReceived, Role: "pcscf", Interface: "Gm", Transport: "udp", Local: local,
		Remote: ue, Method: "INVITE", CallID: "call-1", From: "sip:alice@example.org", To: "sip:bob@example.org",
		RequestURI: "sip:bob@example.org", IMPI: "alice@example.org", Size: len(sipInvite), Raw: []byte(sipInvite),
	}
	busy := db.SIPMessage{
		Timestamp: sipT0.Add(time.Second), Direction: db.SIPSent, Role: "ibcf", Transport: "tcp", Local: local,
		Remote: trunk, TrunkID: "trunk-1", Method: "INVITE", Status: 486, Reason: "Busy Here", CallID: "call-2", Size: 3, Raw: []byte("486"),
	}
	options := db.SIPMessage{
		Timestamp: sipT0.Add(2 * time.Second), Direction: db.SIPSent, Role: "ibcf", Transport: "tcp", Local: local,
		Remote: trunk, TrunkID: "trunk-1", Method: "OPTIONS", CallID: "call-3", Size: 3, Raw: []byte("OPT"),
	}

	if err := d.InsertSIPMessages(t.Context(), []db.SIPMessage{invite, busy, options}); err != nil {
		t.Fatal(err)
	}

	msgs, _, err := d.ListSIPMessages(t.Context(), db.SIPMessageFilter{}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}

	a := &sipMessagesAPI{store: d, ids: map[string]int64{}}
	for _, m := range msgs {
		a.ids[m.CallID] = m.ID
	}

	a.handler = testHandler(t, Config{
		Settings:    newFakeSettings(),
		SIPMessages: sipMessagesFake{DB: d, status: sipcapture.Status{Throttled: true, Dropped: 7}},
		Logger:      slog.New(slog.NewJSONHandler(&a.logs, nil)),
	})

	return a
}

func (a *sipMessagesAPI) serve(t *testing.T, method, path, body string) (int, []byte) {
	t.Helper()

	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))

	return rec.Code, rec.Body.Bytes()
}

func (a *sipMessagesAPI) audits(t *testing.T, action string) []string {
	t.Helper()

	var out []string

	for line := range strings.Lines(a.logs.String()) {
		var e struct{ Msg, Action, Actor, Details string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}

		if e.Msg == "audit event" && e.Action == action {
			out = append(out, e.Actor+": "+e.Details)
		}
	}

	return out
}

func TestListSIPMessages(t *testing.T) {
	a := newSIPMessagesAPI(t)
	invite, busy, options := a.ids["call-1"], a.ids["call-2"], a.ids["call-3"]

	tests := []struct {
		query string
		want  []int64
		total int
	}{
		{"", []int64{options, busy, invite}, 3},
		{"?call_id=call-2", []int64{busy}, 1},
		{"?search=alice", []int64{invite}, 1},
		{"?search=call-2", []int64{busy}, 1},
		{"?method=options", []int64{options}, 1},
		{"?status=4xx", []int64{busy}, 1},
		{"?status=486", []int64{busy}, 1},
		{"?status=487", nil, 0},
		{"?role=ibcf", []int64{options, busy}, 2},
		{"?interface=Gm", []int64{invite}, 1},
		{"?trunk=trunk-1&direction=sent", []int64{options, busy}, 2},
		{"?direction=received", []int64{invite}, 1},
		{
			"?start=" + sipT0.Add(time.Second).Format(time.RFC3339) + "&end=" + sipT0.Add(2*time.Second).Format(time.RFC3339),
			[]int64{busy},
			1,
		},
		{"?per_page=1&page=2", []int64{busy}, 3},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			code, body := a.serve(t, http.MethodGet, "/api/v1/sip-messages"+tt.query, "")
			if code != http.StatusOK {
				t.Fatalf("status %d: %s", code, body)
			}

			resp := decodeResult[ListSIPMessagesResponse](t, body)

			var got []int64
			for _, it := range resp.Items {
				got = append(got, it.ID)
			}

			if !reflect.DeepEqual(got, tt.want) || resp.TotalCount != tt.total {
				t.Fatalf("messages %v of %d, want %v of %d", got, resp.TotalCount, tt.want, tt.total)
			}

			for _, it := range resp.Items {
				if it.ID == busy && it.Reason != "Busy Here" {
					t.Errorf("486 reason = %q", it.Reason)
				}
			}
		})
	}

	events := a.audits(t, "list_sip_messages")
	if len(events) != len(tests) || !strings.Contains(events[1], `call_id="call-2"`) ||
		!strings.HasPrefix(events[0], "admin@example.com: Listed 3 of 3 SIP messages, page 1, filter none") {
		t.Errorf("audit events = %q", events)
	}
}

func TestListSIPMessagesRejected(t *testing.T) {
	a := newSIPMessagesAPI(t)

	for query, want := range map[string]string{
		"?start=yesterday":                                     "start must be an RFC 3339 time",
		"?end=9999-01-01T00:00:00Z":                            "end must be from 1678 to 2262",
		"?start=2026-12-07T12:00:00Z&end=2026-12-07T12:00:00Z": "end must be after start",
		"?status=7xx":                                          "status must be a SIP status code such as 486, or a class such as 4xx",
		"?status=99":                                           "status must be a SIP status code such as 486, or a class such as 4xx",
		"?role=ecscf":                                          "role must be one of pcscf, icscf, scscf, ibcf",
		"?direction=both":                                      "direction must be received or sent",
		"?per_page=101":                                        "per_page must be an integer between 1 and 100",
	} {
		code, body := a.serve(t, http.MethodGet, "/api/v1/sip-messages"+query, "")
		if code != http.StatusBadRequest || decodeError(t, body) != want {
			t.Errorf("%s = %d %s, want 400 %q", query, code, body, want)
		}
	}

	if events := a.audits(t, "list_sip_messages"); len(events) != 0 {
		t.Errorf("audit events for rejected requests = %q", events)
	}
}

func TestGetSIPMessage(t *testing.T) {
	a := newSIPMessagesAPI(t)
	id := a.ids["call-1"]

	code, body := a.serve(t, http.MethodGet, "/api/v1/sip-messages/"+strconv.FormatInt(id, 10), "")
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}

	d := decodeResult[SIPMessageDetail](t, body)
	if d.Raw != sipInvite || d.Interface != "Gm" || d.Timestamp != "2026-12-07T12:00:00Z" || d.Remote != "10.45.0.3:5060" {
		t.Errorf("detail = %+v", d)
	}

	if events := a.audits(t, "read_sip_message"); len(events) != 1 ||
		events[0] != "admin@example.com: Read SIP message "+strconv.FormatInt(id, 10)+": received INVITE, Call-ID call-1, at the pcscf" {
		t.Errorf("audit events = %q", events)
	}

	for _, path := range []string{"/api/v1/sip-messages/999", "/api/v1/sip-messages/0", "/api/v1/sip-messages/x"} {
		if code, body := a.serve(t, http.MethodGet, path, ""); code != http.StatusNotFound {
			t.Errorf("GET %s = %d %s, want 404", path, code, body)
		}
	}

	if events := a.audits(t, "read_sip_message"); len(events) != 1 {
		t.Errorf("audit events after not found = %q", events)
	}
}

func TestClearSIPMessages(t *testing.T) {
	a := newSIPMessagesAPI(t)

	code, body := a.serve(t, http.MethodDelete, "/api/v1/sip-messages", "")
	if code != http.StatusOK || decodeResult[ClearSIPMessagesResponse](t, body).Deleted != 3 {
		t.Fatalf("DELETE = %d %s, want 3 deleted", code, body)
	}

	if _, total, err := a.store.ListSIPMessages(t.Context(), db.SIPMessageFilter{}, 1, 10); err != nil || total != 0 {
		t.Errorf("after clear: %d, %v", total, err)
	}

	if events := a.audits(t, "clear_sip_messages"); len(events) != 1 || events[0] != "admin@example.com: Cleared 3 SIP messages" {
		t.Errorf("audit events = %q", events)
	}
}

func TestSIPMessageSettings(t *testing.T) {
	a := newSIPMessagesAPI(t)

	code, body := a.serve(t, http.MethodGet, "/api/v1/sip-messages/settings", "")
	if code != http.StatusOK {
		t.Fatalf("GET = %d %s", code, body)
	}

	got := decodeResult[SIPMessageSettingsResponse](t, body)
	if got.SIPMessageSettings != (SIPMessageSettings{Enabled: true, RetentionDays: 1, MaxSizeGB: 10}) ||
		!got.Status.Throttled || got.Status.DroppedTotal != 7 || got.Status.StoredBytes <= 0 {
		t.Errorf("GET = %+v", got)
	}

	code, body = a.serve(t, http.MethodPut, "/api/v1/sip-messages/settings",
		`{"enabled": false, "retention_days": 7, "max_size_gb": 20}`)
	if code != http.StatusOK {
		t.Fatalf("PUT = %d %s", code, body)
	}

	got = decodeResult[SIPMessageSettingsResponse](t, body)
	if got.SIPMessageSettings != (SIPMessageSettings{Enabled: false, RetentionDays: 7, MaxSizeGB: 20}) {
		t.Errorf("PUT = %+v", got.SIPMessageSettings)
	}

	want := "admin@example.com: SIP message settings changed from enabled=true retention_days=1 max_size_gb=10 " +
		"to enabled=false retention_days=7 max_size_gb=20"
	if events := a.audits(t, "update_sip_message_settings"); len(events) != 1 || events[0] != want {
		t.Errorf("audit events = %q", events)
	}

	for body, want := range map[string]string{
		`{"enabled": true, "retention_days": 0, "max_size_gb": 10}`:        "SIP message retention must be 1 to 365 days",
		`{"enabled": true, "retention_days": 1, "max_size_gb": 1001}`:      "",
		`{"enabled": true, "retention_days": 1, "max_size_gb": 1, "x": 1}`: "",
	} {
		code, resp := a.serve(t, http.MethodPut, "/api/v1/sip-messages/settings", body)
		if code != http.StatusBadRequest || (want != "" && decodeError(t, resp) != want) {
			t.Errorf("PUT %s = %d %s, want 400 %q", body, code, resp, want)
		}
	}
}
