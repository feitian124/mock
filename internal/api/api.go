// Package api exposes the HTTP API and embedded web UI of the mock address service.
package api

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"mockaddress/internal/format"
	"mockaddress/internal/store"
	"mockaddress/internal/vinstore"
	"mockaddress/internal/zipstore"
	"mockaddress/web"
)

const (
	maxCount    = 10
	maxZipLimit = 100
)

// Config holds tunable server options.
type Config struct {
	RatePerMin float64 // per-IP requests per minute for /api/*; <= 0 disables limiting
	Burst      int     // token bucket size; <= 0 derives from RatePerMin
	TrustProxy bool    // read client IP from X-Real-IP / X-Forwarded-For
	Logger     *slog.Logger
	VINStore   *vinstore.Store // optional read-only VIN database
	ZipStore   *zipstore.Store // optional read-only ZIP/Timezone/AreaCode database
}

// Server wires handlers, middleware and the store together.
type Server struct {
	store      *store.Store
	vinStore   *vinstore.Store
	zipStore   *zipstore.Store
	limiter    *RateLimiter
	trustProxy bool
	logger     *slog.Logger
	started    time.Time
}

// New builds the root HTTP handler.
func New(st *store.Store, cfg Config) http.Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		store:      st,
		vinStore:   cfg.VINStore,
		zipStore:   cfg.ZipStore,
		limiter:    newRateLimiter(cfg.RatePerMin, cfg.Burst),
		trustProxy: cfg.TrustProxy,
		logger:     logger,
		started:    time.Now(),
	}
	return s.middleware(s.routes())
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/v1/states", s.handleStates)
	mux.HandleFunc("GET /api/v1/states/{code}/cities", s.handleCities)
	mux.HandleFunc("GET /api/v1/random", s.handleRandom)
	mux.HandleFunc("GET /api/v1/addresses/{id}", s.handleAddress)
	mux.HandleFunc("GET /api/v1/zips/{zip}", s.handleZip)
	s.registerVINRoutes(mux)
	s.registerZipRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "unknown API endpoint")
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		s.serveAsset(w, r, "text/html; charset=utf-8", web.IndexHTML, "no-cache")
	})
	mux.HandleFunc("GET /vin", func(w http.ResponseWriter, r *http.Request) {
		s.serveAsset(w, r, "text/html; charset=utf-8", web.IndexHTML, "no-cache")
	})
	mux.HandleFunc("GET /vin-decoder", func(w http.ResponseWriter, r *http.Request) {
		s.serveAsset(w, r, "text/html; charset=utf-8", web.IndexHTML, "no-cache")
	})
	mux.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) {
		cc := "no-store"
		if r.URL.Query().Get("v") != "" {
			cc = "public, max-age=31536000, immutable"
		}
		s.serveAsset(w, r, "text/javascript; charset=utf-8", web.AppJS, cc)
	})
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) {
		cc := "no-store"
		if r.URL.Query().Get("v") != "" {
			cc = "public, max-age=31536000, immutable"
		}
		s.serveAsset(w, r, "text/css; charset=utf-8", web.StyleCSS, cc)
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, contentType string, body []byte, cacheControl string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// ---------- DTOs ----------

// RawAddress keeps the original uppercase fields exactly as stored.
type RawAddress struct {
	Number  string `json:"number"`
	Street  string `json:"street"`
	Street2 string `json:"street2"`
	City    string `json:"city"`
	State   string `json:"state"`
	Zip     string `json:"zip"`
}

// AddressDTO is the API representation of one address.
type AddressDTO struct {
	ID           int64      `json:"id"`
	AddressLine1 string     `json:"address_line1"`
	AddressLine2 string     `json:"address_line2"`
	City         string     `json:"city"`
	State        string     `json:"state"`
	StateName    string     `json:"state_name"`
	PostalCode   string     `json:"postal_code"`
	County       string     `json:"county,omitempty"`
	Latitude     *float64   `json:"latitude,omitempty"`
	Longitude    *float64   `json:"longitude,omitempty"`
	SingleLine   string     `json:"single_line"`
	Multiline    string     `json:"multiline"`
	SourceID     int64      `json:"source_id"`
	Raw          RawAddress `json:"raw"`
}

func toDTO(a store.Address) AddressDTO {
	line1 := format.Line1(a.Number, a.Street)
	line2 := strings.TrimSpace(a.Street2)
	city := format.SmartCity(a.City)
	return AddressDTO{
		ID:           a.ID,
		AddressLine1: line1,
		AddressLine2: line2,
		City:         city,
		State:        a.State,
		StateName:    format.StateName(a.State),
		PostalCode:   a.Zip,
		County:       a.County,
		Latitude:     a.Latitude,
		Longitude:    a.Longitude,
		SingleLine:   format.SingleLine(line1, line2, city, a.State, a.Zip),
		Multiline:    format.Multiline(line1, line2, city, a.State, a.Zip),
		SourceID:     a.SourceID,
		Raw: RawAddress{
			Number:  a.Number,
			Street:  a.Street,
			Street2: a.Street2,
			City:    a.City,
			State:   a.State,
			Zip:     a.Zip,
		},
	}
}

type filtersDTO struct {
	State string `json:"state"`
	City  string `json:"city"`
	Zip   string `json:"zip"`
}

type randomResponse struct {
	Seed      int64        `json:"seed"`
	Count     int          `json:"count"`
	Total     int64        `json:"total_matching"`
	Filters   filtersDTO   `json:"filters"`
	DBVersion string       `json:"db_version"`
	Addresses []AddressDTO `json:"addresses"`
}

type zipResponse struct {
	Zip              string             `json:"zip"`
	ZipType          string             `json:"zip_type,omitempty"`
	City             string             `json:"city"`
	AcceptableCities []string           `json:"acceptable_cities,omitempty"`
	State            string             `json:"state"`
	StateName        string             `json:"state_name"`
	County           string             `json:"county,omitempty"`
	Timezone         string             `json:"timezone,omitempty"`
	Time             *zipstore.TimeInfo `json:"time,omitempty"`
	AreaCodes        []string           `json:"area_codes,omitempty"`
	Latitude         *float64           `json:"latitude,omitempty"`
	Longitude        *float64           `json:"longitude,omitempty"`
	AddressCount     int64              `json:"address_count"`
	Addresses        []AddressDTO       `json:"addresses"`
}

type statesResponse struct {
	Count  int               `json:"count"`
	States []store.StateInfo `json:"states"`
}

type citiesResponse struct {
	State     string   `json:"state"`
	StateName string   `json:"state_name"`
	Count     int      `json:"count"`
	Cities    []string `json:"cities"`
}

type healthResponse struct {
	Status        string `json:"status"`
	DBVersion     string `json:"db_version"`
	Addresses     int64  `json:"addresses"`
	Zipcodes      int64  `json:"zipcodes"`
	States        int    `json:"states"`
	VINDBVersion  string `json:"vin_db_version,omitempty"`
	VINTemplates  int64  `json:"vin_templates,omitempty"`
	VINWMIs       int64  `json:"vin_wmis,omitempty"`
	VINMakes      int    `json:"vin_makes,omitempty"`
	ZipDBVersion  string `json:"zip_db_version,omitempty"`
	ZipMetaCount  int64  `json:"zip_meta_count,omitempty"`
	AreaCodes     int64  `json:"area_codes,omitempty"`
	Timezones     int64  `json:"timezones,omitempty"`
	UptimeSeconds int64  `json:"uptime_seconds"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorBody struct {
	Error apiError `json:"error"`
}

// ---------- Handlers ----------

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp := healthResponse{
		Status:        "ok",
		DBVersion:     s.store.Version(),
		Addresses:     s.store.TotalAddresses(),
		Zipcodes:      s.store.ZipCount(),
		States:        len(s.store.States()),
		UptimeSeconds: int64(time.Since(s.started).Seconds()),
	}
	if s.vinStore != nil {
		resp.VINDBVersion = s.vinStore.Version()
		resp.VINTemplates = s.vinStore.TotalTemplates()
		resp.VINWMIs = s.vinStore.WMICount()
		resp.VINMakes = len(s.vinStore.Makes())
	}
	if s.zipStore != nil {
		resp.ZipDBVersion = s.zipStore.Version()
		resp.ZipMetaCount = s.zipStore.ZipCount()
		resp.AreaCodes = s.zipStore.AreaCodeCount()
		resp.Timezones = s.zipStore.TimezoneCount()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleStates(w http.ResponseWriter, r *http.Request) {
	states := s.store.States()
	writeJSON(w, http.StatusOK, statesResponse{Count: len(states), States: states})
}

func (s *Server) handleCities(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(strings.TrimSpace(r.PathValue("code")))
	cities, err := s.store.Cities(r.Context(), code)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	out := make([]string, len(cities))
	for i, c := range cities {
		out[i] = format.TitleCase(c)
	}
	writeJSON(w, http.StatusOK, citiesResponse{
		State:     code,
		StateName: format.StateName(code),
		Count:     len(out),
		Cities:    out,
	})
}

func (s *Server) handleRandom(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := strings.ToUpper(strings.TrimSpace(q.Get("state")))
	city := strings.ToUpper(strings.TrimSpace(q.Get("city")))
	zip := strings.TrimSpace(q.Get("zip"))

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
	if state != "" && !s.store.ValidState(state) {
		writeError(w, http.StatusBadRequest, "invalid_state",
			"state must be a 2-letter US state code such as CA, NY or DC")
		return
	}
	if zip != "" && !isZip(zip) {
		writeError(w, http.StatusBadRequest, "invalid_zip", "zip must be exactly 5 digits")
		return
	}

	params := store.RandomParams{State: state, City: city, Zip: zip, Count: count}
	if v := q.Get("seed"); v != "" {
		seed, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_seed", "seed must be a signed 64-bit integer")
			return
		}
		params.Seed = seed
		params.HasSeed = true
	}

	res, err := s.store.Random(r.Context(), params)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	dtos := make([]AddressDTO, len(res.Addresses))
	for i, a := range res.Addresses {
		dtos[i] = toDTO(a)
	}
	writeJSON(w, http.StatusOK, randomResponse{
		Seed:      res.Seed,
		Count:     len(dtos),
		Total:     res.Total,
		Filters:   filtersDTO{State: state, City: city, Zip: zip},
		DBVersion: s.store.Version(),
		Addresses: dtos,
	})
}

func (s *Server) handleAddress(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a positive integer")
		return
	}
	a, err := s.store.ByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toDTO(a))
}

func (s *Server) handleZip(w http.ResponseWriter, r *http.Request) {
	zip := strings.TrimSpace(r.PathValue("zip"))
	if !isZip(zip) {
		writeError(w, http.StatusBadRequest, "invalid_zip", "zip must be exactly 5 digits")
		return
	}
	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxZipLimit {
			writeError(w, http.StatusBadRequest, "invalid_limit",
				fmt.Sprintf("limit must be an integer between 1 and %d", maxZipLimit))
			return
		}
		limit = n
	}
	resp, err := s.buildZipResponse(r, zip, limit)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidState):
		writeError(w, http.StatusBadRequest, "invalid_state", "state must be a 2-letter US state code such as CA, NY or DC")
	case errors.Is(err, store.ErrInvalidZip):
		writeError(w, http.StatusBadRequest, "invalid_zip", "zip must be exactly 5 digits")
	case errors.Is(err, store.ErrNoMatch):
		writeError(w, http.StatusNotFound, "no_match",
			"no address matches the given filters; try a different state, city or zip")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
	default:
		s.logger.Error("store error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// ---------- JSON helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody{Error: apiError{Code: code, Message: msg}})
}

func isZip(s string) bool {
	if len(s) != 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ---------- Middleware ----------

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(p)
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz *gzip.Writer
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) { return g.gz.Write(p) }
func (g *gzipResponseWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

var gzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ip := s.clientIP(r)
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			s.logRequest(r, rw.status, ip, start)
		}()

		if s.limiter != nil && strings.HasPrefix(r.URL.Path, "/api/") && !s.limiter.Allow(ip) {
			rw.Header().Set("Retry-After", "1")
			writeError(rw, http.StatusTooManyRequests, "rate_limited", "too many requests, please slow down")
			return
		}

		var out http.ResponseWriter = rw
		var gz *gzip.Writer
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") &&
			r.Method != http.MethodHead && r.URL.Path != "/favicon.ico" {
			gz = gzipPool.Get().(*gzip.Writer)
			gz.Reset(rw)
			rw.Header().Set("Content-Encoding", "gzip")
			rw.Header().Add("Vary", "Accept-Encoding")
			out = &gzipResponseWriter{ResponseWriter: rw, gz: gz}
			defer func() {
				_ = gz.Close()
				gz.Reset(io.Discard)
				gzipPool.Put(gz)
			}()
		}

		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic in handler", "panic", fmt.Sprint(rec), "path", r.URL.Path)
				if !rw.wrote {
					writeError(out, http.StatusInternalServerError, "internal_error", "internal server error")
				}
			}
		}()

		next.ServeHTTP(out, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.trustProxy {
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) logRequest(r *http.Request, status int, ip string, start time.Time) {
	if r.URL.Path == "/healthz" || r.URL.Path == "/favicon.ico" {
		return
	}
	s.logger.Info("request",
		"method", r.Method,
		"path", r.URL.Path,
		"query", r.URL.RawQuery,
		"status", status,
		"ip", ip,
		"duration_ms", float64(time.Since(start).Microseconds())/1000.0,
	)
}

// ---------- Rate limiter ----------

// RateLimiter is a small in-memory per-key token bucket.
type RateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	perSec    float64
	burst     float64
	lastPrune time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(perMin float64, burst int) *RateLimiter {
	if perMin <= 0 {
		return nil
	}
	if burst <= 0 {
		burst = int(perMin / 6)
		if burst < 1 {
			burst = 1
		}
	}
	return &RateLimiter{
		buckets:   map[string]*bucket{},
		perSec:    perMin / 60,
		burst:     float64(burst),
		lastPrune: time.Now(),
	}
}

func (rl *RateLimiter) Allow(key string) bool {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if now.Sub(rl.lastPrune) > time.Minute {
		for k, b := range rl.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(rl.buckets, k)
			}
		}
		rl.lastPrune = now
	}
	b, ok := rl.buckets[key]
	if !ok {
		if len(rl.buckets) > 100000 {
			for k, v := range rl.buckets {
				if now.Sub(v.last) > time.Minute {
					delete(rl.buckets, k)
				}
			}
		}
		b = &bucket{tokens: rl.burst, last: now}
		rl.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * rl.perSec
	b.last = now
	if b.tokens > rl.burst {
		b.tokens = rl.burst
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
