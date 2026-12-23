package store_test

import (
	"context"
	"errors"
	"testing"

	"mockaddress/internal/store"
	"mockaddress/internal/testutil"
)

func TestMetadataAndStates(t *testing.T) {
	st := testutil.NewStore(t)
	if st.Version() != "test-1" {
		t.Errorf("version = %q", st.Version())
	}
	if st.TotalAddresses() != 5 || st.ZipCount() != 2 {
		t.Errorf("totals: addresses=%d zips=%d", st.TotalAddresses(), st.ZipCount())
	}
	states := st.States()
	if len(states) != 2 || states[0].Name != "California" || states[1].Name != "New York" {
		t.Errorf("states not sorted by name: %+v", states)
	}
	if states[0].Code != "CA" || states[0].Count != 3 {
		t.Errorf("CA info = %+v", states[0])
	}
}

func TestCities(t *testing.T) {
	st := testutil.NewStore(t)
	ctx := context.Background()
	cities, err := st.Cities(ctx, "ca")
	if err != nil {
		t.Fatal(err)
	}
	if len(cities) != 1 || cities[0] != "LOS ANGELES" {
		t.Errorf("cities = %v", cities)
	}
	if _, err := st.Cities(ctx, "ZZ"); !errors.Is(err, store.ErrInvalidState) {
		t.Errorf("want ErrInvalidState, got %v", err)
	}
}

func TestRandomSeededIsDeterministic(t *testing.T) {
	st := testutil.NewStore(t)
	ctx := context.Background()
	p := store.RandomParams{State: "CA", Count: 2, Seed: 7, HasSeed: true}
	r1, err := st.Random(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.Random(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r1.Addresses) != 2 || len(r2.Addresses) != 2 {
		t.Fatalf("unexpected counts: %d %d", len(r1.Addresses), len(r2.Addresses))
	}
	for i := range r1.Addresses {
		if r1.Addresses[i].ID != r2.Addresses[i].ID {
			t.Errorf("address %d differs: %d vs %d", i, r1.Addresses[i].ID, r2.Addresses[i].ID)
		}
		if r1.Addresses[i].State != "CA" {
			t.Errorf("non-CA address: %+v", r1.Addresses[i])
		}
	}
	if r1.Addresses[0].ID == r1.Addresses[1].ID {
		t.Errorf("duplicate addresses in one batch")
	}
	// count=1 with the same seed must be the first row of count=2.
	single, err := st.Random(ctx, store.RandomParams{State: "CA", Count: 1, Seed: 7, HasSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	if single.Addresses[0].ID != r1.Addresses[0].ID {
		t.Errorf("count=1 result %d != first of count=2 %d", single.Addresses[0].ID, r1.Addresses[0].ID)
	}
}

func TestRandomGlobalAndEnrichment(t *testing.T) {
	st := testutil.NewStore(t)
	ctx := context.Background()

	r, err := st.Random(ctx, store.RandomParams{Count: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Addresses) != 5 || r.Total != 5 {
		t.Fatalf("global random: len=%d total=%d", len(r.Addresses), r.Total)
	}
	seen := map[int64]bool{}
	for _, a := range r.Addresses {
		if seen[a.ID] {
			t.Errorf("duplicate id %d in global batch", a.ID)
		}
		seen[a.ID] = true
	}
	if r.Seed == 0 {
		t.Errorf("expected generated non-zero seed")
	}

	// ZIP metadata enrichment: 90001 has county/lat/lng, 90002 has none.
	a1, err := st.ByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if a1.County != "Los Angeles County" || a1.Latitude == nil || a1.Longitude == nil {
		t.Errorf("expected enriched ZIP metadata: %+v", a1)
	}
	a3, err := st.ByID(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if a3.County != "" || a3.Latitude != nil {
		t.Errorf("90002 should have no ZIP metadata: %+v", a3)
	}
}

func TestRandomFiltersAndFallbacks(t *testing.T) {
	st := testutil.NewStore(t)
	ctx := context.Background()

	// City filter is case-insensitive and combined with state.
	r, err := st.Random(ctx, store.RandomParams{State: "CA", City: "los angeles", Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Addresses) != 3 || r.Total != 3 {
		t.Fatalf("city filter: len=%d total=%d", len(r.Addresses), r.Total)
	}
	for _, a := range r.Addresses {
		if a.City != "LOS ANGELES" {
			t.Errorf("unexpected city %q", a.City)
		}
	}

	// ZIP filter: 90001 has 2 rows, asking for 5 returns 2 unique rows.
	r, err = st.Random(ctx, store.RandomParams{Zip: "90001", Count: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Addresses) != 2 || r.Total != 2 {
		t.Fatalf("zip filter: len=%d total=%d", len(r.Addresses), r.Total)
	}

	// Asking for more rows than a state has returns all rows.
	r, err = st.Random(ctx, store.RandomParams{State: "NY", Count: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Addresses) != 2 {
		t.Fatalf("state NY: len=%d", len(r.Addresses))
	}
	for _, a := range r.Addresses {
		if a.State != "NY" {
			t.Errorf("non-NY address: %+v", a)
		}
	}

	// Errors.
	if _, err := st.Random(ctx, store.RandomParams{State: "ZZ"}); !errors.Is(err, store.ErrInvalidState) {
		t.Errorf("want ErrInvalidState, got %v", err)
	}
	if _, err := st.Random(ctx, store.RandomParams{Zip: "1234"}); !errors.Is(err, store.ErrInvalidZip) {
		t.Errorf("want ErrInvalidZip, got %v", err)
	}
	if _, err := st.Random(ctx, store.RandomParams{State: "NY", City: "LOS ANGELES"}); !errors.Is(err, store.ErrNoMatch) {
		t.Errorf("want ErrNoMatch, got %v", err)
	}
	if _, err := st.ByID(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestZipDetail(t *testing.T) {
	st := testutil.NewStore(t)
	ctx := context.Background()

	d, err := st.ZipDetail(ctx, "90001", 1)
	if err != nil {
		t.Fatal(err)
	}
	if d.City != "Los Angeles" || d.State != "CA" || d.County != "Los Angeles County" {
		t.Errorf("zip meta = %+v", d)
	}
	if d.AddressCount != 2 || len(d.Addresses) != 1 {
		t.Errorf("zip addresses: count=%d returned=%d", d.AddressCount, len(d.Addresses))
	}
	if d.Latitude == nil || d.Longitude == nil {
		t.Errorf("zip lat/lng missing")
	}

	// 90002 has addresses but no ZIP metadata row: still resolves.
	d, err = st.ZipDetail(ctx, "90002", 10)
	if err != nil {
		t.Fatal(err)
	}
	if d.AddressCount != 1 || d.County != "" || d.Latitude != nil {
		t.Errorf("90002 detail = %+v", d)
	}
	if d.City != "LOS ANGELES" || d.State != "CA" {
		t.Errorf("90002 fallback city/state = %q %q", d.City, d.State)
	}

	if _, err := st.ZipDetail(ctx, "00000", 10); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	if _, err := st.ZipDetail(ctx, "abc", 10); !errors.Is(err, store.ErrInvalidZip) {
		t.Errorf("want ErrInvalidZip, got %v", err)
	}
}
