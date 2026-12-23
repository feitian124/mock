package zipstore

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func buildTestZipDB(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "testzip.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	schema := `
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE zips (
			zip TEXT PRIMARY KEY,
			zip_type TEXT NOT NULL,
			active INTEGER NOT NULL,
			city TEXT NOT NULL,
			city_norm TEXT NOT NULL,
			acceptable_cities TEXT NOT NULL,
			acceptable_norm TEXT NOT NULL,
			state TEXT NOT NULL,
			county TEXT NOT NULL,
			county_norm TEXT NOT NULL,
			timezone TEXT NOT NULL,
			area_codes TEXT NOT NULL,
			latitude REAL,
			longitude REAL,
			address_count INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE zip_area_codes (
			area_code TEXT NOT NULL,
			zip TEXT NOT NULL,
			PRIMARY KEY (area_code, zip)
		) WITHOUT ROWID;
		CREATE TABLE area_code_stats (
			area_code TEXT PRIMARY KEY,
			zip_count INTEGER NOT NULL,
			states TEXT NOT NULL,
			primary_state TEXT NOT NULL,
			primary_city TEXT NOT NULL,
			top_cities TEXT NOT NULL,
			timezones TEXT NOT NULL,
			primary_timezone TEXT NOT NULL
		);
		CREATE TABLE timezone_stats (
			timezone TEXT PRIMARY KEY,
			zip_count INTEGER NOT NULL,
			states TEXT NOT NULL,
			top_cities TEXT NOT NULL
		);

		INSERT INTO meta VALUES ('db_version', 'test-zip-v1');

		INSERT INTO zips VALUES
			('90210', 'STANDARD', 1, 'Beverly Hills', 'BEVERLY HILLS', '', '', 'CA', 'Los Angeles County', 'LOS ANGELES COUNTY', 'America/Los_Angeles', '310,424', 34.0901, -118.4065, 500),
			('85001', 'PO BOX', 1, 'Phoenix', 'PHOENIX', '', '', 'AZ', 'Maricopa County', 'MARICOPA COUNTY', 'America/Phoenix', '602', 33.4484, -112.074, 0),
			('10001', 'STANDARD', 1, 'New York', 'NEW YORK', 'Manhattan', 'MANHATTAN', 'NY', 'New York County', 'NEW YORK COUNTY', 'America/New_York', '212,646,917', 40.7484, -73.9967, 1200);

		INSERT INTO zip_area_codes VALUES
			('310', '90210'), ('424', '90210'), ('602', '85001'), ('212', '10001'), ('646', '10001'), ('917', '10001');

		INSERT INTO area_code_stats VALUES
			('310', 1, 'CA', 'CA', 'Beverly Hills', 'Beverly Hills, CA', 'America/Los_Angeles', 'America/Los_Angeles'),
			('212', 1, 'NY', 'NY', 'New York', 'New York, NY', 'America/New_York', 'America/New_York');

		INSERT INTO timezone_stats VALUES
			('America/Los_Angeles', 1, 'CA', 'Beverly Hills, CA'),
			('America/Phoenix', 1, 'AZ', 'Phoenix, AZ'),
			('America/New_York', 1, 'NY', 'New York, NY');
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	return p
}

func TestLookupZipAndDST(t *testing.T) {
	st, err := Open(buildTestZipDB(t), 2)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	bh, err := st.LookupZip(ctx, "90210")
	if err != nil {
		t.Fatalf("LookupZip(90210): %v", err)
	}
	if bh.City != "Beverly Hills" || bh.State != "CA" || bh.StateName != "California" {
		t.Fatalf("unexpected 90210 record: %+v", bh)
	}
	if len(bh.AreaCodes) != 2 || bh.AreaCodes[0] != "310" {
		t.Fatalf("unexpected area codes: %v", bh.AreaCodes)
	}
	if bh.Time == nil || !bh.Time.ObservesDST {
		t.Fatalf("expected America/Los_Angeles to observe DST, got %+v", bh.Time)
	}

	phx, err := st.LookupZip(ctx, "85001")
	if err != nil {
		t.Fatalf("LookupZip(85001): %v", err)
	}
	if phx.Time == nil || phx.Time.ObservesDST || phx.Time.IsDST {
		t.Fatalf("expected America/Phoenix to NOT observe DST, got %+v", phx.Time)
	}

	// Deterministic winter vs summer check on America/Los_Angeles.
	winter := time.Date(2026, time.January, 15, 18, 0, 0, 0, time.UTC)
	summer := time.Date(2026, time.July, 15, 18, 0, 0, 0, time.UTC)
	wInfo := st.BuildTimeInfo("America/Los_Angeles", winter)
	sInfo := st.BuildTimeInfo("America/Los_Angeles", summer)
	if wInfo.UTCOffset != "UTC-08:00" || wInfo.IsDST {
		t.Fatalf("winter LA = %+v", wInfo)
	}
	if sInfo.UTCOffset != "UTC-07:00" || !sInfo.IsDST {
		t.Fatalf("summer LA = %+v", sInfo)
	}

	if _, err := st.LookupZip(ctx, "123"); !errors.Is(err, ErrInvalidZip) {
		t.Fatalf("expected ErrInvalidZip, got %v", err)
	}
	if _, err := st.LookupZip(ctx, "99999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestLookupAreaCodeAndSearch(t *testing.T) {
	st, err := Open(buildTestZipDB(t), 2)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	ac, err := st.LookupAreaCode(ctx, "310", 10)
	if err != nil {
		t.Fatalf("LookupAreaCode(310): %v", err)
	}
	if ac.PrimaryState != "CA" || len(ac.Zips) != 1 || ac.Zips[0].Zip != "90210" {
		t.Fatalf("unexpected area code 310: %+v", ac)
	}

	// City + State parsing
	res, err := st.Search(ctx, "Beverly Hills, CA", "", 10)
	if err != nil || len(res) != 1 || res[0].Zip != "90210" {
		t.Fatalf("Search(Beverly Hills, CA) = %+v, err=%v", res, err)
	}

	// Acceptable city match
	res, err = st.Search(ctx, "Manhattan", "", 10)
	if err != nil || len(res) != 1 || res[0].Zip != "10001" {
		t.Fatalf("Search(Manhattan) = %+v, err=%v", res, err)
	}

	// ZIP prefix match
	res, err = st.Search(ctx, "902", "", 10)
	if err != nil || len(res) != 1 || res[0].Zip != "90210" {
		t.Fatalf("Search(902) = %+v, err=%v", res, err)
	}

	// Area code list filtered by state
	acs, err := st.ListAreaCodes(ctx, "NY")
	if err != nil || len(acs) != 1 || acs[0].AreaCode != "212" {
		t.Fatalf("ListAreaCodes(NY) = %+v, err=%v", acs, err)
	}

	// Timezone list
	tzs, err := st.ListTimezones(ctx)
	if err != nil || len(tzs) != 3 {
		t.Fatalf("ListTimezones = %d, err=%v", len(tzs), err)
	}
}
