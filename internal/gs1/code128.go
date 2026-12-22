package gs1

import (
	"fmt"
	"strings"
)

// Code 128 symbol values with a special meaning.
const (
	codeC  = 99
	codeB  = 100
	fnc1   = 102
	startB = 104
	startC = 105
	stop   = 106
)

// patterns holds the widths of bar, space, bar, space, bar, space for each
// symbol value; the stop symbol has a seventh element.
var patterns = strings.Fields(`212222 222122 222221 121223 121322 131222 122213 122312 132212 221213
221312 231212 112232 122132 122231 113222 123122 123221 223211 221132
221231 213212 223112 312131 311222 321122 321221 312212 322112 322211
212123 212321 232121 111323 131123 131321 112313 132113 132311 211313
231113 231311 112133 112331 132131 113123 113321 133121 313121 211331
231131 213113 213311 213131 311123 311321 331121 312113 312311 332111
314111 221411 431111 111224 111422 121124 121421 141122 141221 112214
112412 122114 122411 142112 142211 241211 221114 413111 241112 134111
111242 121142 121241 114212 124112 124211 411212 421112 421211 212141
214121 412121 111143 111341 131141 114113 114311 411113 411311 113141
114131 311141 411131 211412 211214 211232 2331112`)

// encode chooses the shortest usual mix of subset C (two digits per symbol)
// and subset B for GS1 data. The result has no check symbol and no stop.
func encode(data string) []int {
	run := func(i int) int {
		n := 0
		for i+n < len(data) && data[i+n] >= '0' && data[i+n] <= '9' {
			n++
		}
		return n
	}
	var out []int
	inC := run(0) >= 4
	if inC {
		out = append(out, startC, fnc1)
	} else {
		out = append(out, startB, fnc1)
	}
	for i := 0; i < len(data); {
		if data[i] == Separator[0] {
			out = append(out, fnc1)
			i++
			continue
		}
		n := run(i)
		switch {
		case inC && n >= 2:
			out = append(out, int(data[i]-'0')*10+int(data[i+1]-'0'))
			i += 2
		case inC:
			out = append(out, codeB)
			inC = false
		case n >= 4 && n%2 == 0:
			out = append(out, codeC)
			inC = true
		default:
			out = append(out, int(data[i])-32)
			i++
		}
	}
	return out
}

// ZPL writes data as the field data of a ZPL ^BC command in its normal mode.
// The start code, the subset changes and every FNC1 are explicit, so the
// result does not depend on how a printer interprets plain digits.
func ZPL(data string) string {
	var b strings.Builder
	inC := false
	for i, v := range encode(data) {
		switch {
		case i == 0 && v == startC:
			b.WriteString(">;")
			inC = true
		case i == 0:
			b.WriteString(">:")
		case v == fnc1:
			b.WriteString(">8")
		case inC && v == codeB:
			b.WriteString(">6")
			inC = false
		case inC:
			fmt.Fprintf(&b, "%02d", v)
		case v == codeC:
			b.WriteString(">5")
			inC = true
		case v == '>'-32:
			b.WriteString(">0")
		default:
			b.WriteByte(byte(v + 32))
		}
	}
	return b.String()
}

// fromZPL reads ^BC field data back into symbol values. Data without a start
// code begins in subset B, as printers do.
func fromZPL(field string) ([]int, error) {
	out := []int{startB}
	inC := false
	switch {
	case strings.HasPrefix(field, ">;"):
		out[0], inC, field = startC, true, field[2:]
	case strings.HasPrefix(field, ">:"):
		field = field[2:]
	}
	for i := 0; i < len(field); {
		c := field[i]
		if c == '>' {
			if i+1 == len(field) {
				return nil, fmt.Errorf("the barcode data ends with >")
			}
			switch field[i+1] {
			case '8':
				out = append(out, fnc1)
			case '6':
				out, inC = append(out, codeB), false
			case '5':
				out, inC = append(out, codeC), true
			case '0':
				out = append(out, '>'-32)
			case '<':
				out = append(out, '^'-32)
			case '=':
				out = append(out, '~'-32)
			default:
				return nil, fmt.Errorf("the barcode code >%c is not supported by the preview", field[i+1])
			}
			i += 2
			continue
		}
		if inC {
			if i+1 >= len(field) || !Digits(field[i:i+2]) {
				return nil, fmt.Errorf("the barcode has an odd number of digits in subset C")
			}
			out = append(out, int(c-'0')*10+int(field[i+1]-'0'))
			i += 2
			continue
		}
		if c < 32 || c > 126 {
			return nil, fmt.Errorf("the barcode has a character that Code 128 B cannot hold")
		}
		out = append(out, int(c)-32)
		i++
	}
	return out, nil
}

// Bars turns ^BC field data into element widths in modules, starting with a
// bar and ending with the stop symbol. The check symbol is added: start value
// plus position times value, modulo 103.
func Bars(field string) ([]int, error) {
	values, err := fromZPL(field)
	if err != nil {
		return nil, err
	}
	sum := values[0]
	for i, v := range values[1:] {
		sum += (i + 1) * v
	}
	values = append(values, sum%103, stop)
	var out []int
	for _, v := range values {
		for _, w := range patterns[v] {
			out = append(out, int(w-'0'))
		}
	}
	return out, nil
}
