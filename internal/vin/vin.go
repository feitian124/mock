// Package vin implements ISO 3779 and US 49 CFR Part 565 VIN validation,
// check-digit calculation, model-year decoding, and synthetic VIN assembly.
package vin

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"unicode"
)

var (
	ErrInvalidLength   = errors.New("VIN must be 17 characters")
	ErrInvalidChar     = errors.New("VIN contains invalid character")
	ErrInvalidTemplate = errors.New("invalid VIN template")
)

// weights are the ISO 3779 / 49 CFR 565 positional weights for positions 1..17.
// Position 9 (index 8) is the check digit itself and carries weight 0.
var weights = [17]int{8, 7, 6, 5, 4, 3, 2, 10, 0, 9, 8, 7, 6, 5, 4, 3, 2}

// yearCodes is the 30-year repeating model-year alphabet (1980..2009, 2010..2039).
const yearCodes = "ABCDEFGHJKLMNPRSTVWXY123456789"

// CharError identifies an illegal character at a 1-based position inside a VIN.
type CharError struct {
	Position int    `json:"position"`
	Char     string `json:"char"`
	Reason   string `json:"reason"`
}

// ValidationResult provides structured ISO 3779 / 49 CFR 565 diagnostics.
type ValidationResult struct {
	Input               string      `json:"input"`
	Normalized          string      `json:"normalized"`
	Valid               bool        `json:"valid"`
	LengthOK            bool        `json:"length_ok"`
	CharsetOK           bool        `json:"charset_ok"`
	InvalidChars        []CharError `json:"invalid_chars,omitempty"`
	CheckDigitOK        bool        `json:"check_digit_ok"`
	ActualCheckDigit    string      `json:"actual_check_digit,omitempty"`
	ExpectedCheckDigit  string      `json:"expected_check_digit,omitempty"`
	FixedVIN            string      `json:"fixed_vin,omitempty"`
	YearCodeValid       bool        `json:"year_code_valid"`
	YearCode            string      `json:"year_code,omitempty"`
	ModelYear           int         `json:"model_year,omitempty"`
	ModelYearCandidates []int       `json:"model_year_candidates,omitempty"`
	Region              string      `json:"region,omitempty"`
	CountryHint         string      `json:"country_hint,omitempty"`
	WMI                 string      `json:"wmi,omitempty"`
	VDS                 string      `json:"vds,omitempty"`
	PlantCode           string      `json:"plant_code,omitempty"`
	Serial              string      `json:"serial,omitempty"`
}

// Normalize removes whitespace and hyphens and uppercases the input.
func Normalize(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '-' {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// transliterate maps an ISO 3779 VIN character to its numeric value.
func transliterate(c byte) (int, bool) {
	if c >= '0' && c <= '9' {
		return int(c - '0'), true
	}
	switch c {
	case 'A', 'J':
		return 1, true
	case 'B', 'K', 'S':
		return 2, true
	case 'C', 'L', 'T':
		return 3, true
	case 'D', 'M', 'U':
		return 4, true
	case 'E', 'N', 'V':
		return 5, true
	case 'F', 'W':
		return 6, true
	case 'G', 'P', 'X':
		return 7, true
	case 'H', 'Y':
		return 8, true
	case 'R', 'Z':
		return 9, true
	default:
		return 0, false
	}
}

// IsValidChar reports whether c is allowed in an ISO 3779 VIN (uppercase A-Z, 0-9 except I, O, Q).
func IsValidChar(c byte) bool {
	_, ok := transliterate(c)
	return ok
}

// CheckDigit computes the ISO 3779 / 49 CFR 565 check digit (position 9) for a 17-char VIN.
// The existing character at position 9 is ignored during summation (weight 0),
// but all 17 positions must be valid VIN characters.
func CheckDigit(vin17 string) (byte, error) {
	if len(vin17) != 17 {
		return 0, ErrInvalidLength
	}
	sum := 0
	for i := 0; i < 17; i++ {
		v, ok := transliterate(vin17[i])
		if !ok {
			return 0, fmt.Errorf("%w %q at position %d", ErrInvalidChar, vin17[i], i+1)
		}
		sum += v * weights[i]
	}
	rem := sum % 11
	if rem == 10 {
		return 'X', nil
	}
	return byte('0' + rem), nil
}

// DecodeYear decodes the model year from position 10, using position 7 to
// disambiguate the 1980-2009 (digit) vs 2010-2039 (letter) 30-year cycles.
func DecodeYear(pos7, pos10 byte) (year int, candidates []int, ok bool) {
	idx := strings.IndexByte(yearCodes, pos10)
	if idx < 0 {
		return 0, nil, false
	}
	y1 := 1980 + idx
	y2 := 2010 + idx
	candidates = []int{y1, y2}
	if pos7 >= 'A' && pos7 <= 'Z' {
		return y2, candidates, true
	}
	if pos7 >= '0' && pos7 <= '9' {
		return y1, candidates, true
	}
	return 0, candidates, true
}

// EncodeYear returns the ISO 3779 model-year character for years 1980..2039.
func EncodeYear(year int) (byte, bool) {
	if year < 1980 || year > 2039 {
		return 0, false
	}
	return yearCodes[(year-1980)%30], true
}

// Validate runs full ISO 3779 / 49 CFR 565 structural and check-digit validation.
func Validate(raw string) ValidationResult {
	norm := Normalize(raw)
	res := ValidationResult{
		Input:      raw,
		Normalized: norm,
		LengthOK:   len(norm) == 17,
		CharsetOK:  true,
	}

	for i := 0; i < len(norm); i++ {
		c := norm[i]
		if !IsValidChar(c) {
			res.CharsetOK = false
			reason := "character not allowed in ISO 3779 VIN"
			if c == 'I' || c == 'O' || c == 'Q' {
				reason = "I, O, and Q are forbidden in ISO 3779 to avoid confusion with 1 and 0"
			}
			res.InvalidChars = append(res.InvalidChars, CharError{
				Position: i + 1,
				Char:     string(c),
				Reason:   reason,
			})
		}
	}

	if len(norm) >= 3 {
		wmi := norm[:3]
		if len(norm) == 17 && norm[2] == '9' {
			wmi = norm[:3] + norm[11:14]
		}
		res.WMI = wmi
		res.Region, res.CountryHint = RegionAndCountry(norm[:2])
	}
	if len(norm) >= 8 {
		res.VDS = norm[3:8]
	}
	if len(norm) >= 9 {
		res.ActualCheckDigit = string(norm[8])
	}
	if len(norm) >= 10 {
		res.YearCode = string(norm[9])
		if len(norm) >= 10 {
			y, cands, ok := DecodeYear(norm[6], norm[9])
			res.YearCodeValid = ok
			res.ModelYear = y
			res.ModelYearCandidates = cands
		}
	}
	if len(norm) >= 11 {
		res.PlantCode = string(norm[10])
	}
	if len(norm) == 17 {
		res.Serial = norm[11:17]
	}

	if res.LengthOK && res.CharsetOK {
		exp, err := CheckDigit(norm)
		if err == nil {
			res.ExpectedCheckDigit = string(exp)
			res.CheckDigitOK = norm[8] == exp
			if !res.CheckDigitOK {
				res.FixedVIN = norm[:8] + string(exp) + norm[9:]
			}
		}
	}

	res.Valid = res.LengthOK && res.CharsetOK && res.CheckDigitOK && res.YearCodeValid
	return res
}

// BuildFromTemplate builds a valid 17-character synthetic VIN from a real
// (prefix8, yearChar, plantChar) template by drawing a random 6-digit serial
// from rng and computing the ISO 3779 check digit at position 9.
func BuildFromTemplate(rng *rand.Rand, prefix8 string, yearChar, plantChar byte) (string, error) {
	if len(prefix8) != 8 {
		return "", fmt.Errorf("%w: prefix8 length must be 8", ErrInvalidTemplate)
	}
	for i := 0; i < 8; i++ {
		if !IsValidChar(prefix8[i]) {
			return "", fmt.Errorf("%w: invalid char %q in prefix8", ErrInvalidTemplate, prefix8[i])
		}
	}
	if strings.IndexByte(yearCodes, yearChar) < 0 || !IsValidChar(plantChar) {
		return "", fmt.Errorf("%w: invalid year or plant code", ErrInvalidTemplate)
	}
	serialNum := 1 + rng.IntN(999999)
	draft := fmt.Sprintf("%s0%c%c%06d", prefix8, yearChar, plantChar, serialNum)
	cd, err := CheckDigit(draft)
	if err != nil {
		return "", err
	}
	return draft[:8] + string(cd) + draft[9:], nil
}

// RegionAndCountry returns the ISO 3780 geographic region and an offline
// country hint derived from the first two WMI characters.
func RegionAndCountry(wmi2 string) (region, country string) {
	if len(wmi2) < 1 {
		return "", ""
	}
	c1 := wmi2[0]
	var c2 byte
	if len(wmi2) >= 2 {
		c2 = wmi2[1]
	}

	switch {
	case c1 >= 'A' && c1 <= 'H':
		region = "Africa"
	case c1 >= 'J' && c1 <= 'R':
		region = "Asia"
	case c1 >= 'S' && c1 <= 'Z':
		region = "Europe"
	case c1 >= '1' && c1 <= '5':
		region = "North America"
	case c1 == '6':
		region = "Oceania"
	case c1 == '7':
		// ISO 3780 / SAE expansion: 7A-7E = New Zealand (Oceania); 7F-7Z, 70-79 = United States (North America).
		if c2 >= 'A' && c2 <= 'E' {
			region = "Oceania"
		} else {
			region = "North America"
		}
	case c1 == '8' || c1 == '9':
		region = "South America"
	}

	switch c1 {
	case '1', '4', '5':
		country = "United States (USA)"
	case '7':
		if c2 >= 'A' && c2 <= 'E' {
			country = "New Zealand"
		} else {
			country = "United States (USA)"
		}
	case '2':
		country = "Canada"
	case '3':
		if c2 >= 'A' && c2 <= 'W' {
			country = "Mexico"
		}
	case 'J':
		country = "Japan"
	case 'K':
		if c2 >= 'L' && c2 <= 'R' {
			country = "South Korea"
		}
	case 'L':
		country = "China"
	case 'S':
		if c2 >= 'A' && c2 <= 'M' {
			country = "United Kingdom (UK)"
		} else if c2 >= 'N' && c2 <= 'T' {
			country = "Germany"
		} else if c2 >= 'U' && c2 <= 'Z' {
			country = "Poland"
		}
	case 'T':
		if c2 >= 'J' && c2 <= 'P' {
			country = "Czech Republic"
		} else if c2 >= 'R' && c2 <= 'V' {
			country = "Hungary"
		}
	case 'V':
		if c2 >= 'F' && c2 <= 'R' {
			country = "France"
		} else if c2 >= 'S' && c2 <= 'W' {
			country = "Spain"
		}
	case 'W':
		country = "Germany"
	case 'Y':
		if c2 >= 'S' && c2 <= 'W' {
			country = "Sweden"
		}
	case 'Z':
		if c2 >= 'A' && c2 <= 'R' {
			country = "Italy"
		}
	case '6':
		country = "Australia"
	case '9':
		if (c2 >= 'A' && c2 <= 'E') || (c2 >= '3' && c2 <= '9') {
			country = "Brazil"
		}
	}
	return region, country
}

var exactMakeDisplay = map[string]string{
	"BMW":           "BMW",
	"GMC":           "GMC",
	"RAM":           "Ram",
	"MINI":          "MINI",
	"FIAT":          "FIAT",
	"KIA":           "Kia",
	"KTM":           "KTM",
	"MV AGUSTA":     "MV Agusta",
	"MCLAREN":       "McLaren",
	"MERCEDES-BENZ": "Mercedes-Benz",
	"ROLLS-ROYCE":   "Rolls-Royce",
	"ALFA ROMEO":    "Alfa Romeo",
	"ASTON MARTIN":  "Aston Martin",
	"LAND ROVER":    "Land Rover",
	"HARLEY-DAVIDSON": "Harley-Davidson",
	"CAN-AM":        "Can-Am",
}

// DisplayMake formats an uppercase stored make code into brand-accurate casing.
func DisplayMake(raw string) string {
	up := strings.ToUpper(strings.TrimSpace(raw))
	if up == "" {
		return ""
	}
	if d, ok := exactMakeDisplay[up]; ok {
		return d
	}
	return titleWords(up)
}

// DisplayModel formats an uppercase stored model name while keeping alphanumeric
// trim/series codes (F-150, CR-V, RAV4, X5, RX350, GT-R) uppercase.
func DisplayModel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	words := strings.Fields(s)
	for i, w := range words {
		words[i] = formatModelToken(w)
	}
	return strings.Join(words, " ")
}

func titleWords(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if strings.Contains(w, "-") {
			parts := strings.Split(w, "-")
			for j, p := range parts {
				parts[j] = capWord(p)
			}
			words[i] = strings.Join(parts, "-")
		} else {
			words[i] = capWord(w)
		}
	}
	return strings.Join(words, " ")
}

func formatModelToken(tok string) string {
	up := strings.ToUpper(tok)
	// Keep short acronyms (<=3 letters) or tokens containing digits/hyphens uppercase
	// (e.g. F-150, CR-V, RAV4, MDX, GTI, X5, EV6, IONIQA -> handled below).
	hasDigit := false
	for _, r := range up {
		if unicode.IsDigit(r) {
			hasDigit = true
			break
		}
	}
	if hasDigit || len(up) <= 3 {
		return up
	}
	if strings.Contains(up, "-") {
		parts := strings.Split(up, "-")
		allShort := true
		for _, p := range parts {
			if len(p) > 3 {
				allShort = false
			}
		}
		if allShort {
			return up
		}
		for i, p := range parts {
			parts[i] = formatModelToken(p)
		}
		return strings.Join(parts, "-")
	}
	return capWord(up)
}

func capWord(w string) string {
	if w == "" {
		return ""
	}
	runes := []rune(strings.ToLower(w))
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}
