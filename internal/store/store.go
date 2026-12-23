// Package store provides read-only access to the compact mock address SQLite DB.
package store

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
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"mockaddress/internal/format"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidState = errors.New("invalid state code")
	ErrInvalidZip   = errors.New("invalid zip code")
	ErrNoMatch      = errors.New("no address matches the filters")
)

// Address is one row of the sampled real-address table, enriched with ZIP metadata.
type Address struct {
	ID        int64
	Number    string
	Street    string
	Street2   string
	City      string
	State     string
	Zip       string
	County    string
	Latitude  *float64
	Longitude *float64
	SourceID  int64
}

// StateInfo is a state with its number of sampled addresses.
type StateInfo struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// ZipDetail is the data returned for a single ZIP lookup.
type ZipDetail struct {
	Zip          string
	City         string
	State        string
	County       string
	Latitude     *float64
	Longitude    *float64
	AddressCount int64
	Addresses    []Address
}

type stateRange struct {
	code         string
	name         string
	count        int64
	minID, maxID int64
}

// Store wraps the read-only SQLite database and small in-memory lookup tables.
type Store struct {
	db          *sql.DB
	path        string
	meta        map[string]string
	version     string
	statesAlpha []StateInfo
	stateRanges []stateRange // sorted by state code
	stateIndex  map[string]int
	cum         []int64 // cumulative counts over stateRanges
	total       int64
	zipCount    int64
}

const addrColumns = `
	a.id, a.number, a.street, a.street2, a.city, a.state, a.zip,
	COALESCE(z.county, ''), z.latitude, z.longitude, a.source_id`

const addrFrom = `
	FROM addresses a LEFT JOIN zipcodes z ON z.zip = a.zip`

type scanner interface {
	Scan(dest ...any) error
}

// Open opens the database read-only and loads lookup tables into memory.
func Open(path string, cacheMB int) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if cacheMB <= 0 {
		cacheMB = 32
	}
	dsn := fmt.Sprintf(
		"file:%s?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=cache_size(-%d)&_pragma=mmap_size(67108864)",
		filepath.ToSlash(abs), cacheMB*1024,
	)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}

	s := &Store{db: db, path: abs, meta: map[string]string{}, stateIndex: map[string]int{}}
	if err := s.load(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM meta`)
	if err != nil {
		return fmt.Errorf("read meta: %w", err)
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

	rows, err = s.db.QueryContext(ctx, `SELECT state, count, min_id, max_id FROM state_stats ORDER BY state`)
	if err != nil {
		return fmt.Errorf("read state_stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r stateRange
		if err := rows.Scan(&r.code, &r.count, &r.minID, &r.maxID); err != nil {
			return err
		}
		if r.maxID-r.minID+1 != r.count {
			return fmt.Errorf("state %s id range is not contiguous", r.code)
		}
		r.name = format.StateName(r.code)
		s.stateIndex[r.code] = len(s.stateRanges)
		s.stateRanges = append(s.stateRanges, r)
		s.cum = append(s.cum, r.count)
		s.total += r.count
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := 1; i < len(s.cum); i++ {
		s.cum[i] += s.cum[i-1]
	}
	s.statesAlpha = make([]StateInfo, 0, len(s.stateRanges))
	for _, r := range s.stateRanges {
		s.statesAlpha = append(s.statesAlpha, StateInfo{Code: r.code, Name: r.name, Count: r.count})
	}
	sort.Slice(s.statesAlpha, func(i, j int) bool { return s.statesAlpha[i].Name < s.statesAlpha[j].Name })

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM zipcodes`).Scan(&s.zipCount); err != nil {
		return fmt.Errorf("count zipcodes: %w", err)
	}
	return nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// Version returns the database build version string.
func (s *Store) Version() string { return s.version }

// Meta returns a copy of the meta table.
func (s *Store) Meta() map[string]string {
	out := make(map[string]string, len(s.meta))
	for k, v := range s.meta {
		out[k] = v
	}
	return out
}

// TotalAddresses returns the number of sampled addresses.
func (s *Store) TotalAddresses() int64 { return s.total }

// ZipCount returns the number of ZIP metadata rows.
func (s *Store) ZipCount() int64 { return s.zipCount }

// States returns all states that have addresses, sorted by full name.
func (s *Store) States() []StateInfo {
	out := make([]StateInfo, len(s.statesAlpha))
	copy(out, s.statesAlpha)
	return out
}

// ValidState reports whether code is one of the 50 states + DC.
func (s *Store) ValidState(code string) bool {
	_, ok := s.stateIndex[strings.ToUpper(strings.TrimSpace(code))]
	return ok
}

// Cities returns the distinct raw (uppercase) city names of a state.
func (s *Store) Cities(ctx context.Context, state string) ([]string, error) {
	state = strings.ToUpper(strings.TrimSpace(state))
	if _, ok := s.stateIndex[state]; !ok {
		return nil, ErrInvalidState
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT city FROM addresses WHERE state = ? ORDER BY city`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cities []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cities = append(cities, c)
	}
	return cities, rows.Err()
}

// RandomParams describes a random address request. State, City and Zip are
// optional; City and Zip may be combined with each other or with State.
type RandomParams struct {
	State   string
	City    string
	Zip     string
	Count   int
	Seed    int64
	HasSeed bool
}

// RandomResult is the outcome of a random address request.
type RandomResult struct {
	Addresses []Address
	Seed      int64
	Total     int64
}

// Random selects Count addresses matching the filters. With HasSeed the
// selection is deterministic for a given database version.
func (s *Store) Random(ctx context.Context, p RandomParams) (*RandomResult, error) {
	state := strings.ToUpper(strings.TrimSpace(p.State))
	city := strings.ToUpper(strings.TrimSpace(p.City))
	zip := strings.TrimSpace(p.Zip)

	if state != "" {
		if _, ok := s.stateIndex[state]; !ok {
			return nil, ErrInvalidState
		}
	}
	if zip != "" && !validZip(zip) {
		return nil, ErrInvalidZip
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

	// Case 1: no city/zip filter -> O(1) selection through per-state id ranges.
	if city == "" && zip == "" {
		if state == "" {
			res.Total = s.total
			if res.Total == 0 {
				return nil, ErrNoMatch
			}
			ordinals := pickIndices(rng, res.Total, p.Count)
			for _, ord := range ordinals {
				idx := sort.Search(len(s.cum), func(i int) bool { return s.cum[i] > ord })
				if idx >= len(s.stateRanges) {
					idx = len(s.stateRanges) - 1
				}
				var prev int64
				if idx > 0 {
					prev = s.cum[idx-1]
				}
				id := s.stateRanges[idx].minID + (ord - prev)
				a, err := s.byID(ctx, id)
				if err != nil {
					return nil, err
				}
				res.Addresses = append(res.Addresses, a)
			}
			return res, nil
		}
		r := s.stateRanges[s.stateIndex[state]]
		res.Total = r.count
		if res.Total == 0 {
			return nil, ErrNoMatch
		}
		offsets := pickIndices(rng, res.Total, p.Count)
		for _, off := range offsets {
			a, err := s.byID(ctx, r.minID+off)
			if err != nil {
				return nil, err
			}
			res.Addresses = append(res.Addresses, a)
		}
		return res, nil
	}

	// Case 2: city and/or zip filters -> indexed count + random offsets.
	var conds []string
	var args []any
	if state != "" {
		conds = append(conds, "a.state = ?")
		args = append(args, state)
	}
	if city != "" {
		conds = append(conds, "a.city = ?")
		args = append(args, city)
	}
	if zip != "" {
		conds = append(conds, "a.zip = ?")
		args = append(args, zip)
	}
	where := " WHERE " + strings.Join(conds, " AND ")

	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM addresses a"+where, args...).Scan(&res.Total); err != nil {
		return nil, err
	}
	if res.Total == 0 {
		return nil, ErrNoMatch
	}
	offsets := pickIndices(rng, res.Total, p.Count)
	q := "SELECT " + addrColumns + addrFrom + where + " ORDER BY a.id LIMIT 1 OFFSET ?"
	offsetArg := len(args)
	qargs := append(append([]any{}, args...), int64(0))
	for _, off := range offsets {
		qargs[offsetArg] = off
		a, err := scanAddress(s.db.QueryRowContext(ctx, q, qargs...))
		if err != nil {
			return nil, err
		}
		res.Addresses = append(res.Addresses, a)
	}
	return res, nil
}

// ByID returns a single address by its id.
func (s *Store) ByID(ctx context.Context, id int64) (Address, error) {
	return s.byID(ctx, id)
}

func (s *Store) byID(ctx context.Context, id int64) (Address, error) {
	q := "SELECT " + addrColumns + addrFrom + " WHERE a.id = ?"
	a, err := scanAddress(s.db.QueryRowContext(ctx, q, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// ZipDetail returns ZIP metadata plus up to limit sampled addresses in that ZIP.
func (s *Store) ZipDetail(ctx context.Context, zip string, limit int) (*ZipDetail, error) {
	zip = strings.TrimSpace(zip)
	if !validZip(zip) {
		return nil, ErrInvalidZip
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	d := &ZipDetail{Zip: zip}
	var lat, lng sql.NullFloat64
	err := s.db.QueryRowContext(ctx,
		`SELECT city, state, county, latitude, longitude FROM zipcodes WHERE zip = ?`, zip).
		Scan(&d.City, &d.State, &d.County, &lat, &lng)
	hasMeta := true
	if errors.Is(err, sql.ErrNoRows) {
		hasMeta = false
	} else if err != nil {
		return nil, err
	} else {
		if lat.Valid {
			v := lat.Float64
			d.Latitude = &v
		}
		if lng.Valid {
			v := lng.Float64
			d.Longitude = &v
		}
	}

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses WHERE zip = ?`, zip).Scan(&d.AddressCount); err != nil {
		return nil, err
	}
	if !hasMeta && d.AddressCount == 0 {
		return nil, ErrNotFound
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT "+addrColumns+addrFrom+" WHERE a.zip = ? ORDER BY a.id LIMIT ?", zip, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAddress(rows)
		if err != nil {
			return nil, err
		}
		if d.City == "" {
			d.City = a.City
			d.State = a.State
		}
		d.Addresses = append(d.Addresses, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return d, nil
}

func scanAddress(sc scanner) (Address, error) {
	var a Address
	var lat, lng sql.NullFloat64
	err := sc.Scan(&a.ID, &a.Number, &a.Street, &a.Street2, &a.City, &a.State, &a.Zip,
		&a.County, &lat, &lng, &a.SourceID)
	if err != nil {
		return a, err
	}
	if lat.Valid {
		v := lat.Float64
		a.Latitude = &v
	}
	if lng.Valid {
		v := lng.Float64
		a.Longitude = &v
	}
	return a, nil
}

// pickIndices draws count distinct indices from [0, total) uniformly using a
// lazy Fisher-Yates shuffle, so it stays O(count) even for very large total.
func pickIndices(rng *rand.Rand, total int64, count int) []int64 {
	if count > int(total) {
		count = int(total)
	}
	out := make([]int64, 0, count)
	swaps := make(map[int64]int64, count)
	for i := int64(0); i < int64(count); i++ {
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
	return out
}

func validZip(zip string) bool {
	if len(zip) != 5 {
		return false
	}
	for i := 0; i < len(zip); i++ {
		if zip[i] < '0' || zip[i] > '9' {
			return false
		}
	}
	return true
}

func randomSeed() int64 {
	var b [8]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		return time.Now().UnixNano() & 0x7fffffffffffffff
	}
	return int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
}
