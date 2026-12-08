package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/sipcapture"
)

type SIPMessages interface {
	ListSIPMessages(ctx context.Context, f db.SIPMessageFilter, page, perPage int) ([]db.SIPMessage, int, error)
	GetSIPMessage(ctx context.Context, id int64) (db.SIPMessage, error)
	ClearSIPMessages(ctx context.Context) (int64, error)
	SIPMessagesSize(ctx context.Context) (int64, error)
	RecorderStatus() sipcapture.Status
}

type SIPMessageResponse struct {
	ID         int64  `json:"id"`
	Timestamp  string `json:"timestamp"`
	Direction  string `json:"direction"`
	Role       string `json:"role"`
	Interface  string `json:"interface,omitempty"`
	Transport  string `json:"transport"`
	Local      string `json:"local"`
	Remote     string `json:"remote"`
	TrunkID    string `json:"trunk_id,omitempty"`
	TrunkName  string `json:"trunk_name,omitempty"`
	Method     string `json:"method"`
	Status     int    `json:"status,omitempty"`
	Reason     string `json:"reason,omitempty"`
	CallID     string `json:"call_id"`
	ICID       string `json:"icid,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
	RequestURI string `json:"request_uri,omitempty"`
	Asserted   string `json:"asserted,omitempty"`
	IMPI       string `json:"impi,omitempty"`
	Size       int    `json:"size"`
}

type SIPMessageDetail struct {
	SIPMessageResponse
	Raw string `json:"raw"`
}

type ListSIPMessagesResponse struct {
	Items      []SIPMessageResponse `json:"items"`
	Page       int                  `json:"page"`
	PerPage    int                  `json:"per_page"`
	TotalCount int                  `json:"total_count"`
}

type SIPMessageSettings struct {
	Enabled       bool `json:"enabled"`
	RetentionDays int  `json:"retention_days"`
	MaxSizeGB     int  `json:"max_size_gb"`
}

type SIPMessageNode struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type SIPMessageStatus struct {
	StoredBytes  int64  `json:"stored_bytes"`
	Throttled    bool   `json:"throttled"`
	DroppedTotal uint64 `json:"dropped_total"`
}

type SIPMessageSettingsResponse struct {
	SIPMessageSettings
	Node   SIPMessageNode   `json:"node"`
	Status SIPMessageStatus `json:"status"`
}

type ClearSIPMessagesResponse struct {
	Deleted int64 `json:"deleted"`
}

func ListSIPMessages(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, perPage, ok := pagination(w, r, cfg)
		if !ok {
			return
		}

		f, ok := sipMessageFilter(w, r, cfg)
		if !ok {
			return
		}

		msgs, total, err := cfg.SIPMessages.ListSIPMessages(r.Context(), f, page, perPage)
		if err != nil {
			writeError(r.Context(), w, http.StatusInternalServerError, "failed to list SIP messages", err, cfg.Logger)
			return
		}

		st := cfg.Settings.Get()
		resp := ListSIPMessagesResponse{
			Items: make([]SIPMessageResponse, 0, len(msgs)), Page: page, PerPage: perPage, TotalCount: total,
		}

		for _, m := range msgs {
			resp.Items = append(resp.Items, sipMessageResponse(m, st))
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "list_sip_messages", p.Email, fmt.Sprintf("Listed %d of %d SIP messages, page %d, filter %s",
			len(resp.Items), total, page, describeFilter(r)))
		writeResponse(r.Context(), w, resp, http.StatusOK, cfg.Logger)
	})
}

func GetSIPMessage(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			writeError(r.Context(), w, http.StatusNotFound, "SIP message not found", nil, cfg.Logger)
			return
		}

		m, err := cfg.SIPMessages.GetSIPMessage(r.Context(), id)

		switch {
		case errors.Is(err, db.ErrNotFound):
			writeError(r.Context(), w, http.StatusNotFound, "SIP message not found", nil, cfg.Logger)
			return
		case err != nil:
			writeError(r.Context(), w, http.StatusInternalServerError, "failed to get the SIP message", err, cfg.Logger)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "read_sip_message", p.Email, fmt.Sprintf("Read SIP message %d: %s %s, Call-ID %s, at the %s",
			m.ID, m.Direction, m.Method, m.CallID, m.Role))
		writeResponse(r.Context(), w, sipMessageDetail(m, cfg.Settings.Get()), http.StatusOK, cfg.Logger)
	})
}

func ClearSIPMessages(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := cfg.SIPMessages.ClearSIPMessages(r.Context())
		if err != nil {
			writeError(r.Context(), w, http.StatusInternalServerError, "failed to clear the SIP messages", err, cfg.Logger)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "clear_sip_messages", p.Email, fmt.Sprintf("Cleared %d SIP messages", n))
		writeResponse(r.Context(), w, ClearSIPMessagesResponse{Deleted: n}, http.StatusOK, cfg.Logger)
	})
}

func GetSIPMessageSettings(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(r.Context(), w, sipMessageSettings(r.Context(), cfg), http.StatusOK, cfg.Logger)
	})
}

func UpdateSIPMessageSettings(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params SIPMessageSettings
		if !decodeStrictly(w, r, &params, cfg.Logger) {
			return
		}

		before := cfg.Settings.Get().SIPMessages

		if err := cfg.Settings.UpdateSIPMessages(r.Context(), settings.SIPMessages{
			Enabled: params.Enabled, RetentionDays: params.RetentionDays, MaxSizeGB: params.MaxSizeGB,
		}); err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to update the SIP message settings", cfg.Logger)
			return
		}

		after := cfg.Settings.Get().SIPMessages

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "update_sip_message_settings", p.Email, fmt.Sprintf(
			"SIP message settings changed from enabled=%t retention_days=%d max_size_gb=%d to enabled=%t retention_days=%d max_size_gb=%d",
			before.Enabled, before.RetentionDays, before.MaxSizeGB, after.Enabled, after.RetentionDays, after.MaxSizeGB))
		writeResponse(r.Context(), w, sipMessageSettings(r.Context(), cfg), http.StatusOK, cfg.Logger)
	})
}

func sipMessageSettings(ctx context.Context, cfg Config) SIPMessageSettingsResponse {
	m := cfg.Settings.Get().SIPMessages
	resp := SIPMessageSettingsResponse{
		SIPMessageSettings: SIPMessageSettings{Enabled: m.Enabled, RetentionDays: m.RetentionDays, MaxSizeGB: m.MaxSizeGB},
	}

	if cfg.Cluster != nil {
		resp.Node = SIPMessageNode{ID: cfg.Cluster.ID(), Name: cfg.Cluster.DisplayName(ctx)}
	}

	if cfg.SIPMessages != nil {
		st := cfg.SIPMessages.RecorderStatus()
		resp.Status.Throttled, resp.Status.DroppedTotal = st.Throttled, st.Dropped

		if n, err := cfg.SIPMessages.SIPMessagesSize(ctx); err == nil {
			resp.Status.StoredBytes = n
		}
	}

	return resp
}

func sipMessageResponse(m db.SIPMessage, st settings.Settings) SIPMessageResponse {
	resp := SIPMessageResponse{
		ID: m.ID, Timestamp: m.Timestamp.UTC().Format(time.RFC3339Nano), Direction: string(m.Direction), Role: m.Role,
		Interface: m.Interface, Transport: m.Transport, Local: m.Local.String(), Remote: m.Remote.String(),
		TrunkID: m.TrunkID, Method: m.Method, Status: m.Status, Reason: m.Reason, CallID: m.CallID, ICID: m.ICID, From: m.From,
		To: m.To, RequestURI: m.RequestURI, Asserted: m.Asserted, IMPI: m.IMPI, Size: m.Size,
	}

	if t, ok := st.Trunk(m.TrunkID); ok && m.TrunkID != "" {
		resp.TrunkName = t.Name
	}

	return resp
}

func sipMessageDetail(m db.SIPMessage, st settings.Settings) SIPMessageDetail {
	return SIPMessageDetail{SIPMessageResponse: sipMessageResponse(m, st), Raw: string(m.Raw)}
}

var sipMessageQuery = []string{
	"start", "end", "call_id", "icid", "search", "method", "status", "role", "interface", "trunk", "direction",
}

func describeFilter(r *http.Request) string {
	q := r.URL.Query()

	var parts []string

	for _, name := range sipMessageQuery {
		if v := q.Get(name); v != "" {
			parts = append(parts, name+"="+strconv.Quote(v))
		}
	}

	if len(parts) == 0 {
		return "none"
	}

	return strings.Join(parts, " ")
}

func sipMessageFilter(w http.ResponseWriter, r *http.Request, cfg Config) (db.SIPMessageFilter, bool) {
	q := r.URL.Query()
	f := db.SIPMessageFilter{
		CallID: q.Get("call_id"), ICID: q.Get("icid"), Search: q.Get("search"), Method: q.Get("method"),
		Interface: q.Get("interface"), TrunkID: q.Get("trunk"),
	}

	fail := func(msg string) (db.SIPMessageFilter, bool) {
		writeError(r.Context(), w, http.StatusBadRequest, msg, nil, cfg.Logger)
		return db.SIPMessageFilter{}, false
	}

	for _, b := range []struct {
		name string
		t    *time.Time
	}{{"start", &f.Start}, {"end", &f.End}} {
		v := q.Get(b.name)
		if v == "" {
			continue
		}

		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return fail(b.name + " must be an RFC 3339 time")
		}

		if !time.Unix(0, t.UnixNano()).Equal(t) {
			return fail(b.name + " must be from 1678 to 2262")
		}

		*b.t = t
	}

	if !f.Start.IsZero() && !f.End.IsZero() && !f.End.After(f.Start) {
		return fail("end must be after start")
	}

	if v := q.Get("status"); v != "" {
		lo, hi, ok := statusRange(v)
		if !ok {
			return fail("status must be a SIP status code such as 486, or a class such as 4xx")
		}

		f.StatusMin, f.StatusMax = lo, hi
	}

	if v := q.Get("role"); v != "" {
		if !slices.Contains(sipcapture.Roles, v) {
			return fail("role must be one of " + strings.Join(sipcapture.Roles, ", "))
		}

		f.Role = v
	}

	switch v := db.SIPDirection(q.Get("direction")); v {
	case "", db.SIPReceived, db.SIPSent:
		f.Direction = v
	default:
		return fail("direction must be received or sent")
	}

	return f, true
}

// RFC 3261 section 7.2
func statusRange(v string) (int, int, bool) {
	if len(v) == 3 && strings.EqualFold(v[1:], "xx") && v[0] >= '1' && v[0] <= '6' {
		lo := int(v[0]-'0') * 100

		return lo, lo + 99, true
	}

	n, err := strconv.Atoi(v)
	if err != nil || n < 100 || n > 699 {
		return 0, 0, false
	}

	return n, n, true
}
