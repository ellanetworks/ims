package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	mcpttsettings "github.com/ellanetworks/ims/internal/mcptt/settings"
)

// TS 24.481 clause 7.2
type MCPTTGroup struct {
	GroupID                 string        `json:"group_id"`
	DisplayName             string        `json:"display_name"`
	HangTimerMS             *int64        `json:"hang_timer_ms,omitempty"`
	MaximumDurationMS       int64         `json:"maximum_duration_ms"`
	ReleaseOnInitiatorLeave bool          `json:"release_on_initiator_leave"`
	AllowEmergencyCall      bool          `json:"allow_emergency_call"`
	Members                 []MCPTTMember `json:"members"`
	Emergency               bool          `json:"emergency"`
	EmergencyBy             []string      `json:"emergency_by,omitempty"`
	EmergencyUntil          *string       `json:"emergency_until,omitempty"`
}

type MCPTTMember struct {
	MCPTTID             string `json:"mcptt_id"`
	RecvOnly            bool   `json:"recvonly"`
	ImplicitAffiliation *bool  `json:"implicit_affiliation,omitempty"`
}

type MCPTTGroups struct {
	Items      []MCPTTGroup `json:"items"`
	Page       int          `json:"page"`
	PerPage    int          `json:"per_page"`
	TotalCount int          `json:"total_count"`
}

func ListMCPTTGroups(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, perPage, ok := pagination(w, r, cfg)
		if !ok {
			return
		}

		s := cfg.MCPTT.Get()
		resp := MCPTTGroups{Items: []MCPTTGroup{}, Page: page, PerPage: perPage, TotalCount: len(s.Groups)}

		ctx, cancel := context.WithTimeout(r.Context(), mcpttStateTimeout)
		defer cancel()

		for _, g := range paged(s.Groups, page, perPage) {
			item := mcpttGroupResponse(g, s)
			if !withEmergency(ctx, w, cfg, &item) {
				return
			}

			resp.Items = append(resp.Items, item)
		}

		writeResponse(r.Context(), w, resp, http.StatusOK, cfg.Logger)
	})
}

func GetMCPTTGroup(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := cfg.MCPTT.Get()

		i := s.GroupIndex(r.PathValue("group_id"))
		if i < 0 {
			writeError(r.Context(), w, http.StatusNotFound, "group not found", nil, cfg.Logger)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), mcpttStateTimeout)
		defer cancel()

		resp := mcpttGroupResponse(s.Groups[i], s)
		if !withEmergency(ctx, w, cfg, &resp) {
			return
		}

		writeResponse(r.Context(), w, resp, http.StatusOK, cfg.Logger)
	})
}

func withEmergency(ctx context.Context, w http.ResponseWriter, cfg Config, g *MCPTTGroup) bool {
	if cfg.MCPTTState == nil {
		return true
	}

	p, err := cfg.MCPTTState.GroupPriority(ctx, g.GroupID)
	if err != nil {
		writeError(ctx, w, http.StatusServiceUnavailable, "MCPTT is unavailable", err, cfg.Logger)
		return false
	}

	if p.Emergency {
		g.Emergency, g.EmergencyBy, g.EmergencyUntil = true, p.EmergencyBy, optionalTime(p.Until)
	}

	return true
}

func CreateMCPTTGroup(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p MCPTTGroup
		if !decodeStrictly(w, r, &p, cfg.Logger) {
			return
		}

		g, problem := mcpttGroupSettings(p)
		if problem != "" {
			invalidMCPTT(r.Context(), w, problem, cfg.Logger)
			return
		}

		g, err := cfg.MCPTT.CreateGroup(r.Context(), g, mcpttImplicit(p.Members))
		if err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to create the group", mcpttField, cfg.Logger)
			return
		}

		w.Header().Set("Location", "/api/v1/mcptt/groups/"+url.PathEscape(g.URI))
		writeResponse(r.Context(), w, mcpttGroupResponse(g, cfg.MCPTT.Get()), http.StatusCreated, cfg.Logger)
	})
}

func UpdateMCPTTGroup(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("group_id")

		var p MCPTTGroup
		if !decodeStrictly(w, r, &p, cfg.Logger) {
			return
		}

		if p.GroupID != "" && !mcpttsettings.SameIdentity(p.GroupID, id) {
			invalidMCPTT(r.Context(), w, "group_id: "+p.GroupID+" is not the group ID of the path, which a group keeps", cfg.Logger)
			return
		}

		p.GroupID = id

		g, problem := mcpttGroupSettings(p)
		if problem != "" {
			invalidMCPTT(r.Context(), w, problem, cfg.Logger)
			return
		}

		g, err := cfg.MCPTT.UpdateGroup(r.Context(), g, mcpttImplicit(p.Members))
		if err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to update the group", mcpttField, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, mcpttGroupResponse(g, cfg.MCPTT.Get()), http.StatusOK, cfg.Logger)
	})
}

func DeleteMCPTTGroup(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := cfg.MCPTT.DeleteGroup(r.Context(), r.PathValue("group_id")); err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to delete the group", mcpttField, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, Message{Message: "group deleted"}, http.StatusOK, cfg.Logger)
	})
}

func PutMCPTTMember(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		group, id := r.PathValue("group_id"), r.PathValue("mcptt_id")

		var p MCPTTMember
		if !decodeStrictly(w, r, &p, cfg.Logger) {
			return
		}

		if p.MCPTTID != "" && !mcpttsettings.SameIdentity(p.MCPTTID, id) {
			invalidMCPTT(r.Context(), w, "mcptt_id: "+p.MCPTTID+" is not the MCPTT ID of the path", cfg.Logger)
			return
		}

		p.MCPTTID = id

		g, added, err := cfg.MCPTT.PutMember(r.Context(), group, mcpttEntrySettings(p), p.ImplicitAffiliation)
		if err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to put the member", mcpttMemberField, cfg.Logger)
			return
		}

		status := http.StatusOK
		if added {
			status = http.StatusCreated
		}

		writeResponse(r.Context(), w, mcpttGroupResponse(g, cfg.MCPTT.Get()), status, cfg.Logger)
	})
}

func DeleteMCPTTMember(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		group := r.PathValue("group_id")

		g, err := cfg.MCPTT.DeleteMember(r.Context(), group, r.PathValue("mcptt_id"))
		if err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to delete the member", mcpttField, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, mcpttGroupResponse(g, cfg.MCPTT.Get()), http.StatusOK, cfg.Logger)
	})
}

func mcpttImplicit(members []MCPTTMember) mcpttsettings.Implicit {
	implicit := mcpttsettings.Implicit{}

	for _, m := range members {
		if m.ImplicitAffiliation != nil {
			implicit[m.MCPTTID] = *m.ImplicitAffiliation
		}
	}

	return implicit
}

func mcpttGroupSettings(p MCPTTGroup) (mcpttsettings.Group, string) {
	g := mcpttsettings.Group{
		URI: p.GroupID, DisplayName: p.DisplayName, InviteMembers: true, ReleaseOnInitiatorLeave: p.ReleaseOnInitiatorLeave,
		AllowEmergencyCall: p.AllowEmergencyCall,
	}

	var problems []string

	t4, problem := optionalDuration("hang_timer_ms", p.HangTimerMS)
	if problem != "" {
		problems = append(problems, problem)
	}

	tng3, problem := duration("maximum_duration_ms", p.MaximumDurationMS)
	if problem != "" {
		problems = append(problems, problem)
	}

	g.T4, g.TNG3 = t4, tng3

	for _, m := range p.Members {
		g.List.Entries = append(g.List.Entries, mcpttEntrySettings(m))
	}

	return g, strings.Join(problems, "; ")
}

func mcpttEntrySettings(m MCPTTMember) mcpttsettings.Entry {
	return mcpttsettings.Entry{URI: m.MCPTTID, ReceiveOnly: m.RecvOnly}
}

func mcpttGroupResponse(g mcpttsettings.Group, s mcpttsettings.Settings) MCPTTGroup {
	resp := MCPTTGroup{
		GroupID: g.URI, DisplayName: g.DisplayName, HangTimerMS: optionalMilliseconds(g.T4),
		MaximumDurationMS: milliseconds(g.TNG3), ReleaseOnInitiatorLeave: g.ReleaseOnInitiatorLeave, AllowEmergencyCall: g.AllowEmergencyCall,
		Members: []MCPTTMember{},
	}

	for _, e := range g.List.Entries {
		implicit := implicitlyAffiliated(s, e.URI, g.URI)

		resp.Members = append(resp.Members, MCPTTMember{MCPTTID: e.URI, RecvOnly: e.ReceiveOnly, ImplicitAffiliation: &implicit})
	}

	return resp
}
