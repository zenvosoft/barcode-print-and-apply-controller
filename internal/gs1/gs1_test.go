package gs1

import (
	"strings"
	"testing"
)

func TestCheckDigits(t *testing.T) {
	// 629104150021 -> 3 and 37610425002123456 -> 9 are the worked examples in
	// the GS1 documentation for GTIN-13 and SSCC.
	if got := CheckDigit("629104150021"); got != '3' {
		t.Errorf("GTIN-13 check digit %c", got)
	}
	if got := CheckDigit("37610425002123456"); got != '9' {
		t.Errorf("SSCC check digit %c", got)
	}
	if got, err := GTIN14("6291041500213"); err != nil || got != "06291041500213" {
		t.Error(got, err)
	}
	if _, err := GTIN14("6291041500214"); err == nil {
		t.Error("wrong check digit accepted")
	}
	if got, err := SSCC("3", "7610425", 2123456); err != nil || got != "376104250021234569" {
		t.Error(got, err)
	}
	if _, err := SSCC("0", "123456789012", 10000); err == nil {
		t.Error("overflow accepted")
	}
}

func TestPatterns(t *testing.T) {
	seen := map[string]bool{}
	if len(patterns) != 107 {
		t.Fatal(len(patterns))
	}
	for v, p := range patterns {
		sum, bars := 0, 0
		for i, w := range p {
			sum += int(w - '0')
			if i%2 == 0 {
				bars += int(w - '0')
			}
		}
		if v < 106 && (sum != 11 || bars%2 != 0) || v == 106 && sum != 13 || seen[p] {
			t.Errorf("pattern %d %s", v, p)
		}
		seen[p] = true
	}
}

func TestDataAndParse(t *testing.T) {
	in := []Element{{"01", "06291041500213"}, {"10", "L-7/a"}, {"17", "270131"}, {"21", "A12345"}}
	data, err := Data(in)
	if err != nil {
		t.Fatal(err)
	}
	if data != "010629104150021310L-7/a\x1d1727013121A12345" {
		t.Fatalf("%q", data)
	}
	for _, scan := range []string{data, "]C1" + data, Readable(in) + "\r\n"} {
		out, err := Parse(scan)
		if err != nil || Readable(out) != Readable(in) {
			t.Error(out, err)
		}
	}
	for _, bad := range []string{"", "99123", "0106291041500214", "0112", "17271331", "(01)123", "10", strings.Repeat("9", 5)} {
		if out, err := Parse(bad); err == nil {
			t.Errorf("%q accepted as %v", bad, out)
		}
	}
	if _, err := Data([]Element{{"10", "ABCDEFGHIJKLMNOPQRST"}, {"21", "ABCDEFGHIJKLMNOPQRST"}, {"240", "1234567"}}); err == nil {
		t.Error("too much data accepted")
	}
}

func TestSymbols(t *testing.T) {
	cases := map[string]string{
		"00376104250021234569":        ">;>800376104250021234569",
		"10AB>1":                      ">:>810AB>01",
		"10AB12345":                   ">:>810AB1>52345",
		"0106291041500213103\x1d3712": ">;>8010629104150021310>63>8>53712",
	}
	for data, want := range cases {
		got := ZPL(data)
		if got != want {
			t.Errorf("%q: %s, want %s", data, got, want)
		}
		a, b := encode(data), []int{}
		if v, err := fromZPL(got); err == nil {
			b = v
		}
		if len(a) != len(b) {
			t.Fatalf("%q: %v and %v", data, a, b)
		}
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("%q: %v and %v", data, a, b)
			}
		}
	}
	// SSCC: start, FNC1, 10 pairs, check and stop are 13 symbols of 11
	// modules and a stop of 13.
	bars, err := Bars(ZPL("00376104250021234569"))
	total := 0
	for _, w := range bars {
		total += w
	}
	if err != nil || total != 13*11+13 {
		t.Error(total, err)
	}
	if _, err := Bars(">;123"); err == nil {
		t.Error("odd digits accepted")
	}
}
