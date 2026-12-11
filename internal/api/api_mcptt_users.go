package api

import (
	"net/http"
	"net/url"

	mcpttsettings "github.com/ellanetworks/ims/internal/mcptt/settings"
)

// TS 24.484 clause 8.3
type MCPTTUser struct {
	MCPTTID                   string   `json:"mcptt_id"`
	Alias                     string   `json:"alias"`
	IMPUs                     []string `json:"impus"`
	ImplicitAffiliations      []string `json:"implicit_affiliations"`
	AllowEmergencyGroupCall   bool     `json:"allow_emergency_group_call"`
	AllowCancelGroupEmergency bool     `json:"allow_cancel_group_emergency"`
}

type MCPTTUsers struct {
	Items      []MCPTTUser `json:"items"`
	Page       int         `json:"page"`
	PerPage    int         `json:"per_page"`
	TotalCount int         `json:"total_count"`
}

func ListMCPTTUsers(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, perPage, ok := pagination(w, r, cfg)
		if !ok {
			return
		}

		users := cfg.MCPTT.Get().Users
		resp := MCPTTUsers{Items: []MCPTTUser{}, Page: page, PerPage: perPage, TotalCount: len(users)}

		for _, u := range paged(users, page, perPage) {
			resp.Items = append(resp.Items, mcpttUserResponse(u))
		}

		writeResponse(r.Context(), w, resp, http.StatusOK, cfg.Logger)
	})
}

func GetMCPTTUser(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := cfg.MCPTT.Get()

		i := s.UserIndex(r.PathValue("mcptt_id"))
		if i < 0 {
			writeError(r.Context(), w, http.StatusNotFound, "user not found", nil, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, mcpttUserResponse(s.Users[i]), http.StatusOK, cfg.Logger)
	})
}

func CreateMCPTTUser(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p MCPTTUser
		if !decodeStrictly(w, r, &p, cfg.Logger) {
			return
		}

		u, err := cfg.MCPTT.CreateUser(r.Context(), mcpttUserSettings(p))
		if err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to create the user", mcpttField, cfg.Logger)
			return
		}

		w.Header().Set("Location", "/api/v1/mcptt/users/"+url.PathEscape(u.MCPTTUserID))
		writeResponse(r.Context(), w, mcpttUserResponse(u), http.StatusCreated, cfg.Logger)
	})
}

func UpdateMCPTTUser(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("mcptt_id")

		var p MCPTTUser
		if !decodeStrictly(w, r, &p, cfg.Logger) {
			return
		}

		if p.MCPTTID != "" && !mcpttsettings.SameIdentity(p.MCPTTID, id) {
			invalidMCPTT(r.Context(), w, "mcptt_id: "+p.MCPTTID+" is not the MCPTT ID of the path, which a user keeps", cfg.Logger)
			return
		}

		p.MCPTTID = id

		u, err := cfg.MCPTT.UpdateUser(r.Context(), mcpttUserSettings(p))
		if err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to update the user", mcpttField, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, mcpttUserResponse(u), http.StatusOK, cfg.Logger)
	})
}

func DeleteMCPTTUser(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := cfg.MCPTT.DeleteUser(r.Context(), r.PathValue("mcptt_id")); err != nil {
			writeMCPTTSettingsError(r.Context(), w, err, "Failed to delete the user", mcpttField, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, Message{Message: "user deleted"}, http.StatusOK, cfg.Logger)
	})
}

func mcpttUserSettings(p MCPTTUser) mcpttsettings.User {
	return mcpttsettings.User{
		MCPTTUserID: p.MCPTTID, Alias: p.Alias, IMPUs: p.IMPUs, ImplicitAffiliations: p.ImplicitAffiliations,
		AllowEmergencyGroupCall: p.AllowEmergencyGroupCall, AllowCancelGroupEmergency: p.AllowCancelGroupEmergency,
	}
}

func mcpttUserResponse(u mcpttsettings.User) MCPTTUser {
	return MCPTTUser{
		MCPTTID: u.MCPTTUserID, Alias: u.Alias, IMPUs: orEmpty(u.IMPUs), ImplicitAffiliations: orEmpty(u.ImplicitAffiliations),
		AllowEmergencyGroupCall: u.AllowEmergencyGroupCall, AllowCancelGroupEmergency: u.AllowCancelGroupEmergency,
	}
}
