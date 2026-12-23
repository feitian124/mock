package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"mockaddress/internal/api"
	"mockaddress/internal/testutil"
)

type errBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func getJSON[T any](t *testing.T, url string) (int, T) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var out T
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v\nbody: %s", url, err, body)
	}
	return resp.StatusCode, out
}

func newTestServer(t *testing.T, ratePerMin float64, burst int) *httptest.Server {
	t.Helper()
	st := testutil.NewStore(t)
	srv := httptest.NewServer(api.New(st, api.Config{RatePerMin: ratePerMin, Burst: burst}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHealthAndStatic(t *testing.T) {
	srv := newTestServer(t, 0, 0)

	code, h := getJSON[struct {
		Status    string `json:"status"`
		DBVersion string `json:"db_version"`
		Addresses int64  `json:"addresses"`
		Zipcodes  int64  `json:"zipcodes"`
		States    int    `json:"states"`
	}](t, srv.URL+"/healthz")
	if code != 200 || h.Status != "ok" || h.DBVersion != "test-1" || h.Addresses != 5 || h.Zipcodes != 2 || h.States != 2 {
		t.Errorf("health = %d %+v", code, h)
	}

	for _, path := range []string{"/", "/app.js", "/style.css"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body) == 0 {
			t.Errorf("%s: status=%d len=%d", path, resp.StatusCode, len(body))
		}
	}
}

func TestRandomEndpoint(t *testing.T) {
	srv := newTestServer(t, 0, 0)
	type randomResp struct {
		Seed      int64             `json:"seed"`
		Count     int               `json:"count"`
		Total     int64             `json:"total_matching"`
		DBVersion string            `json:"db_version"`
		Addresses []api.AddressDTO  `json:"addresses"`
		Filters   map[string]string `json:"filters"`
	}

	url := srv.URL + "/api/v1/random?state=ca&count=2&seed=42"
	code, r := getJSON[randomResp](t, url)
	if code != 200 || r.Seed != 42 || r.Count != 2 || r.Total != 3 || len(r.Addresses) != 2 {
		t.Fatalf("random = %d %+v", code, r)
	}
	if r.DBVersion != "test-1" || r.Filters["state"] != "CA" {
		t.Errorf("meta = %+v", r)
	}
	a := r.Addresses[0]
	if a.State != "CA" || a.StateName != "California" || a.PostalCode == "" {
		t.Errorf("address = %+v", a)
	}
	if a.SingleLine == "" || a.AddressLine1 == "" || a.City == "" {
		t.Errorf("formatted fields missing: %+v", a)
	}
	if a.Raw.Street == "" || len(a.SingleLine) < len(a.City) {
		t.Errorf("raw fields missing: %+v", a.Raw)
	}

	// Same seed twice gives identical results.
	_, r2 := getJSON[randomResp](t, url)
	for i := range r.Addresses {
		if r.Addresses[i].ID != r2.Addresses[i].ID {
			t.Errorf("seeded result not stable: %d vs %d", r.Addresses[i].ID, r2.Addresses[i].ID)
		}
	}

	// AddressLine1 / SingleLine formatting against fixture row 1.
	_, r1 := getJSON[randomResp](t, srv.URL+"/api/v1/random?state=CA&count=3&seed=1")
	found1 := false
	for _, x := range r1.Addresses {
		if x.ID == 1 {
			found1 = true
			if x.AddressLine1 != "123 N Main St" || x.AddressLine2 != "APT 4" {
				t.Errorf("line fields = %q / %q", x.AddressLine1, x.AddressLine2)
			}
			if x.SingleLine != "123 N Main St, APT 4, Los Angeles, CA 90001" {
				t.Errorf("single_line = %q", x.SingleLine)
			}
			if x.County != "Los Angeles County" || x.Latitude == nil {
				t.Errorf("zip enrichment = %+v", x)
			}
		}
	}
	if !found1 {
		t.Errorf("fixture address 1 not returned among all 3 CA rows")
	}

	// No explicit seed still returns the generated seed.
	_, r3 := getJSON[randomResp](t, srv.URL+"/api/v1/random?zip=90001&count=5")
	if r3.Seed == 0 || r3.Count != 2 || r3.Filters["zip"] != "90001" {
		t.Errorf("zip random = %+v", r3)
	}
}

func TestErrors(t *testing.T) {
	srv := newTestServer(t, 0, 0)
	cases := []struct {
		url  string
		code int
		err  string
	}{
		{"/api/v1/random?state=ZZ", 400, "invalid_state"},
		{"/api/v1/random?zip=123", 400, "invalid_zip"},
		{"/api/v1/random?count=0", 400, "invalid_count"},
		{"/api/v1/random?count=11", 400, "invalid_count"},
		{"/api/v1/random?count=1001", 400, "invalid_count"},
		{"/api/v1/random?seed=abc", 400, "invalid_seed"},
		{"/api/v1/random?state=NY&city=Los%20Angeles", 404, "no_match"},
		{"/api/v1/addresses/abc", 400, "invalid_id"},
		{"/api/v1/addresses/999", 404, "not_found"},
		{"/api/v1/zips/12345", 404, "not_found"},
		{"/api/v1/zips/abc", 400, "invalid_zip"},
		{"/api/v1/zips/90001?limit=101", 400, "invalid_limit"},
		{"/api/v1/states/ZZ/cities", 400, "invalid_state"},
		{"/api/v1/nope", 404, "not_found"},
	}
	for _, tc := range cases {
		code, e := getJSON[errBody](t, srv.URL+tc.url)
		if code != tc.code || e.Error.Code != tc.err {
			t.Errorf("%s: got %d %q, want %d %q", tc.url, code, e.Error.Code, tc.code, tc.err)
		}
		if e.Error.Message == "" {
			t.Errorf("%s: empty error message", tc.url)
		}
	}
}

func TestStatesCitiesAddressZip(t *testing.T) {
	srv := newTestServer(t, 0, 0)

	code, states := getJSON[struct {
		Count  int `json:"count"`
		States []struct {
			Code  string `json:"code"`
			Name  string `json:"name"`
			Count int64  `json:"count"`
		} `json:"states"`
	}](t, srv.URL+"/api/v1/states")
	if code != 200 || states.Count != 2 || states.States[0].Code != "CA" {
		t.Errorf("states = %d %+v", code, states)
	}

	code, cities := getJSON[struct {
		State  string   `json:"state"`
		Count  int      `json:"count"`
		Cities []string `json:"cities"`
	}](t, srv.URL+"/api/v1/states/ca/cities")
	if code != 200 || cities.State != "CA" || len(cities.Cities) != 1 || cities.Cities[0] != "Los Angeles" {
		t.Errorf("cities = %d %+v", code, cities)
	}

	code, addr := getJSON[api.AddressDTO](t, srv.URL+"/api/v1/addresses/4")
	if code != 200 || addr.ID != 4 || addr.City != "New York" || addr.State != "NY" || addr.County != "New York County" {
		t.Errorf("address = %d %+v", code, addr)
	}

	code, zip := getJSON[struct {
		Zip          string           `json:"zip"`
		City         string           `json:"city"`
		State        string           `json:"state"`
		County       string           `json:"county"`
		AddressCount int64            `json:"address_count"`
		Addresses    []api.AddressDTO `json:"addresses"`
	}](t, srv.URL+"/api/v1/zips/90001?limit=1")
	if code != 200 || zip.Zip != "90001" || zip.City != "Los Angeles" || zip.AddressCount != 2 || len(zip.Addresses) != 1 {
		t.Errorf("zip = %d %+v", code, zip)
	}
}

func TestRateLimit(t *testing.T) {
	srv := newTestServer(t, 60, 2)
	var last int
	for i := 0; i < 3; i++ {
		resp, err := http.Get(srv.URL + "/api/v1/states")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		last = resp.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("third request status = %d, want 429", last)
	}
}
