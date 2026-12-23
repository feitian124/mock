package vin

import (
	"math/rand/v2"
	"testing"
)

func TestCheckDigitReferenceVectors(t *testing.T) {
	// Official ISO 3779 / Wikipedia / NHTSA worked example: 1M8GDM9AXKP042788 -> check digit 'X'.
	got, err := CheckDigit("1M8GDM9AXKP042788")
	if err != nil || got != 'X' {
		t.Fatalf("CheckDigit(1M8GDM9AXKP042788) = %q, %v; want 'X', nil", got, err)
	}
	// Classic all-1s vector: sum = 89, 89 % 11 = 1.
	got, err = CheckDigit("11111111111111111")
	if err != nil || got != '1' {
		t.Fatalf("CheckDigit(all 1s) = %q, %v; want '1', nil", got, err)
	}
}

func TestCheckDigitAndValidate(t *testing.T) {
	tests := []struct {
		name      string
		vin       string
		wantValid bool
		wantCheck string
		wantYear  int
		wantWMI   string
	}{
		{
			name:      "NHTSA official MCI bus example with check digit X",
			vin:       "1M8GDM9AXKP042788",
			wantValid: true,
			wantCheck: "X",
			wantYear:  1989,
			wantWMI:   "1M8",
		},
		{
			name:      "2018 Honda Accord numeric check digit",
			vin:       "1HGCV1F37JA000001",
			wantValid: true,
			wantCheck: "7",
			wantYear:  2018,
			wantWMI:   "1HG",
		},
		{
			name:      "2020 Tesla Model 3 valid check digit",
			vin:       "5YJ3E1EA6LF000001",
			wantValid: true,
			wantCheck: "6",
			wantYear:  2020,
			wantWMI:   "5YJ",
		},
		{
			name:      "lowercase and hyphens normalized",
			vin:       " 5yj3e-1ea6l-f000001 ",
			wantValid: true,
			wantCheck: "6",
			wantYear:  2020,
			wantWMI:   "5YJ",
		},
		{
			name:      "2005 Honda Civic old 30-year cycle (pos7 digit, check digit X)",
			vin:       "1HGEM229X5L000001",
			wantValid: true,
			wantCheck: "X",
			wantYear:  2005,
			wantWMI:   "1HG",
		},
		{
			name:      "wrong check digit suggests FixedVIN",
			vin:       "1HGEM22945L000001",
			wantValid: false,
			wantCheck: "X",
			wantYear:  2005,
			wantWMI:   "1HG",
		},
		{
			name:      "forbidden letter O",
			vin:       "5YJ3E1EA6LF00000O",
			wantValid: false,
			wantYear:  2020,
			wantWMI:   "5YJ",
		},
		{
			name:      "too short",
			vin:       "1HGCV1F37JA",
			wantValid: false,
			wantYear:  2018,
			wantWMI:   "1HG",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := Validate(tc.vin)
			if res.Valid != tc.wantValid {
				t.Fatalf("Validate(%q).Valid = %v, want %v (res=%+v)", tc.vin, res.Valid, tc.wantValid, res)
			}
			if tc.wantCheck != "" && res.ExpectedCheckDigit != tc.wantCheck {
				t.Fatalf("ExpectedCheckDigit = %q, want %q", res.ExpectedCheckDigit, tc.wantCheck)
			}
			if tc.wantYear != 0 && res.ModelYear != tc.wantYear {
				t.Fatalf("ModelYear = %d, want %d", res.ModelYear, tc.wantYear)
			}
			if tc.wantWMI != "" && res.WMI != tc.wantWMI {
				t.Fatalf("WMI = %q, want %q", res.WMI, tc.wantWMI)
			}
		})
	}

	// Verify FixedVIN produces a valid VIN.
	bad := Validate("1HGEM22945L000001")
	if bad.FixedVIN != "1HGEM229X5L000001" {
		t.Fatalf("FixedVIN = %q, want 1HGEM229X5L000001", bad.FixedVIN)
	}
	if !Validate(bad.FixedVIN).Valid {
		t.Fatalf("FixedVIN %q failed validation", bad.FixedVIN)
	}
}

func TestLowVolume6CharWMI(t *testing.T) {
	// Position 3 == '9' -> WMI is pos 1..3 + pos 12..14.
	draft := "1S9123A40LA455001"
	cd, err := CheckDigit(draft)
	if err != nil {
		t.Fatalf("CheckDigit: %v", err)
	}
	full := draft[:8] + string(cd) + draft[9:]
	res := Validate(full)
	if !res.Valid {
		t.Fatalf("expected valid VIN, got %+v", res)
	}
	if res.WMI != "1S9455" {
		t.Fatalf("WMI = %q, want 1S9455", res.WMI)
	}

	// ISO 3780 SAE expansion: 7FA / 7SA are North America / United States (USA).
	reg, ctry := RegionAndCountry("7F")
	if reg != "North America" || ctry != "United States (USA)" {
		t.Fatalf("RegionAndCountry(7F) = %q, %q", reg, ctry)
	}
	reg, ctry = RegionAndCountry("7A")
	if reg != "Oceania" || ctry != "New Zealand" {
		t.Fatalf("RegionAndCountry(7A) = %q, %q", reg, ctry)
	}
}

func TestBuildFromTemplateDeterministic(t *testing.T) {
	rng1 := rand.New(rand.NewPCG(42, 0x9e3779b97f4a7c15))
	rng2 := rand.New(rand.NewPCG(42, 0x9e3779b97f4a7c15))

	v1, err := BuildFromTemplate(rng1, "1HGCV1F3", 'L', 'A')
	if err != nil {
		t.Fatalf("BuildFromTemplate: %v", err)
	}
	v2, err := BuildFromTemplate(rng2, "1HGCV1F3", 'L', 'A')
	if err != nil {
		t.Fatalf("BuildFromTemplate: %v", err)
	}
	if v1 != v2 {
		t.Fatalf("not deterministic: %q vs %q", v1, v2)
	}
	res := Validate(v1)
	if !res.Valid || res.ModelYear != 2020 || res.WMI != "1HG" || res.PlantCode != "A" {
		t.Fatalf("generated VIN invalid or unexpected metadata: %+v", res)
	}
}

func TestDisplayFormatting(t *testing.T) {
	if got := DisplayMake("MERCEDES-BENZ"); got != "Mercedes-Benz" {
		t.Fatalf("DisplayMake = %q", got)
	}
	if got := DisplayMake("BMW"); got != "BMW" {
		t.Fatalf("DisplayMake = %q", got)
	}
	if got := DisplayModel("F-150"); got != "F-150" {
		t.Fatalf("DisplayModel = %q", got)
	}
	if got := DisplayModel("MODEL 3"); got != "Model 3" {
		t.Fatalf("DisplayModel = %q", got)
	}
	if got := DisplayModel("CR-V"); got != "CR-V" {
		t.Fatalf("DisplayModel = %q", got)
	}
}
