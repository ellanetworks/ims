package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	mcpttsettings "github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/internal/oidc"
)

// TS 33.180 clause 5.1.3.1
type MCPTTSignIn struct {
	Enabled       bool     `json:"enabled"`
	Issuer        string   `json:"issuer"`
	ClientIDs     []string `json:"client_ids"`
	Audience      string   `json:"audience"`
	CACertificate string   `json:"ca_certificate"`
}

func GetMCPTTSignIn(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(r.Context(), w, mcpttSignInResponse(cfg.MCPTT.Get().SignIn), http.StatusOK, cfg.Logger)
	})
}

func UpdateMCPTTSignIn(a *auth) func(Config) http.Handler {
	return func(cfg Config) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var p MCPTTSignIn
			if !decodeStrictly(w, r, &p, cfg.Logger) {
				return
			}

			s := mcpttsettings.SignIn{
				Enabled: p.Enabled, Issuer: p.Issuer, ClientIDs: p.ClientIDs, Audience: p.Audience, CACertificate: p.CACertificate,
			}

			if err := validateMCPTTSignIn(s); err != nil {
				invalidMCPTT(r.Context(), w, err.Error(), cfg.Logger)
				return
			}

			if s.Enabled {
				_, err := oidc.Discover(r.Context(), s.Issuer, s.CACertificate)
				if errors.Is(err, oidc.ErrInvalid) {
					invalidMCPTT(r.Context(), w, err.Error(), cfg.Logger)
					return
				}

				if err != nil {
					writeError(r.Context(), w, http.StatusBadGateway, clip(err.Error()), nil, cfg.Logger)
					return
				}
			}

			before := cfg.MCPTT.Get().SignIn

			if err := cfg.MCPTT.UpdateSignIn(r.Context(), s); err != nil {
				writeMCPTTSettingsError(r.Context(), w, err, "Failed to update the MCPTT sign-in settings", mcpttField, cfg.Logger)
				return
			}

			after := cfg.MCPTT.Get().SignIn
			principal, _ := PrincipalFrom(r.Context())
			a.audit(r, "update_mcptt_sign_in", principal.Email, mcpttSignInChanges(before, after))
			writeResponse(r.Context(), w, mcpttSignInResponse(after), http.StatusOK, cfg.Logger)
		})
	}
}

func validateMCPTTSignIn(s mcpttsettings.SignIn) error {
	if s.Issuer != "" || s.Enabled {
		if err := oidc.ValidateIssuer(s.Issuer); err != nil {
			return err
		}
	}

	if err := oidc.ValidateCACertificate(s.CACertificate); err != nil {
		return err
	}

	return nil
}

func mcpttSignInChanges(before, after mcpttsettings.SignIn) string {
	var changes []string

	if before.Enabled != after.Enabled {
		changes = append(changes, fmt.Sprintf("enabled %t", after.Enabled))
	}

	if before.Issuer != after.Issuer {
		changes = append(changes, "issuer "+after.Issuer)
	}

	if !slices.Equal(before.ClientIDs, after.ClientIDs) {
		changes = append(changes, "client IDs "+strings.Join(after.ClientIDs, ", "))
	}

	if before.Audience != after.Audience {
		changes = append(changes, "audience "+after.Audience)
	}

	if before.CACertificate != after.CACertificate {
		changes = append(changes, "CA certificate changed")
	}

	if len(changes) == 0 {
		return "MCPTT sign-in settings saved without changes"
	}

	return "MCPTT sign-in: " + strings.Join(changes, "; ")
}

func mcpttSignInResponse(s mcpttsettings.SignIn) MCPTTSignIn {
	return MCPTTSignIn{
		Enabled: s.Enabled, Issuer: s.Issuer, ClientIDs: orEmpty(s.ClientIDs), Audience: s.Audience, CACertificate: s.CACertificate,
	}
}
