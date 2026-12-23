package api_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"mockaddress/internal/api"
	"mockaddress/internal/testutil"
	"mockaddress/internal/zipstore"
)

func newTestZipStore(t *testing.T) *zipstore.Store {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mockzip.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	schema := `
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE zips (
			zip TEXT PRIMARY KEY, zip_type TEXT NOT NULL, active INTEGER NOT NULL,
			city TEXT NOT NULL, city_norm TEXT NOT NULL,
			acceptable_cities TEXT NOT NULL, acceptable_norm TEXT NOT NULL,
			state TEXT NOT NULL, county TEXT NOT NULL, county_norm TEXT NOT NULL,
			timezone TEXT NOT NULL, area_codes TEXT NOT NULL,
			latitude REAL, longitude REAL, address_count INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE zip_area_codes (
			area_code TEXT NOT NULL, zip TEXT NOT NULL, PRIMARY KEY (area_code, zip)
		) WITHOUT ROWID;
		CREATE TABLE area_code_stats (
			area_code TEXT PRIMARY KEY, zip_count INTEGER NOT NULL, states TEXT NOT NULL,
			primary_state TEXT NOT NULL, primary_city TEXT NOT NULL, top_cities TEXT NOT NULL,
			timezones TEXT NOT NULL, primary_timezone TEXT NOT NULL
		);
		CREATE TABLE timezone_stats (
			timezone TEXT PRIMARY KEY, zip_count INTEGER NOT NULL, states TEXT NOT NULL, top_cities TEXT NOT NULL
		);

		INSERT INTO meta VALUES ('db_version', 'test-zip-v1');
		INSERT INTO zips VALUES
			('90210', 'STANDARD', 1, 'Beverly Hills', 'BEVERLY HILLS', '', '', 'CA', 'Los Angeles County', 'LOS ANGELES COUNTY', 'America/Los_Angeles', '310,424', 34.0901, -118.4065, 25),
			('85001', 'PO BOX', 1, 'Phoenix', 'PHOENIX', '', '', 'AZ', 'Maricopa County', 'MARICOPA COUNTY', 'America/Phoenix', '602', 33.4484, -112.074, 0);
		INSERT INTO zip_area_codes VALUES ('310', '90210'), ('424', '90210'), ('602', '85001');
		INSERT INTO area_code_stats VALUES
			('310', 1, 'CA', 'CA', 'Beverly Hills', 'Beverly Hills, CA', 'America/Los_Angeles', 'America/Los_Angeles'),
			('602', 1, 'AZ', 'AZ', 'Phoenix', 'Phoenix, AZ', 'America/Phoenix', 'America/Phoenix');
		INSERT INTO timezone_stats VALUES
			('America/Los_Angeles', 1, 'CA', 'Beverly Hills, CA'),
			('America/Phoenix', 1, 'AZ', 'Phoenix, AZ');
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	db.Close()

	zst, err := zipstore.Open(p, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = zst.Close() })
	return zst
}

func TestZipEndpointsAndSEO(t *testing.T) {
	st := testutil.NewStore(t)
	zst := newTestZipStore(t)
	srv := httptest.NewServer(api.New(st, api.Config{ZipStore: zst}))
	defer srv.Close()

	// 1. /healthz exposes zip counts
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatal(err)
	}
	if health["zip_meta_count"] != float64(2) || health["area_codes"] != float64(2) {
		t.Fatalf("unexpected healthz: %+v", health)
	}

	// 2. Enriched /api/v1/zips/85001 works even with 0 sampled addresses
	rZip, err := http.Get(srv.URL + "/api/v1/zips/85001")
	if err != nil {
		t.Fatal(err)
	}
	defer rZip.Body.Close()
	if rZip.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/zips/85001 status = %d", rZip.StatusCode)
	}
	var zBody map[string]any
	if err := json.NewDecoder(rZip.Body).Decode(&zBody); err != nil {
		t.Fatal(err)
	}
	if zBody["timezone"] != "America/Phoenix" || zBody["zip_type"] != "PO BOX" {
		t.Fatalf("unexpected enriched zip body: %+v", zBody)
	}

	// 3. Unified lookup: 3-digit area code
	rAC, err := http.Get(srv.URL + "/api/v1/zip/lookup?q=310")
	if err != nil {
		t.Fatal(err)
	}
	defer rAC.Body.Close()
	var acLookup map[string]any
	if err := json.NewDecoder(rAC.Body).Decode(&acLookup); err != nil {
		t.Fatal(err)
	}
	if acLookup["mode"] != "area_code" {
		t.Fatalf("expected area_code mode, got %+v", acLookup)
	}

	// 4. Unified lookup: city search
	rCity, err := http.Get(srv.URL + "/api/v1/zip/lookup?q=Beverly+Hills")
	if err != nil {
		t.Fatal(err)
	}
	defer rCity.Body.Close()
	var cityLookup map[string]any
	if err := json.NewDecoder(rCity.Body).Decode(&cityLookup); err != nil {
		t.Fatal(err)
	}
	if cityLookup["mode"] != "search" || cityLookup["count"] != float64(1) {
		t.Fatalf("unexpected city lookup: %+v", cityLookup)
	}

	// 5. Area code detail + Timezones
	rDetail, err := http.Get(srv.URL + "/api/v1/areacodes/310")
	if err != nil || rDetail.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/areacodes/310 failed: err=%v status=%v", err, rDetail)
	}
	rDetail.Body.Close()

	rTZ, err := http.Get(srv.URL + "/api/v1/timezones")
	if err != nil || rTZ.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/timezones failed: err=%v status=%v", err, rTZ)
	}
	rTZ.Body.Close()

	// 6. SEO HTML titles on /zip/90210 and /areacode/310
	rPage, err := http.Get(srv.URL + "/zip/90210")
	if err != nil {
		t.Fatal(err)
	}
	defer rPage.Body.Close()
	buf := make([]byte, 2048)
	n, _ := rPage.Body.Read(buf)
	head := string(buf[:n])
	if !strings.Contains(head, "90210 ZIP Code") || !strings.Contains(head, "Beverly Hills, CA") {
		t.Fatalf("expected SEO title in /zip/90210 head, got: %s", head)
	}
}
