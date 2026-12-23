package api_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"mockaddress/internal/api"
	"mockaddress/internal/testutil"
	"mockaddress/internal/vin"
	"mockaddress/internal/vinstore"
)

func newTestVINStore(t *testing.T) *vinstore.Store {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mockvin.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE vin_prefixes (
			id INTEGER PRIMARY KEY, prefix8 TEXT NOT NULL, year_char TEXT NOT NULL,
			plant_char TEXT NOT NULL, wmi TEXT NOT NULL, make TEXT NOT NULL,
			model TEXT NOT NULL, model_year INTEGER NOT NULL, vehicle_type TEXT NOT NULL DEFAULT '',
			country TEXT NOT NULL DEFAULT '', mfr_name TEXT NOT NULL DEFAULT '',
			fuel_type TEXT NOT NULL DEFAULT '', drive_train TEXT NOT NULL DEFAULT '',
			sample_count INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE wmi_codes (
			wmi TEXT PRIMARY KEY, manufacturer TEXT NOT NULL, make TEXT NOT NULL DEFAULT '',
			vehicle_type TEXT NOT NULL DEFAULT '', country TEXT NOT NULL DEFAULT ''
		) WITHOUT ROWID`,
		`CREATE TABLE make_stats (
			make TEXT PRIMARY KEY, count INTEGER NOT NULL, min_id INTEGER NOT NULL, max_id INTEGER NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID`,
		`INSERT INTO vin_prefixes VALUES
			(1, '1HGCV1F3', 'L', 'A', '1HG', 'HONDA', 'ACCORD', 2020, 'Passenger Car', 'United States (USA)', 'American Honda Motor Co., Inc.', 'Gas', 'FWD', 120),
			(2, '5YJ3E1EA', 'P', 'F', '5YJ', 'TESLA', 'MODEL 3', 2023, 'Passenger Car', 'United States (USA)', 'TESLA, INC.', 'Electric', 'RWD', 210)`,
		`INSERT INTO wmi_codes VALUES
			('1HG', 'American Honda Motor Co., Inc.', 'HONDA', 'Passenger Car', 'United States (USA)'),
			('5YJ', 'TESLA, INC.', 'TESLA', 'Passenger Car', 'United States (USA)')`,
		`INSERT INTO make_stats VALUES ('HONDA', 1, 1, 1), ('TESLA', 1, 2, 2)`,
		`INSERT INTO meta VALUES ('schema_version', '1'), ('db_version', 'test-vin-2'), ('min_year', '2001'), ('max_year', '2027')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st, err := vinstore.Open(p, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestVINEndpoints(t *testing.T) {
	st := testutil.NewStore(t)
	vst := newTestVINStore(t)
	srv := httptest.NewServer(api.New(st, api.Config{VINStore: vst}))
	defer srv.Close()

	// Health includes VIN metadata.
	code, h := getJSON[struct {
		Status       string `json:"status"`
		VINDBVersion string `json:"vin_db_version"`
		VINTemplates int64  `json:"vin_templates"`
		VINWMIs      int64  `json:"vin_wmis"`
		VINMakes     int    `json:"vin_makes"`
	}](t, srv.URL+"/healthz")
	if code != 200 || h.VINDBVersion != "test-vin-2" || h.VINTemplates != 2 || h.VINWMIs != 2 || h.VINMakes != 2 {
		t.Fatalf("health = %d %+v", code, h)
	}

	// SPA subroutes return 200 HTML.
	for _, p := range []string{"/vin", "/vin-decoder"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s = %d", p, resp.StatusCode)
		}
	}

	// Makes & models.
	code, makes := getJSON[struct {
		Count   int `json:"count"`
		MinYear int `json:"min_year"`
		MaxYear int `json:"max_year"`
		Makes   []struct {
			Code string `json:"code"`
			Name string `json:"name"`
		} `json:"makes"`
	}](t, srv.URL+"/api/v1/vin/makes")
	if code != 200 || makes.Count != 2 || makes.MinYear != 2001 || makes.MaxYear != 2027 {
		t.Fatalf("makes = %d %+v", code, makes)
	}

	code, models := getJSON[struct {
		Make   string `json:"make"`
		Count  int    `json:"count"`
		Models []struct {
			Code string `json:"code"`
			Name string `json:"name"`
		} `json:"models"`
	}](t, srv.URL+"/api/v1/vin/makes/honda/models")
	if code != 200 || models.Make != "HONDA" || models.Count != 1 || models.Models[0].Name != "Accord" {
		t.Fatalf("models = %d %+v", code, models)
	}

	// Random VIN generation + round-trip decode.
	code, rnd := getJSON[struct {
		Seed     int64            `json:"seed"`
		Count    int              `json:"count"`
		Vehicles []api.VehicleDTO `json:"vehicles"`
	}](t, srv.URL+"/api/v1/vin/random?make=HONDA&count=2&seed=42")
	if code != 200 || rnd.Count != 2 || len(rnd.Vehicles) != 2 {
		t.Fatalf("random = %d %+v", code, rnd)
	}
	v0 := rnd.Vehicles[0]
	if !vin.Validate(v0.VIN).Valid {
		t.Fatalf("generated invalid VIN: %+v", v0)
	}

	code, dec := getJSON[vinstore.DecodeResult](t, srv.URL+"/api/v1/vin/decode/"+v0.VIN)
	if code != 200 || !dec.Validation.Valid || dec.MatchLevel != "exact_vds_plant" || dec.Vehicle.Make != "Honda" {
		t.Fatalf("decode = %d %+v", code, dec)
	}

	// Pure validation endpoint.
	code, val := getJSON[vin.ValidationResult](t, srv.URL+"/api/v1/vin/validate/1M8GDM9AXKP042788")
	if code != 200 || !val.Valid || val.ExpectedCheckDigit != "X" {
		t.Fatalf("validate = %d %+v", code, val)
	}

	// Error cases.
	code, eb := getJSON[errBody](t, srv.URL+"/api/v1/vin/random?make=UNKNOWNMAKE")
	if code != 400 || eb.Error.Code != "invalid_make" {
		t.Fatalf("expected invalid_make, got %d %+v", code, eb)
	}
	code, eb = getJSON[errBody](t, srv.URL+"/api/v1/vin/random?year_from=2025&year_to=2020")
	if code != 400 || eb.Error.Code != "invalid_year_range" {
		t.Fatalf("expected invalid_year_range, got %d %+v", code, eb)
	}
}
