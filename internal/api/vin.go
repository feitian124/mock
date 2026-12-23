package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"mockaddress/internal/vin"
	"mockaddress/internal/vinstore"
)

const vinDisclaimer = "Synthetic serial with valid ISO 3779 check digit for software testing and demos only."

// VehicleDTO is the API representation of one generated synthetic VIN.
type VehicleDTO struct {
	VIN          string `json:"vin"`
	WMI          string `json:"wmi"`
	VDS          string `json:"vds"`
	CheckDigit   string `json:"check_digit"`
	YearCode     string `json:"year_code"`
	PlantCode    string `json:"plant_code"`
	Serial       string `json:"serial"`
	MakeCode     string `json:"make_code"`
	Make         string `json:"make"`
	Model        string `json:"model"`
	ModelYear    int    `json:"model_year"`
	VehicleType  string `json:"vehicle_type,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Country      string `json:"country,omitempty"`
	FuelType     string `json:"fuel_type,omitempty"`
	DriveTrain   string `json:"drive_train,omitempty"`
	TemplateID   int64  `json:"template_id"`
	Disclaimer   string `json:"disclaimer"`
}

type vinFiltersDTO struct {
	Make        string `json:"make"`
	Model       string `json:"model"`
	Year        int    `json:"year"`
	YearFrom    int    `json:"year_from"`
	YearTo      int    `json:"year_to"`
	VehicleType string `json:"vehicle_type"`
}

type vinRandomResponse struct {
	Seed      int64         `json:"seed"`
	Count     int           `json:"count"`
	Total     int64         `json:"total_matching"`
	Filters   vinFiltersDTO `json:"filters"`
	DBVersion string        `json:"db_version"`
	Vehicles  []VehicleDTO  `json:"vehicles"`
}

type vinMakesResponse struct {
	Count        int                 `json:"count"`
	MinYear      int                 `json:"min_year"`
	MaxYear      int                 `json:"max_year"`
	VehicleTypes []string            `json:"vehicle_types"`
	Makes        []vinstore.MakeInfo `json:"makes"`
}

type vinModelsResponse struct {
	Make     string               `json:"make"`
	MakeName string               `json:"make_name"`
	Count    int                  `json:"count"`
	Models   []vinstore.ModelInfo `json:"models"`
}

func (s *Server) registerVINRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/vin/makes", s.handleVINMakes)
	mux.HandleFunc("GET /api/v1/vin/makes/{make}/models", s.handleVINModels)
	mux.HandleFunc("GET /api/v1/vin/random", s.handleVINRandom)
	mux.HandleFunc("GET /api/v1/vin/validate/{vin}", s.handleVINValidate)
	mux.HandleFunc("GET /api/v1/vin/decode/{vin}", s.handleVINDecode)
}

func (s *Server) requireVINStore(w http.ResponseWriter) bool {
	if s.vinStore == nil {
		writeError(w, http.StatusServiceUnavailable, "vin_db_unavailable",
			"VIN database is not configured on this server")
		return false
	}
	return true
}

func (s *Server) handleVINMakes(w http.ResponseWriter, r *http.Request) {
	if !s.requireVINStore(w) {
		return
	}
	makes := s.vinStore.Makes()
	minY, maxY := s.vinStore.YearRange()
	writeJSON(w, http.StatusOK, vinMakesResponse{
		Count:        len(makes),
		MinYear:      minY,
		MaxYear:      maxY,
		VehicleTypes: s.vinStore.VehicleTypes(),
		Makes:        makes,
	})
}

func (s *Server) handleVINModels(w http.ResponseWriter, r *http.Request) {
	if !s.requireVINStore(w) {
		return
	}
	mk := strings.ToUpper(strings.TrimSpace(r.PathValue("make")))
	models, err := s.vinStore.Models(r.Context(), mk)
	if err != nil {
		s.writeVINError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vinModelsResponse{
		Make:     mk,
		MakeName: vin.DisplayMake(mk),
		Count:    len(models),
		Models:   models,
	})
}

func (s *Server) handleVINRandom(w http.ResponseWriter, r *http.Request) {
	if !s.requireVINStore(w) {
		return
	}
	q := r.URL.Query()
	mk := strings.ToUpper(strings.TrimSpace(q.Get("make")))
	model := strings.ToUpper(strings.TrimSpace(q.Get("model")))
	vtype := strings.TrimSpace(q.Get("vehicle_type"))

	count := 1
	if v := q.Get("count"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxCount {
			writeError(w, http.StatusBadRequest, "invalid_count",
				fmt.Sprintf("count must be an integer between 1 and %d", maxCount))
			return
		}
		count = n
	}

	parseYear := func(name string) (int, bool) {
		v := strings.TrimSpace(q.Get(name))
		if v == "" {
			return 0, true
		}
		y, err := strconv.Atoi(v)
		if err != nil || y < 1980 || y > 2039 {
			writeError(w, http.StatusBadRequest, "invalid_"+name,
				name+" must be a 4-digit model year between 1980 and 2039")
			return 0, false
		}
		return y, true
	}

	year, ok := parseYear("year")
	if !ok {
		return
	}
	yearFrom, ok := parseYear("year_from")
	if !ok {
		return
	}
	yearTo, ok := parseYear("year_to")
	if !ok {
		return
	}
	if yearFrom > 0 && yearTo > 0 && yearFrom > yearTo {
		writeError(w, http.StatusBadRequest, "invalid_year_range", "year_from cannot be greater than year_to")
		return
	}
	if mk != "" && !s.vinStore.ValidMake(mk) {
		writeError(w, http.StatusBadRequest, "invalid_make",
			"unknown vehicle make; query /api/v1/vin/makes for valid make codes")
		return
	}

	params := vinstore.RandomParams{
		Make:        mk,
		Model:       model,
		Year:        year,
		YearFrom:    yearFrom,
		YearTo:      yearTo,
		VehicleType: vtype,
		Count:       count,
	}
	if v := q.Get("seed"); v != "" {
		seed, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_seed", "seed must be a signed 64-bit integer")
			return
		}
		params.Seed = seed
		params.HasSeed = true
	}

	res, err := s.vinStore.Random(r.Context(), params)
	if err != nil {
		s.writeVINError(w, err)
		return
	}

	dtos := make([]VehicleDTO, len(res.Vehicles))
	for i, v := range res.Vehicles {
		dtos[i] = VehicleDTO{
			VIN:          v.VIN,
			WMI:          v.WMI,
			VDS:          v.VDS,
			CheckDigit:   v.CheckDigit,
			YearCode:     v.YearCode,
			PlantCode:    v.PlantCode,
			Serial:       v.Serial,
			MakeCode:     v.Make,
			Make:         v.MakeDisplay,
			Model:        v.Model,
			ModelYear:    v.ModelYear,
			VehicleType:  v.VehicleType,
			Manufacturer: v.MfrName,
			Country:      v.Country,
			FuelType:     v.FuelType,
			DriveTrain:   v.DriveTrain,
			TemplateID:   v.TemplateID,
			Disclaimer:   vinDisclaimer,
		}
	}

	writeJSON(w, http.StatusOK, vinRandomResponse{
		Seed:      res.Seed,
		Count:     len(dtos),
		Total:     res.Total,
		Filters:   vinFiltersDTO{Make: mk, Model: model, Year: year, YearFrom: yearFrom, YearTo: yearTo, VehicleType: vtype},
		DBVersion: s.vinStore.Version(),
		Vehicles:  dtos,
	})
}

func (s *Server) handleVINValidate(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PathValue("vin"))
	if raw == "" || len(raw) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_vin", "VIN must be non-empty and at most 64 characters")
		return
	}
	writeJSON(w, http.StatusOK, vin.Validate(raw))
}

func (s *Server) handleVINDecode(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PathValue("vin"))
	if raw == "" || len(raw) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_vin", "VIN must be non-empty and at most 64 characters")
		return
	}
	if s.vinStore == nil {
		val := vin.Validate(raw)
		out := vinstore.DecodeResult{
			Validation: val,
			MatchLevel: "algorithm_only",
		}
		if val.ModelYear > 0 || val.CountryHint != "" {
			out.Vehicle = &vinstore.DecodedVehicle{
				ModelYear: val.ModelYear,
				Country:   val.CountryHint,
			}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	res, err := s.vinStore.Decode(r.Context(), raw)
	if err != nil {
		s.writeVINError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) writeVINError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, vinstore.ErrInvalidMake):
		writeError(w, http.StatusBadRequest, "invalid_make",
			"unknown vehicle make; query /api/v1/vin/makes for valid make codes")
	case errors.Is(err, vinstore.ErrNoMatch):
		writeError(w, http.StatusNotFound, "no_match",
			"no VIN template matches the given filters; try broadening make, model, year or vehicle_type")
	default:
		s.logger.Error("vin store error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}
