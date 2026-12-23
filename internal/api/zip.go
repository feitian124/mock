package api

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"

	"mockaddress/internal/format"
	"mockaddress/internal/store"
	"mockaddress/internal/zipstore"
	"mockaddress/web"
)

func (s *Server) registerZipRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/zip/lookup", s.handleZipLookup)
	mux.HandleFunc("GET /api/v1/areacodes", s.handleAreaCodes)
	mux.HandleFunc("GET /api/v1/areacodes/{code}", s.handleAreaCodeDetail)
	mux.HandleFunc("GET /api/v1/timezones", s.handleTimezones)

	mux.HandleFunc("GET /zip", s.handleZipPage)
	mux.HandleFunc("GET /zip/{zip}", s.handleZipDetailPage)
	mux.HandleFunc("GET /areacode/{code}", s.handleAreaCodePage)
}

type zipLookupResponse struct {
	Query      string                   `json:"query"`
	State      string                   `json:"state,omitempty"`
	Mode       string                   `json:"mode"` // "zip", "area_code", "search"
	Zip        *zipResponse             `json:"zip,omitempty"`
	AreaCode   *zipstore.AreaCodeDetail `json:"area_code,omitempty"`
	Results    []zipstore.ZipRecord     `json:"results,omitempty"`
	Count      int                      `json:"count"`
	DBVersion  string                   `json:"db_version,omitempty"`
}

type areaCodesResponse struct {
	State     string                     `json:"state,omitempty"`
	Count     int                        `json:"count"`
	DBVersion string                     `json:"db_version"`
	AreaCodes []zipstore.AreaCodeSummary `json:"area_codes"`
}

type timezonesResponse struct {
	Count     int                        `json:"count"`
	DBVersion string                     `json:"db_version"`
	Timezones []zipstore.TimezoneSummary `json:"timezones"`
}

func (s *Server) buildZipResponse(r *http.Request, zip string, limit int) (*zipResponse, error) {
	var (
		addrDetail *store.ZipDetail
		addrErr    error
	)
	addrDetail, addrErr = s.store.ZipDetail(r.Context(), zip, limit)
	if addrErr != nil && !errors.Is(addrErr, store.ErrNotFound) {
		return nil, addrErr
	}

	var meta *zipstore.ZipRecord
	if s.zipStore != nil {
		m, err := s.zipStore.LookupZip(r.Context(), zip)
		if err != nil && !errors.Is(err, zipstore.ErrNotFound) {
			return nil, err
		}
		meta = m
	}

	if addrDetail == nil && meta == nil {
		return nil, store.ErrNotFound
	}

	resp := &zipResponse{
		Zip:       zip,
		Addresses: []AddressDTO{},
	}

	if addrDetail != nil {
		dtos := make([]AddressDTO, len(addrDetail.Addresses))
		for i, a := range addrDetail.Addresses {
			dtos[i] = toDTO(a)
		}
		resp.City = format.SmartCity(addrDetail.City)
		resp.State = addrDetail.State
		resp.StateName = format.StateName(addrDetail.State)
		resp.County = addrDetail.County
		resp.Latitude = addrDetail.Latitude
		resp.Longitude = addrDetail.Longitude
		resp.AddressCount = addrDetail.AddressCount
		resp.Addresses = dtos
	}

	if meta != nil {
		if resp.City == "" {
			resp.City = meta.City
		}
		if resp.State == "" {
			resp.State = meta.State
		}
		if resp.StateName == "" || resp.StateName == resp.State {
			resp.StateName = meta.StateName
		}
		if meta.County != "" {
			resp.County = meta.County
		}
		if resp.Latitude == nil {
			resp.Latitude = meta.Latitude
		}
		if resp.Longitude == nil {
			resp.Longitude = meta.Longitude
		}
		resp.ZipType = meta.ZipType
		resp.AcceptableCities = meta.AcceptableCities
		resp.Timezone = meta.Timezone
		resp.Time = meta.Time
		resp.AreaCodes = meta.AreaCodes
	}

	return resp, nil
}

func (s *Server) handleZipLookup(w http.ResponseWriter, r *http.Request) {
	if s.zipStore == nil {
		writeError(w, http.StatusServiceUnavailable, "zip_unavailable", "ZIP metadata database is not loaded")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	state := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("state")))
	limit := 25
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be an integer between 1 and 100")
			return
		}
		limit = n
	}
	if q == "" && state == "" {
		writeError(w, http.StatusBadRequest, "invalid_query", "provide a ZIP code, 3-digit area code, city name, or state")
		return
	}

	// Clean common formatting like "(310)" or "90210-1234"
	cleaned := strings.Trim(q, "()")
	if len(cleaned) == 10 && cleaned[5] == '-' && isZip(cleaned[:5]) {
		cleaned = cleaned[:5]
	}

	// 1. Exact 5-digit ZIP lookup
	if zipstore.IsValidZip(cleaned) {
		zr, err := s.buildZipResponse(r, cleaned, 6)
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, zipLookupResponse{
			Query:     cleaned,
			State:     state,
			Mode:      "zip",
			Zip:       zr,
			Count:     1,
			DBVersion: s.zipStore.Version(),
		})
		return
	}

	// 2. Exact 3-digit NANPA Area Code reverse lookup (prefer area code when exact match exists)
	if zipstore.IsValidAreaCode(cleaned) && state == "" {
		ac, err := s.zipStore.LookupAreaCode(r.Context(), cleaned, limit)
		if err == nil {
			writeJSON(w, http.StatusOK, zipLookupResponse{
				Query:     cleaned,
				Mode:      "area_code",
				AreaCode:  ac,
				Count:     len(ac.Zips),
				DBVersion: s.zipStore.Version(),
			})
			return
		}
		if !errors.Is(err, zipstore.ErrNotFound) {
			s.writeZipStoreError(w, err)
			return
		}
	}

	// 3. General search: ZIP prefix, city, "City, ST", or county
	results, err := s.zipStore.Search(r.Context(), cleaned, state, limit)
	if err != nil {
		s.writeZipStoreError(w, err)
		return
	}
	if len(results) == 0 {
		writeError(w, http.StatusNotFound, "not_found", "no matching US ZIP code, city, or area code found")
		return
	}
	writeJSON(w, http.StatusOK, zipLookupResponse{
		Query:     q,
		State:     state,
		Mode:      "search",
		Results:   results,
		Count:     len(results),
		DBVersion: s.zipStore.Version(),
	})
}

func (s *Server) handleAreaCodes(w http.ResponseWriter, r *http.Request) {
	if s.zipStore == nil {
		writeError(w, http.StatusServiceUnavailable, "zip_unavailable", "ZIP metadata database is not loaded")
		return
	}
	state := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("state")))
	if state != "" && len(state) != 2 {
		writeError(w, http.StatusBadRequest, "invalid_state", "state must be a 2-letter US state or territory code")
		return
	}
	items, err := s.zipStore.ListAreaCodes(r.Context(), state)
	if err != nil {
		s.writeZipStoreError(w, err)
		return
	}
	if items == nil {
		items = []zipstore.AreaCodeSummary{}
	}
	writeJSON(w, http.StatusOK, areaCodesResponse{
		State:     state,
		Count:     len(items),
		DBVersion: s.zipStore.Version(),
		AreaCodes: items,
	})
}

func (s *Server) handleAreaCodeDetail(w http.ResponseWriter, r *http.Request) {
	if s.zipStore == nil {
		writeError(w, http.StatusServiceUnavailable, "zip_unavailable", "ZIP metadata database is not loaded")
		return
	}
	code := strings.TrimSpace(r.PathValue("code"))
	if !zipstore.IsValidAreaCode(code) {
		writeError(w, http.StatusBadRequest, "invalid_area_code", "area code must be exactly 3 digits")
		return
	}
	limit := 30
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be an integer between 1 and 100")
			return
		}
		limit = n
	}
	detail, err := s.zipStore.LookupAreaCode(r.Context(), code, limit)
	if err != nil {
		s.writeZipStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleTimezones(w http.ResponseWriter, r *http.Request) {
	if s.zipStore == nil {
		writeError(w, http.StatusServiceUnavailable, "zip_unavailable", "ZIP metadata database is not loaded")
		return
	}
	tzs, err := s.zipStore.ListTimezones(r.Context())
	if err != nil {
		s.writeZipStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, timezonesResponse{
		Count:     len(tzs),
		DBVersion: s.zipStore.Version(),
		Timezones: tzs,
	})
}

func (s *Server) writeZipStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, zipstore.ErrInvalidZip):
		writeError(w, http.StatusBadRequest, "invalid_zip", "zip must be 1 to 5 digits")
	case errors.Is(err, zipstore.ErrInvalidAreaCode):
		writeError(w, http.StatusBadRequest, "invalid_area_code", "area code must be exactly 3 digits")
	case errors.Is(err, zipstore.ErrInvalidQuery):
		writeError(w, http.StatusBadRequest, "invalid_query", "query cannot be empty")
	case errors.Is(err, zipstore.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
	default:
		s.logger.Error("zip store error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// ---------- SEO-friendly SPA HTML routes ----------

func (s *Server) handleZipPage(w http.ResponseWriter, r *http.Request) {
	s.serveSEOHTML(w, r,
		"US ZIP Code, Timezone & Area Code Lookup | US Mock Data",
		"Look up any US ZIP code, reverse search 3-digit NANPA area codes, check live IANA timezones and DST status, and inspect real sample street addresses.",
	)
}

func (s *Server) handleZipDetailPage(w http.ResponseWriter, r *http.Request) {
	zip := strings.TrimSpace(r.PathValue("zip"))
	title := "US ZIP Code, Timezone & Area Code Lookup | US Mock Data"
	desc := "Look up US ZIP codes, live local timezones, DST rules, and telephone area codes."
	if s.zipStore != nil && zipstore.IsValidZip(zip) {
		if rec, err := s.zipStore.LookupZip(r.Context(), zip); err == nil {
			title = fmt.Sprintf("%s ZIP Code — %s, %s · Timezone & Area Codes | US Mock Data", rec.Zip, rec.City, rec.State)
			acText := "N/A"
			if len(rec.AreaCodes) > 0 {
				acText = strings.Join(rec.AreaCodes, ", ")
			}
			tzText := rec.Timezone
			if rec.Time != nil {
				tzText = fmt.Sprintf("%s (%s, %s)", rec.Timezone, rec.Time.Abbreviation, rec.Time.UTCOffset)
			}
			desc = fmt.Sprintf("US ZIP code %s is in %s, %s (%s). Timezone: %s. Area codes: %s. Browse real sample addresses for testing.",
				rec.Zip, rec.City, rec.StateName, rec.County, tzText, acText)
		}
	}
	s.serveSEOHTML(w, r, title, desc)
}

func (s *Server) handleAreaCodePage(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.PathValue("code"))
	title := "US Area Code Reverse Lookup | US Mock Data"
	desc := "Reverse lookup any 3-digit US NANPA area code to find cities, states, live local timezones, and ZIP codes."
	if s.zipStore != nil && zipstore.IsValidAreaCode(code) {
		if ac, err := s.zipStore.LookupAreaCode(r.Context(), code, 1); err == nil {
			title = fmt.Sprintf("%s Area Code — %s (%s) · Timezone & ZIP Codes | US Mock Data",
				ac.AreaCode, ac.PrimaryCity, ac.PrimaryState)
			tzText := ac.PrimaryTimezone
			if ac.Time != nil {
				tzText = fmt.Sprintf("%s (%s, %s)", ac.PrimaryTimezone, ac.Time.Abbreviation, ac.Time.UTCOffset)
			}
			desc = fmt.Sprintf("Area code %s serves %s, %s (%d ZIP codes). Primary timezone: %s. Major cities: %s.",
				ac.AreaCode, ac.PrimaryCity, ac.PrimaryStateName, ac.ZipCount, tzText, strings.Join(ac.TopCities, "; "))
		}
	}
	s.serveSEOHTML(w, r, title, desc)
}

func (s *Server) serveSEOHTML(w http.ResponseWriter, r *http.Request, title, desc string) {
	body := web.IndexHTML
	if title != "" {
		if start := bytes.Index(body, []byte("<title>")); start >= 0 {
			if end := bytes.Index(body[start:], []byte("</title>")); end >= 0 {
				var buf bytes.Buffer
				buf.Write(body[:start])
				buf.WriteString("<title>")
				buf.WriteString(html.EscapeString(title))
				buf.WriteString("</title>")
				if desc != "" {
					buf.WriteString("\n  <meta name=\"description\" content=\"")
					buf.WriteString(html.EscapeString(desc))
					buf.WriteString("\">")
				}
				buf.Write(body[start+end+len("</title>"):])
				body = buf.Bytes()
			}
		}
	}
	s.serveAsset(w, r, "text/html; charset=utf-8", body, "no-cache")
}
