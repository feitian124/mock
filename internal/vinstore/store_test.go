package vinstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"mockaddress/internal/vin"
)

func buildTestVINDB(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mockvin.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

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
			(2, '1HGCV1F3', 'M', 'A', '1HG', 'HONDA', 'ACCORD', 2021, 'Passenger Car', 'United States (USA)', 'American Honda Motor Co., Inc.', 'Gas', 'FWD', 85),
			(3, '5YJ3E1EA', 'P', 'F', '5YJ', 'TESLA', 'MODEL 3', 2023, 'Passenger Car', 'United States (USA)', 'TESLA, INC.', 'Electric', 'RWD', 210),
			(4, '1FTFW1E8', 'R', 'F', '1FT', 'FORD', 'F-150', 2024, 'Truck', 'United States (USA)', 'FORD MOTOR COMPANY', 'Gas', '4WD', 95)`,
		`INSERT INTO wmi_codes VALUES
			('1HG', 'American Honda Motor Co., Inc.', 'HONDA', 'Passenger Car', 'United States (USA)'),
			('5YJ', 'TESLA, INC.', 'TESLA', 'Passenger Car', 'United States (USA)'),
			('1FT', 'FORD MOTOR COMPANY', 'FORD', 'Truck', 'United States (USA)'),
			('WBA', 'BMW AG', 'BMW', 'Passenger Car', 'Germany')`,
		`INSERT INTO make_stats VALUES
			('FORD', 1, 4, 4),
			('HONDA', 2, 1, 2),
			('TESLA', 1, 3, 3)`,
		`INSERT INTO meta VALUES
			('schema_version', '1'),
			('db_version', 'test-vin-4'),
			('min_year', '2001'),
			('max_year', '2027')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	return p
}

func TestRandomDeterministicAndFilters(t *testing.T) {
	st, err := Open(buildTestVINDB(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()

	r1, err := st.Random(ctx, RandomParams{Count: 3, Seed: 77, HasSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.Random(ctx, RandomParams{Count: 3, Seed: 77, HasSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(r1.Vehicles) != 3 || r1.Vehicles[0].VIN != r2.Vehicles[0].VIN {
		t.Fatalf("random not deterministic: %+v vs %+v", r1.Vehicles, r2.Vehicles)
	}
	for _, v := range r1.Vehicles {
		if !vin.Validate(v.VIN).Valid {
			t.Fatalf("generated invalid VIN: %q", v.VIN)
		}
	}

	// Count > matching templates should still yield distinct synthetic VINs.
	r3, err := st.Random(ctx, RandomParams{Make: "TESLA", Year: 2023, Count: 5, Seed: 99, HasSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(r3.Vehicles) != 5 {
		t.Fatalf("got %d vehicles, want 5", len(r3.Vehicles))
	}
	seen := map[string]bool{}
	for _, v := range r3.Vehicles {
		if seen[v.VIN] {
			t.Fatalf("duplicate VIN generated: %s", v.VIN)
		}
		seen[v.VIN] = true
		if v.MakeDisplay != "Tesla" || v.ModelYear != 2023 {
			t.Fatalf("unexpected metadata: %+v", v)
		}
	}

	// Vehicle type filter.
	rTruck, err := st.Random(ctx, RandomParams{VehicleType: "Truck", Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	if rTruck.Vehicles[0].Make != "FORD" {
		t.Fatalf("expected FORD truck, got %+v", rTruck.Vehicles[0])
	}
}

func TestDecodeTiers(t *testing.T) {
	st, err := Open(buildTestVINDB(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	// 1. Exact VDS + year + plant match.
	res1, err := st.Decode(ctx, "1HGCV1F30LA000001")
	if err != nil {
		t.Fatal(err)
	}
	if res1.MatchLevel != "exact_vds_plant" || res1.Vehicle == nil || res1.Vehicle.Model != "Accord" {
		t.Fatalf("expected exact_vds_plant Accord, got %+v", res1)
	}

	// 2. Exact VDS + year (different plant 'B').
	res2, err := st.Decode(ctx, "1HGCV1F30LB000001")
	if err != nil {
		t.Fatal(err)
	}
	if res2.MatchLevel != "exact_vds_year" {
		t.Fatalf("expected exact_vds_year, got %s", res2.MatchLevel)
	}

	// 3. VDS only (different year 'R' = 2024).
	res3, err := st.Decode(ctx, "1HGCV1F30RA000001")
	if err != nil {
		t.Fatal(err)
	}
	if res3.MatchLevel != "vds_only" || res3.Vehicle.ModelYear != 2024 {
		t.Fatalf("expected vds_only year 2024, got %+v", res3)
	}

	// 4. WMI only fallback (WBA BMW not in vin_prefixes).
	res4, err := st.Decode(ctx, "WBA123A40PA000001")
	if err != nil {
		t.Fatal(err)
	}
	if res4.MatchLevel != "wmi_only" || res4.Vehicle == nil || res4.Vehicle.Make != "BMW" {
		t.Fatalf("expected wmi_only BMW, got %+v", res4)
	}

	// 5. Algorithm-only fallback (unknown WMI 'ZZZ').
	res5, err := st.Decode(ctx, "ZZZ123A40PA000001")
	if err != nil {
		t.Fatal(err)
	}
	if res5.MatchLevel != "algorithm_only" || res5.Validation.ModelYear != 2023 {
		t.Fatalf("expected algorithm_only year 2023, got %+v", res5)
	}
}
