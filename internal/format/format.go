// Package format turns raw USPS-style uppercase address fields into
// human-friendly display strings.
package format

import (
	"strings"
	"unicode"
)

// StateNames maps US state postal codes (plus DC) to full names.
var StateNames = map[string]string{
	"AL": "Alabama", "AK": "Alaska", "AZ": "Arizona", "AR": "Arkansas",
	"CA": "California", "CO": "Colorado", "CT": "Connecticut", "DE": "Delaware",
	"DC": "District of Columbia", "FL": "Florida", "GA": "Georgia", "HI": "Hawaii",
	"ID": "Idaho", "IL": "Illinois", "IN": "Indiana", "IA": "Iowa",
	"KS": "Kansas", "KY": "Kentucky", "LA": "Louisiana", "ME": "Maine",
	"MD": "Maryland", "MA": "Massachusetts", "MI": "Michigan", "MN": "Minnesota",
	"MS": "Mississippi", "MO": "Missouri", "MT": "Montana", "NE": "Nebraska",
	"NV": "Nevada", "NH": "New Hampshire", "NJ": "New Jersey", "NM": "New Mexico",
	"NY": "New York", "NC": "North Carolina", "ND": "North Dakota", "OH": "Ohio",
	"OK": "Oklahoma", "OR": "Oregon", "PA": "Pennsylvania", "RI": "Rhode Island",
	"SC": "South Carolina", "SD": "South Dakota", "TN": "Tennessee", "TX": "Texas",
	"UT": "Utah", "VT": "Vermont", "VA": "Virginia", "WA": "Washington",
	"WV": "West Virginia", "WI": "Wisconsin", "WY": "Wyoming",
}

// StateName returns the full name for a state code, or the code itself.
func StateName(code string) string {
	if name, ok := StateNames[code]; ok {
		return name
	}
	return code
}

// keepUpper are tokens that USPS style keeps fully uppercase when title-casing.
var keepUpper = map[string]bool{
	"N": true, "S": true, "E": true, "W": true,
	"NE": true, "NW": true, "SE": true, "SW": true,
	"US": true, "PO": true,
}

// TitleCase converts USPS-style uppercase text ("E 5TH ST", "O'BRIEN",
// "WINSTON-SALEM") into title case ("E 5th St", "O'Brien", "Winston-Salem").
// Tokens containing digits are preserved (ordinal suffixes are lowercased),
// and common directionals / "US" / "PO" stay uppercase.
func TitleCase(s string) string {
	fields := strings.Fields(s)
	for i, f := range fields {
		fields[i] = titleToken(f)
	}
	return strings.Join(fields, " ")
}

func titleToken(tok string) string {
	if tok == "" {
		return tok
	}
	if strings.Contains(tok, "-") {
		parts := strings.Split(tok, "-")
		for i, p := range parts {
			parts[i] = titleToken(p)
		}
		return strings.Join(parts, "-")
	}
	if idx := strings.Index(tok, "'"); idx > 0 && idx < len(tok)-1 {
		return titleToken(tok[:idx]) + "'" + titleToken(tok[idx+1:])
	}
	if hasDigit(tok) {
		up := strings.ToUpper(tok)
		for _, suf := range []string{"ST", "ND", "RD", "TH"} {
			if len(up) > len(suf) && strings.HasSuffix(up, suf) && allDigits(up[:len(up)-len(suf)]) {
				return up[:len(up)-len(suf)] + strings.ToLower(suf)
			}
		}
		return up
	}
	up := strings.ToUpper(tok)
	if keepUpper[up] {
		return up
	}
	runes := []rune(strings.ToLower(tok))
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// SmartCity keeps already mixed-case city names (as found in ZIP metadata)
// and title-cases all-uppercase ones coming from the address table.
func SmartCity(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if s == strings.ToUpper(s) {
		return TitleCase(s)
	}
	return s
}

// Line1 builds "901 E Main St" from the raw number and street fields.
func Line1(number, street string) string {
	num := strings.TrimSpace(number)
	st := TitleCase(strings.TrimSpace(street))
	if num == "" {
		return st
	}
	if st == "" {
		return num
	}
	return num + " " + st
}

// SingleLine formats an address on one line, e.g.
// "901 E Main St, Logansport, IN 46947".
func SingleLine(line1, line2, city, state, zip string) string {
	var parts []string
	if line1 != "" {
		parts = append(parts, line1)
	}
	if line2 != "" {
		parts = append(parts, line2)
	}
	loc := strings.TrimSpace(city)
	if state != "" {
		loc += ", " + state
	}
	if zip != "" {
		loc += " " + zip
	}
	loc = strings.Trim(loc, ", ")
	if loc != "" {
		parts = append(parts, loc)
	}
	return strings.Join(parts, ", ")
}

// Multiline formats an address on USPS-style lines.
func Multiline(line1, line2, city, state, zip string) string {
	var b strings.Builder
	if line1 != "" {
		b.WriteString(line1)
		b.WriteString("\n")
	}
	if line2 != "" {
		b.WriteString(line2)
		b.WriteString("\n")
	}
	loc := strings.TrimSpace(city)
	if state != "" {
		loc += ", " + state
	}
	if zip != "" {
		loc += " " + zip
	}
	b.WriteString(strings.Trim(loc, ", "))
	return b.String()
}

func hasDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
