// Package zipstore provides read-only lookup for US ZIP codes, IANA timezones,
// and NANPA telephone area codes.
package zipstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata"

	_ "modernc.org/sqlite"

	"mockaddress/internal/format"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrInvalidZip      = errors.New("invalid zip code")
	ErrInvalidAreaCode = errors.New("invalid area code")
	ErrInvalidQuery    = errors.New("invalid search query")
)

// TimeInfo describes the live timezone state for an IANA location.
type TimeInfo struct {
	Timezone         string `json:"timezone"`
	Abbreviation     string `json:"abbreviation"`
	UTCOffset        string `json:"utc_offset"`
	UTCOffsetSeconds int    `json:"utc_offset_seconds"`
	IsDST            bool   `json:"is_dst"`
	ObservesDST      bool   `json:"observes_dst"`
	LocalTime        string `json:"local_time"`
	LocalDate        string `json:"local_date"`
	LocalClock       string `json:"local_clock"`
}

// ZipRecord holds full metadata for one US ZIP code.
type ZipRecord struct {
	Zip              string    `json:"zip"`
	ZipType          string    `json:"zip_type"`
	Active           bool      `json:"active"`
	City             string    `json:"city"`
	AcceptableCities []string  `json:"acceptable_cities,omitempty"`
	State            string    `json:"state"`
	StateName        string    `json:"state_name"`
	County           string    `json:"county,omitempty"`
	Timezone         string    `json:"timezone,omitempty"`
	Time             *TimeInfo `json:"time,omitempty"`
	AreaCodes        []string  `json:"area_codes,omitempty"`
	Latitude         *float64  `json:"latitude,omitempty"`
	Longitude        *float64  `json:"longitude,omitempty"`
	AddressCount     int64     `json:"address_count"`
}

// AreaCodeSummary is one row from area_code_stats.
type AreaCodeSummary struct {
	AreaCode        string    `json:"area_code"`
	ZipCount        int64     `json:"zip_count"`
	States          []string  `json:"states"`
	PrimaryState    string    `json:"primary_state"`
	PrimaryStateName string   `json:"primary_state_name"`
	PrimaryCity     string    `json:"primary_city"`
	TopCities       []string  `json:"top_cities"`
	Timezones       []string  `json:"timezones,omitempty"`
	PrimaryTimezone string    `json:"primary_timezone,omitempty"`
	Time            *TimeInfo `json:"time,omitempty"`
}

// AreaCodeDetail combines area code summary with matching ZIP codes.
type AreaCodeDetail struct {
	AreaCodeSummary
	Zips []ZipRecord `json:"zips"`
}

// TimezoneSummary describes one US IANA timezone with live clock info.
type TimezoneSummary struct {
	Timezone  string   `json:"timezone"`
	ZipCount  int64    `json:"zip_count"`
	States    []string `json:"states"`
	TopCities []string `json:"top_cities"`
	Time      TimeInfo `json:"time"`
}

// Store wraps the read-only mockzip SQLite database and cached IANA locations.
type Store struct {
	db            *sql.DB
	path          string
	version       string
	zipCount      int64
	areaCodeCount int64
	timezoneCount int64
	locs          map[string]*time.Location
}

// Open opens the read-only ZIP metadata SQLite database and preloads its
// distinct IANA timezone locations into memory.
func Open(path string, cacheMB int) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("open zip db: %w", err)
	}
	if cacheMB <= 0 {
		cacheMB = 4
	}
	dsn := fmt.Sprintf(
		"file:%s?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=cache_size(-%d)",
		filepath.ToSlash(abs), cacheMB*1024,
	)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open zip db: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping zip db: %w", err)
	}

	s := &Store{
		db:   db,
		path: abs,
		locs: make(map[string]*time.Location, 48),
	}
	if err := s.load(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM meta`)
	if err != nil {
		return fmt.Errorf("read zip meta: %w", err)
	}
	meta := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return err
		}
		meta[k] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	s.version = meta["db_version"]

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM zips`).Scan(&s.zipCount); err != nil {
		return fmt.Errorf("count zips: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM area_code_stats`).Scan(&s.areaCodeCount); err != nil {
		return fmt.Errorf("count area_code_stats: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM timezone_stats`).Scan(&s.timezoneCount); err != nil {
		return fmt.Errorf("count timezone_stats: %w", err)
	}

	tzRows, err := s.db.QueryContext(ctx, `SELECT timezone FROM timezone_stats`)
	if err != nil {
		return fmt.Errorf("load timezones: %w", err)
	}
	defer tzRows.Close()
	for tzRows.Next() {
		var tz string
		if err := tzRows.Scan(&tz); err != nil {
			return err
		}
		if loc, err := time.LoadLocation(tz); err == nil {
			s.locs[tz] = loc
		}
	}
	return tzRows.Err()
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error { return s.db.Close() }

// Version returns the database build version string.
func (s *Store) Version() string { return s.version }

// ZipCount returns the number of ZIP code records.
func (s *Store) ZipCount() int64 { return s.zipCount }

// AreaCodeCount returns the number of distinct NANPA area codes.
func (s *Store) AreaCodeCount() int64 { return s.areaCodeCount }

// TimezoneCount returns the number of distinct IANA timezones.
func (s *Store) TimezoneCount() int64 { return s.timezoneCount }

// BuildTimeInfo computes live clock, UTC offset, and DST flags for tz at now.
func (s *Store) BuildTimeInfo(tz string, now time.Time) *TimeInfo {
	if tz == "" {
		return nil
	}
	loc, ok := s.locs[tz]
	if !ok {
		var err error
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return nil
		}
	}
	local := now.In(loc)
	abbr, offsetSec := local.Zone()
	jan := time.Date(local.Year(), time.January, 1, 12, 0, 0, 0, loc)
	jul := time.Date(local.Year(), time.July, 1, 12, 0, 0, 0, loc)
	_, janOff := jan.Zone()
	_, julOff := jul.Zone()
	observesDST := janOff != julOff

	return &TimeInfo{
		Timezone:         tz,
		Abbreviation:     abbr,
		UTCOffset:        formatUTCOffset(offsetSec),
		UTCOffsetSeconds: offsetSec,
		IsDST:            local.IsDST(),
		ObservesDST:      observesDST,
		LocalTime:        local.Format(time.RFC3339),
		LocalDate:        local.Format("2006-01-02"),
		LocalClock:       local.Format("03:04:05 PM"),
	}
}

func formatUTCOffset(seconds int) string {
	sign := "+"
	if seconds < 0 {
		sign = "-"
		seconds = -seconds
	}
	hours := seconds / 3600
	mins := (seconds % 3600) / 60
	return fmt.Sprintf("UTC%s%02d:%02d", sign, hours, mins)
}

const zipColumns = `
	zip, zip_type, active, city, acceptable_cities, state, county,
	timezone, area_codes, latitude, longitude, address_count`

type scanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanZip(sc scanner, now time.Time) (ZipRecord, error) {
	var r ZipRecord
	var active int
	var accStr, acStr string
	var lat, lng sql.NullFloat64
	err := sc.Scan(
		&r.Zip, &r.ZipType, &active, &r.City, &accStr, &r.State, &r.County,
		&r.Timezone, &acStr, &lat, &lng, &r.AddressCount,
	)
	if err != nil {
		return r, err
	}
	r.Active = active != 0
	r.StateName = stateLabel(r.State)
	r.AcceptableCities = splitPipe(accStr)
	r.AreaCodes = splitComma(acStr)
	if lat.Valid {
		v := lat.Float64
		r.Latitude = &v
	}
	if lng.Valid {
		v := lng.Float64
		r.Longitude = &v
	}
	if r.Timezone != "" {
		r.Time = s.BuildTimeInfo(r.Timezone, now)
	}
	return r, nil
}

// LookupZip fetches metadata + live timezone for one 5-digit ZIP code.
func (s *Store) LookupZip(ctx context.Context, zip string) (*ZipRecord, error) {
	zip = strings.TrimSpace(zip)
	if !IsValidZip(zip) {
		return nil, ErrInvalidZip
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+zipColumns+` FROM zips WHERE zip = ?`, zip)
	rec, err := s.scanZip(row, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// LookupAreaCode fetches reverse lookup info + sample ZIPs for a 3-digit area code.
func (s *Store) LookupAreaCode(ctx context.Context, code string, limit int) (*AreaCodeDetail, error) {
	code = strings.TrimSpace(code)
	if !IsValidAreaCode(code) {
		return nil, ErrInvalidAreaCode
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}

	now := time.Now()
	var sum AreaCodeSummary
	var statesStr, citiesStr, tzStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT area_code, zip_count, states, primary_state, primary_city,
		       top_cities, timezones, primary_timezone
		FROM area_code_stats
		WHERE area_code = ?`, code).Scan(
		&sum.AreaCode, &sum.ZipCount, &statesStr, &sum.PrimaryState,
		&sum.PrimaryCity, &citiesStr, &tzStr, &sum.PrimaryTimezone,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sum.States = splitComma(statesStr)
	sum.PrimaryStateName = stateLabel(sum.PrimaryState)
	sum.TopCities = splitPipe(citiesStr)
	sum.Timezones = splitComma(tzStr)
	if sum.PrimaryTimezone != "" {
		sum.Time = s.BuildTimeInfo(sum.PrimaryTimezone, now)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT z.zip, z.zip_type, z.active, z.city, z.acceptable_cities, z.state, z.county,
		       z.timezone, z.area_codes, z.latitude, z.longitude, z.address_count
		FROM zip_area_codes a
		JOIN zips z ON z.zip = a.zip
		WHERE a.area_code = ?
		ORDER BY (z.zip_type = 'STANDARD') DESC, z.address_count DESC, z.zip ASC
		LIMIT ?`, code, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	zips := make([]ZipRecord, 0, limit)
	for rows.Next() {
		r, err := s.scanZip(rows, now)
		if err != nil {
			return nil, err
		}
		zips = append(zips, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &AreaCodeDetail{
		AreaCodeSummary: sum,
		Zips:            zips,
	}, nil
}

// ListAreaCodes returns all NANPA area codes, optionally filtered by 2-letter state.
func (s *Store) ListAreaCodes(ctx context.Context, state string) ([]AreaCodeSummary, error) {
	state = strings.ToUpper(strings.TrimSpace(state))
	now := time.Now()

	var (
		rows *sql.Rows
		err  error
	)
	if state == "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT area_code, zip_count, states, primary_state, primary_city,
			       top_cities, timezones, primary_timezone
			FROM area_code_stats
			ORDER BY area_code ASC`)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT area_code, zip_count, states, primary_state, primary_city,
			       top_cities, timezones, primary_timezone
			FROM area_code_stats
			WHERE primary_state = ? OR (',' || states || ',') LIKE ?
			ORDER BY area_code ASC`, state, "%,"+state+",%")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AreaCodeSummary
	for rows.Next() {
		var sum AreaCodeSummary
		var statesStr, citiesStr, tzStr string
		if err := rows.Scan(
			&sum.AreaCode, &sum.ZipCount, &statesStr, &sum.PrimaryState,
			&sum.PrimaryCity, &citiesStr, &tzStr, &sum.PrimaryTimezone,
		); err != nil {
			return nil, err
		}
		sum.States = splitComma(statesStr)
		sum.PrimaryStateName = stateLabel(sum.PrimaryState)
		sum.TopCities = splitPipe(citiesStr)
		sum.Timezones = splitComma(tzStr)
		if sum.PrimaryTimezone != "" {
			sum.Time = s.BuildTimeInfo(sum.PrimaryTimezone, now)
		}
		out = append(out, sum)
	}
	return out, rows.Err()
}

// ListTimezones returns all US IANA timezones with live local time & DST flags.
func (s *Store) ListTimezones(ctx context.Context) ([]TimezoneSummary, error) {
	now := time.Now()
	rows, err := s.db.QueryContext(ctx, `
		SELECT timezone, zip_count, states, top_cities
		FROM timezone_stats
		ORDER BY zip_count DESC, timezone ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TimezoneSummary
	for rows.Next() {
		var tz TimezoneSummary
		var statesStr, citiesStr string
		if err := rows.Scan(&tz.Timezone, &tz.ZipCount, &statesStr, &citiesStr); err != nil {
			return nil, err
		}
		tz.States = splitComma(statesStr)
		tz.TopCities = splitPipe(citiesStr)
		if ti := s.BuildTimeInfo(tz.Timezone, now); ti != nil {
			tz.Time = *ti
		}
		out = append(out, tz)
	}
	return out, rows.Err()
}

// Search searches ZIP codes by ZIP prefix, city name, "City, ST", or county.
func (s *Store) Search(ctx context.Context, query, state string, limit int) ([]ZipRecord, error) {
	q := strings.TrimSpace(query)
	st := strings.ToUpper(strings.TrimSpace(state))
	if q == "" && st == "" {
		return nil, ErrInvalidQuery
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}

	// Support "Austin, TX" or "Beverly Hills CA" when state filter isn't set.
	if st == "" && q != "" && !isAllDigits(q) {
		q, st = splitCityState(q)
	}

	now := time.Now()
	var (
		rows *sql.Rows
		err  error
	)

	switch {
	case q != "" && isAllDigits(q):
		if len(q) > 5 {
			return nil, ErrInvalidZip
		}
		if len(q) == 5 {
			if st != "" {
				rows, err = s.db.QueryContext(ctx,
					`SELECT `+zipColumns+` FROM zips WHERE zip = ? AND state = ? LIMIT ?`, q, st, limit)
			} else {
				rows, err = s.db.QueryContext(ctx,
					`SELECT `+zipColumns+` FROM zips WHERE zip = ? LIMIT ?`, q, limit)
			}
		} else {
			pfx := q + "%"
			if st != "" {
				rows, err = s.db.QueryContext(ctx, `
					SELECT `+zipColumns+` FROM zips
					WHERE zip LIKE ? AND state = ?
					ORDER BY (zip_type = 'STANDARD') DESC, address_count DESC, zip ASC
					LIMIT ?`, pfx, st, limit)
			} else {
				rows, err = s.db.QueryContext(ctx, `
					SELECT `+zipColumns+` FROM zips
					WHERE zip LIKE ?
					ORDER BY (zip_type = 'STANDARD') DESC, address_count DESC, zip ASC
					LIMIT ?`, pfx, limit)
			}
		}

	case q == "" && st != "":
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+zipColumns+` FROM zips
			WHERE state = ?
			ORDER BY (zip_type = 'STANDARD') DESC, address_count DESC, zip ASC
			LIMIT ?`, st, limit)

	default:
		norm := strings.Join(strings.Fields(strings.ToUpper(q)), " ")
		pfx := norm + "%"
		contains := "%" + norm + "%"
		if st != "" {
			rows, err = s.db.QueryContext(ctx, `
				SELECT `+zipColumns+` FROM zips
				WHERE state = ?
				  AND (city_norm LIKE ? OR acceptable_norm LIKE ? OR county_norm LIKE ?)
				ORDER BY
					(city_norm = ?) DESC,
					(city_norm LIKE ?) DESC,
					(zip_type = 'STANDARD') DESC,
					address_count DESC,
					zip ASC
				LIMIT ?`, st, contains, contains, contains, norm, pfx, limit)
		} else {
			rows, err = s.db.QueryContext(ctx, `
				SELECT `+zipColumns+` FROM zips
				WHERE city_norm LIKE ? OR acceptable_norm LIKE ? OR county_norm LIKE ?
				ORDER BY
					(city_norm = ?) DESC,
					(city_norm LIKE ?) DESC,
					(zip_type = 'STANDARD') DESC,
					address_count DESC,
					zip ASC
				LIMIT ?`, contains, contains, contains, norm, pfx, limit)
		}
	}

	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ZipRecord, 0, limit)
	for rows.Next() {
		r, err := s.scanZip(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// IsValidZip reports whether s is a 5-digit US ZIP code.
func IsValidZip(s string) bool {
	return len(s) == 5 && isAllDigits(s)
}

// IsValidAreaCode reports whether s is a 3-digit NANPA area code.
func IsValidAreaCode(s string) bool {
	return len(s) == 3 && isAllDigits(s)
}

func isAllDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitPipe(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitComma(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

var extraTerritories = map[string]string{
	"PR": "Puerto Rico",
	"VI": "U.S. Virgin Islands",
	"GU": "Guam",
	"AS": "American Samoa",
	"MP": "Northern Mariana Islands",
	"FM": "Federated States of Micronesia",
	"MH": "Marshall Islands",
	"PW": "Palau",
	"AA": "Armed Forces Americas",
	"AE": "Armed Forces Europe",
	"AP": "Armed Forces Pacific",
}

func stateLabel(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if name := format.StateName(code); name != "" && name != code {
		return name
	}
	if name, ok := extraTerritories[code]; ok {
		return name
	}
	return code
}

func isKnownStateOrTerritory(code string) bool {
	if len(code) != 2 {
		return false
	}
	if name := format.StateName(code); name != "" && name != code {
		return true
	}
	_, ok := extraTerritories[code]
	return ok
}

func splitCityState(q string) (string, string) {
	if idx := strings.LastIndex(q, ","); idx > 0 {
		left := strings.TrimSpace(q[:idx])
		right := strings.ToUpper(strings.TrimSpace(q[idx+1:]))
		if isKnownStateOrTerritory(right) && left != "" {
			return left, right
		}
	}
	fields := strings.Fields(q)
	if len(fields) >= 2 {
		last := strings.ToUpper(fields[len(fields)-1])
		if isKnownStateOrTerritory(last) {
			return strings.Join(fields[:len(fields)-1], " "), last
		}
	}
	return q, ""
}
