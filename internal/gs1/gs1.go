// Package gs1 builds and reads GS1 element strings, the data inside the
// barcodes on cases and pallets, and turns them into Code 128 symbols.
package gs1

import (
	"fmt"
	"strings"
)

// Separator ends a field of variable length inside a barcode. Scanners send
// the FNC1 character as this control code.
const Separator = "\x1d"

// MaxData is the most characters a GS1-128 symbol may hold, separators
// between fields included and the leading FNC1 not.
const MaxData = 48

// AI describes an application identifier, the prefix that names a field.
type AI struct {
	Code    string
	Name    string
	Fixed   int // exact length, or 0
	Max     int // longest value when the length is variable
	Numeric bool
	Check   bool // the last digit is a check digit
	Date    bool // YYMMDD
}

// Known lists the application identifiers this package understands.
var Known = []AI{
	{Code: "00", Name: "SSCC, logistic unit", Fixed: 18, Numeric: true, Check: true},
	{Code: "01", Name: "GTIN", Fixed: 14, Numeric: true, Check: true},
	{Code: "02", Name: "GTIN of contents", Fixed: 14, Numeric: true, Check: true},
	{Code: "10", Name: "Batch or lot", Max: 20},
	{Code: "11", Name: "Production date", Fixed: 6, Numeric: true, Date: true},
	{Code: "13", Name: "Packaging date", Fixed: 6, Numeric: true, Date: true},
	{Code: "15", Name: "Best before date", Fixed: 6, Numeric: true, Date: true},
	{Code: "17", Name: "Expiration date", Fixed: 6, Numeric: true, Date: true},
	{Code: "21", Name: "Serial number", Max: 20},
	{Code: "37", Name: "Count of contents", Max: 8, Numeric: true},
	{Code: "240", Name: "Additional product ID", Max: 30},
	{Code: "400", Name: "Customer order number", Max: 30},
	{Code: "3103", Name: "Net weight, kg with 3 decimals", Fixed: 6, Numeric: true},
}

// Lookup finds an application identifier.
func Lookup(code string) (AI, bool) {
	for _, a := range Known {
		if a.Code == code {
			return a, true
		}
	}
	return AI{}, false
}

// Element is one field of a barcode.
type Element struct {
	AI    string
	Value string
}

// CheckDigit returns the GS1 modulo 10 check digit for the digits before it:
// weights 3 and 1 alternate from the right, starting with 3.
func CheckDigit(digits string) byte {
	sum := 0
	for i := 0; i < len(digits); i++ {
		n := int(digits[len(digits)-1-i] - '0')
		if i%2 == 0 {
			n *= 3
		}
		sum += n
	}
	return byte('0' + (10-sum%10)%10)
}

// Digits reports whether s is not empty and holds only the digits 0 to 9.
func Digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func checked(s string) bool { return CheckDigit(s[:len(s)-1]) == s[len(s)-1] }

// GTIN14 pads a GTIN-8, 12, 13 or 14 to 14 digits and tests its check digit.
func GTIN14(s string) (string, error) {
	if !Digits(s) {
		return "", fmt.Errorf("a GTIN has digits only")
	}
	switch len(s) {
	case 8, 12, 13, 14:
	default:
		return "", fmt.Errorf("a GTIN has 8, 12, 13 or 14 digits, not %d", len(s))
	}
	if !checked(s) {
		return "", fmt.Errorf("the check digit is wrong: %c was expected", CheckDigit(s[:len(s)-1]))
	}
	return strings.Repeat("0", 14-len(s)) + s, nil
}

// SSCC builds an 18 digit serial shipping container code: extension digit,
// company prefix, serial reference filled up to 17 digits, check digit.
func SSCC(extension, prefix string, serial int64) (string, error) {
	room := 17 - len(extension) - len(prefix)
	if len(extension) != 1 || !Digits(extension) || !Digits(prefix) || room < 1 {
		return "", fmt.Errorf("the extension digit or the company prefix is not valid")
	}
	ref := fmt.Sprintf("%0*d", room, serial)
	if serial < 0 || len(ref) > room {
		return "", fmt.Errorf("the serial references for prefix %s are used up", prefix)
	}
	s := extension + prefix + ref
	return s + string(CheckDigit(s)), nil
}

// character reports whether c is in GS1 character set 82, the characters
// allowed in lots and serial numbers.
func character(c byte) bool {
	switch {
	case c >= '0' && c <= '9', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		return true
	}
	return strings.IndexByte("!\"%&'()*+,-./:;<=>?_", c) >= 0
}

// Text reports whether every character of s may be used in a variable field.
func Text(s string) bool {
	for i := 0; i < len(s); i++ {
		if !character(s[i]) {
			return false
		}
	}
	return true
}

// Check tests one element.
func Check(e Element) error {
	a, ok := Lookup(e.AI)
	if !ok {
		return fmt.Errorf("application identifier (%s) is not supported", e.AI)
	}
	switch {
	case e.Value == "":
		return fmt.Errorf("(%s) %s is empty", a.Code, a.Name)
	case a.Fixed > 0 && len(e.Value) != a.Fixed:
		return fmt.Errorf("(%s) %s needs %d characters, not %d", a.Code, a.Name, a.Fixed, len(e.Value))
	case a.Fixed == 0 && len(e.Value) > a.Max:
		return fmt.Errorf("(%s) %s has at most %d characters", a.Code, a.Name, a.Max)
	case a.Numeric && !Digits(e.Value):
		return fmt.Errorf("(%s) %s has digits only", a.Code, a.Name)
	case !Text(e.Value):
		return fmt.Errorf("(%s) %s has a character that GS1 barcodes do not allow", a.Code, a.Name)
	case a.Check && !checked(e.Value):
		return fmt.Errorf("(%s) %s has a wrong check digit", a.Code, a.Name)
	}
	if a.Date {
		month, day := e.Value[2:4], e.Value[4:]
		if month < "01" || month > "12" || day > "31" { // day 00 means the end of the month
			return fmt.Errorf("(%s) %s is not a date", a.Code, a.Name)
		}
	}
	return nil
}

// Data joins elements into the string a scanner reports. A separator follows
// a variable field unless it is the last one.
func Data(elements []Element) (string, error) {
	var b strings.Builder
	for i, e := range elements {
		if err := Check(e); err != nil {
			return "", err
		}
		b.WriteString(e.AI + e.Value)
		if a, _ := Lookup(e.AI); a.Fixed == 0 && i < len(elements)-1 {
			b.WriteString(Separator)
		}
	}
	if b.Len() > MaxData {
		return "", fmt.Errorf("the barcode would hold %d characters; GS1-128 allows %d", b.Len(), MaxData)
	}
	return b.String(), nil
}

// Readable writes elements with brackets, as printed below a barcode.
func Readable(elements []Element) string {
	var b strings.Builder
	for _, e := range elements {
		b.WriteString("(" + e.AI + ")" + e.Value)
	}
	return b.String()
}

// Parse reads scanner output or text typed with brackets. A symbology prefix
// such as ]C1 is accepted.
func Parse(scan string) ([]Element, error) {
	s := strings.Trim(scan, " \r\n\t")
	for _, prefix := range []string{"]C1", "]d2", "]Q3", "]e0"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimPrefix(s, Separator)
	if s == "" {
		return nil, fmt.Errorf("the scan is empty")
	}
	if strings.HasPrefix(s, "(") {
		return parseReadable(s)
	}
	var out []Element
	for s != "" {
		a, ok := prefixOf(s)
		if !ok {
			return nil, fmt.Errorf("%q does not start with a known application identifier", clip(s))
		}
		s = s[len(a.Code):]
		value := ""
		if a.Fixed > 0 {
			if len(s) < a.Fixed {
				return nil, fmt.Errorf("(%s) %s is too short", a.Code, a.Name)
			}
			value, s = s[:a.Fixed], strings.TrimPrefix(s[a.Fixed:], Separator)
		} else {
			value, s, _ = strings.Cut(s, Separator)
		}
		e := Element{a.Code, value}
		if err := Check(e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func parseReadable(s string) ([]Element, error) {
	var out []Element
	for s != "" {
		end := strings.IndexByte(s, ')')
		if s[0] != '(' || end < 0 {
			return nil, fmt.Errorf("%q is not written as (AI)value", clip(s))
		}
		e := Element{AI: s[1:end]}
		s = s[end+1:]
		// A value may contain a bracket, so only "(known identifier)" ends it.
		next := len(s)
		for i := 0; i < len(s); i++ {
			if s[i] != '(' {
				continue
			}
			if e := strings.IndexByte(s[i:], ')'); e > 0 {
				if _, ok := Lookup(s[i+1 : i+e]); ok {
					next = i
					break
				}
			}
		}
		e.Value, s = strings.TrimSpace(s[:next]), s[next:]
		if err := Check(e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func prefixOf(s string) (AI, bool) {
	for n := 4; n >= 2; n-- {
		if len(s) >= n {
			if a, ok := Lookup(s[:n]); ok {
				return a, true
			}
		}
	}
	return AI{}, false
}

func clip(s string) string {
	if len(s) > 20 {
		return s[:20]
	}
	return s
}
