// Package vinstore provides read-only access to the compact NHTSA VIN template
// and WMI SQLite database.
package vinstore

import (
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"mockaddress/internal/vin"
)

var (
	ErrNoMatch     = errors.New("no VIN template matches the filters")
	ErrInvalidMake = errors.New("unknown vehicle make")
)

// Template is one row of vin_prefixes.
type Template struct {
	ID          int64
	Prefix8     string
	YearChar    string
	PlantChar   string
	WMI         string
	Make        string
	Model       string
	ModelYear   int
	VehicleType string
	Country     string
	MfrName     string
	FuelType    string
	DriveTrain  string
	SampleCount int
}

// GeneratedVIN is a complete synthetic 17-char VIN assembled from a real template.
type GeneratedVIN struct {
	VIN         string
	WMI         string
	VDS         string
	CheckDigit  string
	YearCode    string
	PlantCode   string
	Serial      string
	Make        string
	MakeDisplay string
	Model       string
	ModelYear   int
	VehicleType string
	MfrName     string
	Country     string
	FuelType    string
	DriveTrain  string
	TemplateID  int64
}

// MakeInfo describes one make in the database.
type MakeInfo struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// ModelInfo describes one model under a given make.
type ModelInfo struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	MinYear int    `json:"min_year"`
	MaxYear int    `json:"max_year"`
	Count   int64  `json:"count"`
}

// DecodedVehicle holds decoded vehicle attributes from vin_prefixes or wmi_codes.
type DecodedVehicle struct {
	Make         string `json:"make,omitempty"`
	Model        string `json:"model,omitempty"`
	ModelYear    int    `json:"model_year,omitempty"`
	VehicleType  string `json:"vehicle_type,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Country      string `json:"country,omitempty"`
	FuelType     string `json:"fuel_type,omitempty"`
	DriveTrain   string `json:"drive_train,omitempty"`
	TemplateID   int64  `json:"template_id,omitempty"`
}

// DecodeResult combines ISO 3779 validation with offline NHTSA lookup.
type DecodeResult struct {
	Validation vin.ValidationResult `json:"validation"`
	MatchLevel string               `json:"match_level"` // exact_vds_plant | exact_vds_year | vds_only | wmi_only | algorithm_only
	Vehicle    *DecodedVehicle      `json:"vehicle,omitempty"`
}

type makeRange struct {
	code         string
	name         string
	count        int64
	minID, maxID int64
}

// Store wraps the read-only mockvin.sqlite database and in-memory lookup tables.
type Store struct {
	db           *sql.DB
	path         string
	meta         map[string]string
	version      string
	makesAlpha   []MakeInfo
	makeRanges   []makeRange
	makeIndex    map[string]int
	cum          []int64
	total        int64
	wmiCount     int64
	minYear      int
	maxYear      int
	vehicleTypes []string
}

const tplColumns = `
	id, prefix8, year_char, plant_char, wmi, make, model, model_year,
	vehicle_type, country, mfr_name, fuel_type, drive_train, sample_count`

type scanner interface {
	Scan(dest ...any) error
}

// Open opens mockvin.sqlite read-only and loads make ranges into memory.
func Open(path string, cacheMB int) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("open vin db: %w", err)
	}
	if cacheMB <= 0 {
		cacheMB = 8
	}
	dsn := fmt.Sprintf(
		"file:%s?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=cache_size(-%d)&_pragma=mmap_size(33554432)",
		filepath.ToSlash(abs), cacheMB*1024,
	)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open vin db: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping vin db: %w", err)
	}

	s := &Store{
		db:        db,
		path:      abs,
		meta:      map[string]string{},
		makeIndex: map[string]int{},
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
		return fmt.Errorf("read vin meta: %w", err)
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return err
		}
		s.meta[k] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	s.version = s.meta["db_version"]
	s.minYear, _ = strconv.Atoi(s.meta["min_year"])
	s.maxYear, _ = strconv.Atoi(s.meta["max_year"])

	rows, err = s.db.QueryContext(ctx, `SELECT make, count, min_id, max_id FROM make_stats ORDER BY make`)
	if err != nil {
		return fmt.Errorf("read make_stats: %w", err)
	}
	for rows.Next() {
		var r makeRange
		if err := rows.Scan(&r.code, &r.count, &r.minID, &r.maxID); err != nil {
			rows.Close()
			return err
		}
		if r.maxID-r.minID+1 != r.count {
			rows.Close()
			return fmt.Errorf("make %s id range is not contiguous", r.code)
		}
		r.name = vin.DisplayMake(r.code)
		s.makeIndex[r.code] = len(s.makeRanges)
		s.makeRanges = append(s.makeRanges, r)
		s.cum = append(s.cum, r.count)
		s.total += r.count
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := 1; i < len(s.cum); i++ {
		s.cum[i] += s.cum[i-1]
	}

	s.makesAlpha = make([]MakeInfo, 0, len(s.makeRanges))
	for _, r := range s.makeRanges {
		s.makesAlpha = append(s.makesAlpha, MakeInfo{Code: r.code, Name: r.name, Count: r.count})
	}
	sort.Slice(s.makesAlpha, func(i, j int) bool {
		return strings.ToLower(s.makesAlpha[i].Name) < strings.ToLower(s.makesAlpha[j].Name)
	})

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM wmi_codes`).Scan(&s.wmiCount); err != nil {
		return fmt.Errorf("count wmi_codes: %w", err)
	}

	vtRows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT vehicle_type FROM vin_prefixes WHERE vehicle_type <> '' ORDER BY vehicle_type`)
	if err != nil {
		return fmt.Errorf("read vehicle types: %w", err)
	}
	defer vtRows.Close()
	for vtRows.Next() {
		var vt string
		if err := vtRows.Scan(&vt); err != nil {
			return err
		}
		s.vehicleTypes = append(s.vehicleTypes, vt)
	}
	return vtRows.Err()
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// Version returns the database build version string.
func (s *Store) Version() string { return s.version }

// TotalTemplates returns the total number of VIN templates.
func (s *Store) TotalTemplates() int64 { return s.total }

// WMICount returns the number of official vPIC WMI entries.
func (s *Store) WMICount() int64 { return s.wmiCount }

// YearRange returns the configured [minYear, maxYear] span of vin_prefixes.
func (s *Store) YearRange() (int, int) { return s.minYear, s.maxYear }

// Makes returns all makes sorted alphabetically by display name.
func (s *Store) Makes() []MakeInfo {
	out := make([]MakeInfo, len(s.makesAlpha))
	copy(out, s.makesAlpha)
	return out
}

// VehicleTypes returns all distinct vehicle types available for filtering.
func (s *Store) VehicleTypes() []string {
	out := make([]string, len(s.vehicleTypes))
	copy(out, s.vehicleTypes)
	return out
}

// ValidMake reports whether makeCode exists in the database.
func (s *Store) ValidMake(makeCode string) bool {
	_, ok := s.makeIndex[strings.ToUpper(strings.TrimSpace(makeCode))]
	return ok
}

// Models returns all distinct models for a make, sorted alphabetically.
func (s *Store) Models(ctx context.Context, makeCode string) ([]ModelInfo, error) {
	mk := strings.ToUpper(strings.TrimSpace(makeCode))
	if _, ok := s.makeIndex[mk]; !ok {
		return nil, ErrInvalidMake
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT model, MIN(model_year), MAX(model_year), COUNT(*)
		 FROM vin_prefixes WHERE make = ? GROUP BY model ORDER BY model`, mk)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var models []ModelInfo
	for rows.Next() {
		var m ModelInfo
		if err := rows.Scan(&m.Code, &m.MinYear, &m.MaxYear, &m.Count); err != nil {
			return nil, err
		}
		m.Name = vin.DisplayModel(m.Code)
		models = append(models, m)
	}
	return models, rows.Err()
}

// RandomParams describes a random synthetic VIN request.
type RandomParams struct {
	Make        string
	Model       string
	Year        int
	YearFrom    int
	YearTo      int
	VehicleType string
	Count       int
	Seed        int64
	HasSeed     bool
}

// RandomResult is the outcome of a random synthetic VIN request.
type RandomResult struct {
	Vehicles []GeneratedVIN
	Seed     int64
	Total    int64
}

// Random generates Count valid synthetic 17-char VINs matching the filters.
func (s *Store) Random(ctx context.Context, p RandomParams) (*RandomResult, error) {
	mk := strings.ToUpper(strings.TrimSpace(p.Make))
	model := strings.ToUpper(strings.TrimSpace(p.Model))
	vtype := strings.TrimSpace(p.VehicleType)

	if mk != "" {
		if _, ok := s.makeIndex[mk]; !ok {
			return nil, ErrInvalidMake
		}
	}
	if p.Count < 1 {
		p.Count = 1
	}

	seed := p.Seed
	if !p.HasSeed {
		seed = randomSeed()
	}
	rng := rand.New(rand.NewPCG(uint64(seed), 0x9e3779b97f4a7c15))
	res := &RandomResult{Seed: seed}

	var templates []Template

	// Case 1: fast O(1) path when only optional make is specified.
	if model == "" && p.Year == 0 && p.YearFrom == 0 && p.YearTo == 0 && vtype == "" {
		if mk == "" {
			res.Total = s.total
			if res.Total == 0 {
				return nil, ErrNoMatch
			}
			ordinals := pickOrdinals(rng, res.Total, p.Count)
			for _, ord := range ordinals {
				idx := sort.Search(len(s.cum), func(i int) bool { return s.cum[i] > ord })
				if idx >= len(s.makeRanges) {
					idx = len(s.makeRanges) - 1
				}
				var prev int64
				if idx > 0 {
					prev = s.cum[idx-1]
				}
				id := s.makeRanges[idx].minID + (ord - prev)
				t, err := s.byID(ctx, id)
				if err != nil {
					return nil, err
				}
				templates = append(templates, t)
			}
		} else {
			r := s.makeRanges[s.makeIndex[mk]]
			res.Total = r.count
			if res.Total == 0 {
				return nil, ErrNoMatch
			}
			offsets := pickOrdinals(rng, res.Total, p.Count)
			for _, off := range offsets {
				t, err := s.byID(ctx, r.minID+off)
				if err != nil {
					return nil, err
				}
				templates = append(templates, t)
			}
		}
	} else {
		// Case 2: filtered indexed query.
		var conds []string
		var args []any
		if mk != "" {
			conds = append(conds, "make = ?")
			args = append(args, mk)
		}
		if model != "" {
			conds = append(conds, "model = ?")
			args = append(args, model)
		}
		if p.Year > 0 {
			conds = append(conds, "model_year = ?")
			args = append(args, p.Year)
		} else {
			if p.YearFrom > 0 {
				conds = append(conds, "model_year >= ?")
				args = append(args, p.YearFrom)
			}
			if p.YearTo > 0 {
				conds = append(conds, "model_year <= ?")
				args = append(args, p.YearTo)
			}
		}
		if vtype != "" {
			conds = append(conds, "lower(vehicle_type) = lower(?)")
			args = append(args, vtype)
		}
		where := " WHERE " + strings.Join(conds, " AND ")

		if err := s.db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM vin_prefixes"+where, args...).Scan(&res.Total); err != nil {
			return nil, err
		}
		if res.Total == 0 {
			return nil, ErrNoMatch
		}

		offsets := pickOrdinals(rng, res.Total, p.Count)
		q := "SELECT " + tplColumns + " FROM vin_prefixes" + where + " ORDER BY id LIMIT 1 OFFSET ?"
		qargs := append(append([]any{}, args...), int64(0))
		offIdx := len(args)
		for _, off := range offsets {
			qargs[offIdx] = off
			t, err := scanTemplate(s.db.QueryRowContext(ctx, q, qargs...))
			if err != nil {
				return nil, err
			}
			templates = append(templates, t)
		}
	}

	seen := make(map[string]struct{}, len(templates))
	for _, tpl := range templates {
		var full string
		var err error
		for attempt := 0; attempt < 8; attempt++ {
			full, err = vin.BuildFromTemplate(rng, tpl.Prefix8, tpl.YearChar[0], tpl.PlantChar[0])
			if err != nil {
				return nil, err
			}
			if _, dup := seen[full]; !dup {
				seen[full] = struct{}{}
				break
			}
		}
		res.Vehicles = append(res.Vehicles, GeneratedVIN{
			VIN:         full,
			WMI:         tpl.WMI,
			VDS:         tpl.Prefix8[3:8],
			CheckDigit:  string(full[8]),
			YearCode:    tpl.YearChar,
			PlantCode:   tpl.PlantChar,
			Serial:      full[11:17],
			Make:        tpl.Make,
			MakeDisplay: vin.DisplayMake(tpl.Make),
			Model:       vin.DisplayModel(tpl.Model),
			ModelYear:   tpl.ModelYear,
			VehicleType: tpl.VehicleType,
			MfrName:     tpl.MfrName,
			Country:     tpl.Country,
			FuelType:    tpl.FuelType,
			DriveTrain:  tpl.DriveTrain,
			TemplateID:  tpl.ID,
		})
	}
	return res, nil
}

// Decode validates rawVIN and enriches it with offline NHTSA template / WMI lookup.
func (s *Store) Decode(ctx context.Context, rawVIN string) (*DecodeResult, error) {
	val := vin.Validate(rawVIN)
	out := &DecodeResult{
		Validation: val,
		MatchLevel: "algorithm_only",
	}
	norm := val.Normalized

	// Tier 1-3: lookup in vin_prefixes when at least prefix8 is present.
	if len(norm) >= 8 {
		prefix8 := norm[:8]
		var tpl Template
		var err error
		if len(norm) >= 11 {
			err = s.findExact(ctx,
				"WHERE prefix8 = ? AND year_char = ? AND plant_char = ? ORDER BY sample_count DESC LIMIT 1",
				&tpl, prefix8, string(norm[9]), string(norm[10]))
			if err == nil {
				out.MatchLevel = "exact_vds_plant"
				out.Vehicle = templateToDecoded(tpl, val.ModelYear)
				return out, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		if len(norm) >= 10 {
			err = s.findExact(ctx,
				"WHERE prefix8 = ? AND year_char = ? ORDER BY sample_count DESC LIMIT 1",
				&tpl, prefix8, string(norm[9]))
			if err == nil {
				out.MatchLevel = "exact_vds_year"
				out.Vehicle = templateToDecoded(tpl, val.ModelYear)
				return out, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		err = s.findExact(ctx,
			"WHERE prefix8 = ? ORDER BY sample_count DESC LIMIT 1",
			&tpl, prefix8)
		if err == nil {
			out.MatchLevel = "vds_only"
			out.Vehicle = templateToDecoded(tpl, val.ModelYear)
			return out, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	// Tier 4: fallback to official vPIC wmi_codes (6-char low-volume first, then 3-char).
	if len(norm) >= 3 {
		candidates := make([]string, 0, 2)
		if len(norm) == 17 && norm[2] == '9' {
			candidates = append(candidates, norm[:3]+norm[11:14])
		}
		candidates = append(candidates, norm[:3])
		for _, wmi := range candidates {
			var mfr, mk, vt, country string
			err := s.db.QueryRowContext(ctx,
				`SELECT manufacturer, make, vehicle_type, country FROM wmi_codes WHERE wmi = ?`, wmi).
				Scan(&mfr, &mk, &vt, &country)
			if err == nil {
				out.MatchLevel = "wmi_only"
				out.Vehicle = &DecodedVehicle{
					Make:         vin.DisplayMake(mk),
					ModelYear:    val.ModelYear,
					VehicleType:  vt,
					Manufacturer: mfr,
					Country:      country,
				}
				return out, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
	}

	// Tier 5: algorithm-only fallback (still provides year/country hint if decodable).
	if val.ModelYear > 0 || val.CountryHint != "" {
		out.Vehicle = &DecodedVehicle{
			ModelYear: val.ModelYear,
			Country:   val.CountryHint,
		}
	}
	return out, nil
}

func (s *Store) findExact(ctx context.Context, clause string, dst *Template, args ...any) error {
	t, err := scanTemplate(s.db.QueryRowContext(ctx, "SELECT "+tplColumns+" FROM vin_prefixes "+clause, args...))
	if err != nil {
		return err
	}
	*dst = t
	return nil
}

func templateToDecoded(t Template, decodedYear int) *DecodedVehicle {
	yr := decodedYear
	if yr == 0 {
		yr = t.ModelYear
	}
	return &DecodedVehicle{
		Make:         vin.DisplayMake(t.Make),
		Model:        vin.DisplayModel(t.Model),
		ModelYear:    yr,
		VehicleType:  t.VehicleType,
		Manufacturer: t.MfrName,
		Country:      t.Country,
		FuelType:     t.FuelType,
		DriveTrain:   t.DriveTrain,
		TemplateID:   t.ID,
	}
}

func (s *Store) byID(ctx context.Context, id int64) (Template, error) {
	return scanTemplate(s.db.QueryRowContext(ctx, "SELECT "+tplColumns+" FROM vin_prefixes WHERE id = ?", id))
}

func scanTemplate(sc scanner) (Template, error) {
	var t Template
	err := sc.Scan(
		&t.ID, &t.Prefix8, &t.YearChar, &t.PlantChar, &t.WMI, &t.Make, &t.Model,
		&t.ModelYear, &t.VehicleType, &t.Country, &t.MfrName, &t.FuelType,
		&t.DriveTrain, &t.SampleCount,
	)
	return t, err
}

// pickOrdinals draws count indices from [0, total). For the first min(count, total)
// items it draws without replacement via lazy Fisher-Yates; if count > total,
// remaining slots draw uniformly with replacement (each still receives an
// independent synthetic 6-digit serial).
func pickOrdinals(rng *rand.Rand, total int64, count int) []int64 {
	distinct := count
	if int64(distinct) > total {
		distinct = int(total)
	}
	out := make([]int64, 0, count)
	swaps := make(map[int64]int64, distinct)
	for i := int64(0); i < int64(distinct); i++ {
		j := i + rng.Int64N(total-i)
		vi, ok := swaps[i]
		if !ok {
			vi = i
		}
		vj, ok := swaps[j]
		if !ok {
			vj = j
		}
		swaps[i] = vj
		swaps[j] = vi
		out = append(out, vj)
	}
	for len(out) < count {
		out = append(out, rng.Int64N(total))
	}
	return out
}

func randomSeed() int64 {
	var b [8]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		return time.Now().UnixNano() & 0x7fffffffffffffff
	}
	return int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
}
