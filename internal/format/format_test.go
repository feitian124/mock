package format

import "testing"

func TestTitleCase(t *testing.T) {
	cases := map[string]string{
		"E 5TH ST":             "E 5th St",
		"N MAIN ST":            "N Main St",
		"W 42ND ST":            "W 42nd St",
		"O'BRIEN AVE":          "O'Brien Ave",
		"WINSTON-SALEM RD":     "Winston-Salem Rd",
		"123B":                 "123B",
		"US 31":                "US 31",
		"PO BOX":               "PO Box",
		"SAINT LOUIS":          "Saint Louis",
		"MC CORDSVILLE":        "Mc Cordsville",
		"  multiple   spaces ": "Multiple Spaces",
		"":                     "",
	}
	for in, want := range cases {
		if got := TitleCase(in); got != want {
			t.Errorf("TitleCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSmartCity(t *testing.T) {
	if got := SmartCity("BEVERLY HILLS"); got != "Beverly Hills" {
		t.Errorf("SmartCity uppercase = %q", got)
	}
	if got := SmartCity("McAllen"); got != "McAllen" {
		t.Errorf("SmartCity mixed case = %q", got)
	}
	if got := SmartCity("  "); got != "" {
		t.Errorf("SmartCity blank = %q", got)
	}
}

func TestLineFormatting(t *testing.T) {
	if got := Line1("901", "E MAIN ST"); got != "901 E Main St" {
		t.Errorf("Line1 = %q", got)
	}
	if got := Line1("", "ROSE AVE"); got != "Rose Ave" {
		t.Errorf("Line1 empty number = %q", got)
	}
	got := SingleLine("901 E Main St", "Apt 4", "Logansport", "IN", "46947")
	want := "901 E Main St, Apt 4, Logansport, IN 46947"
	if got != want {
		t.Errorf("SingleLine = %q, want %q", got, want)
	}
	got = SingleLine("901 E Main St", "", "Logansport", "IN", "46947")
	want = "901 E Main St, Logansport, IN 46947"
	if got != want {
		t.Errorf("SingleLine no line2 = %q, want %q", got, want)
	}
	got = Multiline("901 E Main St", "Apt 4", "Logansport", "IN", "46947")
	want = "901 E Main St\nApt 4\nLogansport, IN 46947"
	if got != want {
		t.Errorf("Multiline = %q, want %q", got, want)
	}
}

func TestStateName(t *testing.T) {
	if StateName("CA") != "California" || StateName("DC") != "District of Columbia" {
		t.Errorf("unexpected state names: %q %q", StateName("CA"), StateName("DC"))
	}
	if StateName("XX") != "XX" {
		t.Errorf("unknown state should fall back to code, got %q", StateName("XX"))
	}
}
