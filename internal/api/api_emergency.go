package api

import (
	"net/http"

	"github.com/ellanetworks/ims/internal/settings"
)

type EmergencyNumber struct {
	Number     string `json:"number"`
	ServiceURN string `json:"service_urn"`
	Action     string `json:"action"`
}

type Emergency struct {
	Enabled     bool              `json:"enabled"`
	Reason      string            `json:"reason"`
	ServiceURNs []string          `json:"service_urns"`
	Numbers     []EmergencyNumber `json:"numbers"`
	Provider    *ProviderInfo     `json:"provider,omitempty"`
}

type ProviderInfo struct {
	Name      string   `json:"name"`
	ID        string   `json:"id"`
	IDSeries  string   `json:"id_series"`
	Contact   string   `json:"contact"`
	Languages []string `json:"languages"`
}

func emergencyResponse(e settings.Emergency) Emergency {
	resp := Emergency{
		Enabled: e.Enabled, Reason: e.Reason, ServiceURNs: append([]string{}, e.ServiceURNs...),
		Numbers: make([]EmergencyNumber, 0, len(e.Numbers)),
	}

	if e.Provider.Configured() {
		p := e.Provider
		resp.Provider = &ProviderInfo{
			Name: p.Name, ID: p.ID, IDSeries: string(p.IDSeries), Contact: p.Contact,
			Languages: append([]string{}, p.Languages...),
		}
	}

	for _, n := range e.Numbers {
		resp.Numbers = append(resp.Numbers, EmergencyNumber{Number: n.Number, ServiceURN: n.ServiceURN, Action: string(n.Action)})
	}

	return resp
}

func (p Emergency) settings() settings.Emergency {
	e := settings.Emergency{
		Enabled: p.Enabled, Reason: p.Reason, ServiceURNs: p.ServiceURNs,
	}

	if p.Provider != nil {
		e.Provider = settings.ProviderInfo{
			Name: p.Provider.Name, ID: p.Provider.ID, IDSeries: settings.ProviderIDSeries(p.Provider.IDSeries),
			Contact: p.Provider.Contact, Languages: p.Provider.Languages,
		}
	}

	for _, n := range p.Numbers {
		e.Numbers = append(e.Numbers, settings.EmergencyNumber{
			Number: n.Number, ServiceURN: n.ServiceURN, Action: settings.EmergencyAction(n.Action),
		})
	}

	return e
}

func GetEmergency(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(r.Context(), w, emergencyResponse(cfg.Settings.Get().Emergency), http.StatusOK, cfg.Logger)
	})
}

func UpdateEmergency(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params Emergency
		if !decodeStrictly(w, r, &params, cfg.Logger) {
			return
		}

		if err := cfg.Settings.UpdateEmergency(r.Context(), params.settings()); err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to update the emergency settings", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, emergencyResponse(cfg.Settings.Get().Emergency), http.StatusOK, cfg.Logger)
	})
}
