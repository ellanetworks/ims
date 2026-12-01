package api

import (
	"net/http"
	"time"

	"github.com/ellanetworks/ims/internal/settings"
)

type CivicAddress struct {
	Country string `json:"country"`
	A1      string `json:"A1"`
	A3      string `json:"A3"`
	RD      string `json:"RD"`
	HNO     string `json:"HNO"`
	PC      string `json:"PC"`
	BLD     string `json:"BLD"`
	FLR     string `json:"FLR"`
	UNIT    string `json:"UNIT"`
	ROOM    string `json:"ROOM"`
}

type CellLocationParams struct {
	Cell             CellParams    `json:"cell"`
	Latitude         float64       `json:"latitude"`
	Longitude        float64       `json:"longitude"`
	RadiusM          float64       `json:"radius_m"`
	CivicAddress     *CivicAddress `json:"civic_address"`
	CivicValidatedAt *time.Time    `json:"civic_validated_at"`
}

type CellLocation struct {
	ID string `json:"id"`
	CellLocationParams
	UpdatedAt time.Time `json:"updated_at"`
}

type CellLocationList struct {
	Items      []CellLocation `json:"items"`
	Page       int            `json:"page"`
	PerPage    int            `json:"per_page"`
	TotalCount int            `json:"total_count"`
}

func (p CellLocationParams) settings(id string) settings.CellLocation {
	l := settings.CellLocation{
		ID: id, Cell: *p.Cell.settings(), Latitude: p.Latitude, Longitude: p.Longitude, Radius: p.RadiusM,
	}

	if p.CivicAddress != nil {
		l.Civic = settings.CivicAddress(*p.CivicAddress)
	}

	if p.CivicValidatedAt != nil {
		t := p.CivicValidatedAt.UTC()
		l.CivicValidatedAt = &t
	}

	return l
}

func cellLocationResponse(l settings.CellLocation) CellLocation {
	resp := CellLocation{
		ID: l.ID,
		CellLocationParams: CellLocationParams{
			Cell: *cellResponse(&l.Cell), Latitude: l.Latitude, Longitude: l.Longitude, RadiusM: l.Radius,
			CivicValidatedAt: l.CivicValidatedAt,
		},
		UpdatedAt: l.UpdatedAt,
	}

	if !l.Civic.Empty() {
		c := CivicAddress(l.Civic)
		resp.CivicAddress = &c
	}

	return resp
}

func ListCellLocations(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, perPage, ok := pagination(w, r, cfg)
		if !ok {
			return
		}

		all := cfg.Settings.Get().CellLocations
		resp := CellLocationList{Items: []CellLocation{}, Page: page, PerPage: perPage, TotalCount: len(all)}

		start := min((page-1)*perPage, len(all))
		for _, l := range all[start:min(start+perPage, len(all))] {
			resp.Items = append(resp.Items, cellLocationResponse(l))
		}

		writeResponse(r.Context(), w, resp, http.StatusOK, cfg.Logger)
	})
}

func GetCellLocation(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l, ok := cfg.Settings.Get().CellLocation(r.PathValue("id"))
		if !ok {
			writeError(r.Context(), w, http.StatusNotFound, "Cell location not found", nil, cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, cellLocationResponse(l), http.StatusOK, cfg.Logger)
	})
}

func CreateCellLocation(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params CellLocationParams
		if !decodeStrictly(w, r, &params, cfg.Logger) {
			return
		}

		l, err := cfg.Settings.CreateCellLocation(r.Context(), params.settings(""))
		if err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to create cell location", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, cellLocationResponse(l), http.StatusCreated, cfg.Logger)
	})
}

func UpdateCellLocation(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params CellLocationParams
		if !decodeStrictly(w, r, &params, cfg.Logger) {
			return
		}

		l, err := cfg.Settings.UpdateCellLocation(r.Context(), params.settings(r.PathValue("id")))
		if err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to update cell location", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, cellLocationResponse(l), http.StatusOK, cfg.Logger)
	})
}

func DeleteCellLocation(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := cfg.Settings.DeleteCellLocation(r.Context(), r.PathValue("id")); err != nil {
			writeSettingsError(r.Context(), w, err, "Failed to delete cell location", cfg.Logger)
			return
		}

		writeResponse(r.Context(), w, Message{Message: "Cell location deleted"}, http.StatusOK, cfg.Logger)
	})
}
