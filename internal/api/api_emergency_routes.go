package api

import (
	"net/http"
	"strings"

	"github.com/ellanetworks/ims/internal/settings"
)

type CellParams struct {
	RAT          string `json:"rat"`
	MCC          string `json:"mcc"`
	MNC          string `json:"mnc"`
	CellIdentity string `json:"cell_identity"`
}

type EmergencyRouteParams struct {
	Name       string      `json:"name"`
	Cell       *CellParams `json:"cell"`
	Trunks     []string    `json:"trunks"`
	RequestURI string      `json:"request_uri"`
	Number     string      `json:"number"`
}

type EmergencyRoute struct {
	ID string `json:"id"`
	EmergencyRouteParams
}

type EmergencyRouteList struct {
	Items []EmergencyRoute `json:"items"`
}

func (c *CellParams) settings() *settings.Cell {
	if c == nil {
		return nil
	}

	return &settings.Cell{
		RAT: settings.RAT(c.RAT), PLMN: settings.PLMN{MCC: c.MCC, MNC: c.MNC}, Identity: strings.ToUpper(c.CellIdentity),
	}
}

func cellResponse(c *settings.Cell) *CellParams {
	if c == nil {
		return nil
	}

	return &CellParams{RAT: string(c.RAT), MCC: c.PLMN.MCC, MNC: c.PLMN.MNC, CellIdentity: c.Identity}
}

func (p EmergencyRouteParams) settings(id string) settings.EmergencyRoute {
	return settings.EmergencyRoute{
		ID: id, Name: p.Name, Cell: p.Cell.settings(), Trunks: p.Trunks,
		RequestURI: settings.EmergencyRequestURI(p.RequestURI), Number: p.Number,
	}
}

func emergencyRouteResponse(r settings.EmergencyRoute) EmergencyRoute {
	return EmergencyRoute{ID: r.ID, EmergencyRouteParams: EmergencyRouteParams{
		Name: r.Name, Cell: cellResponse(r.Cell),
		Trunks: append([]string{}, r.Trunks...), RequestURI: string(r.RequestURI), Number: r.Number,
	}}
}

func ListEmergencyRoutes(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := EmergencyRouteList{Items: []EmergencyRoute{}}
		for _, route := range cfg.Settings.Get().EmergencyRoutes {
			resp.Items = append(resp.Items, emergencyRouteResponse(route))
		}

		writeResponse(r.Context(), w, resp, http.StatusOK, cfg.Logger)
	})
}

func GetEmergencyRoute(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, ok := cfg.Settings.Get().EmergencyRoute(r.PathValue("id"))
		if !ok {
			writeError(r.Context(), w, http.StatusNotFound, "Emergency route not found", nil, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, emergencyRouteResponse(route), http.StatusOK, cfg.Logger)
	})
}

func CreateEmergencyRoute(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params EmergencyRouteParams
		if !decodeStrictly(w, r, &params, cfg.Logger) {
			return
		}

		route, err := cfg.Settings.CreateEmergencyRoute(r.Context(), params.settings(""))
		if err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to create emergency route", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, emergencyRouteResponse(route), http.StatusCreated, cfg.Logger)
	})
}

func UpdateEmergencyRoute(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params EmergencyRouteParams
		if !decodeStrictly(w, r, &params, cfg.Logger) {
			return
		}

		route := params.settings(r.PathValue("id"))

		if err := cfg.Settings.UpdateEmergencyRoute(r.Context(), route); err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to update emergency route", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, emergencyRouteResponse(route), http.StatusOK, cfg.Logger)
	})
}

func DeleteEmergencyRoute(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := cfg.Settings.DeleteEmergencyRoute(r.Context(), r.PathValue("id")); err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to delete emergency route", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, Message{Message: "Emergency route deleted"}, http.StatusOK, cfg.Logger)
	})
}
