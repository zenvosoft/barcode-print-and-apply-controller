package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/gs1"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/zpl"
)

var rePlaceholder = regexp.MustCompile(`\{([a-z0-9_]+)(?::([0-9, ]+))?\}`)

// Placeholder explains one field that a template can use.
type Placeholder struct {
	Name string
	Text string
}

// Placeholders lists what a template may contain.
var Placeholders = []Placeholder{
	{"gs1:01,17,10", "data for a ^BC barcode with these GS1 fields, in this order"},
	{"hri:01,17,10", "the same fields as readable text with brackets"},
	{"sscc", "serial shipping container code, 18 digits, new for each label"},
	{"serial", "serial number of the product, new for each label"},
	{"gtin", "GTIN, 14 digits"},
	{"product", "product code"},
	{"description", "product description"},
	{"lot", "lot of the run"},
	{"order", "customer order number"},
	{"customer", "customer"},
	{"produced", "production date"},
	{"expires", "expiry date"},
	{"pack_qty", "pieces in the unit"},
	{"net_kg", "net weight in kg"},
	{"seq", "position of the label in the run"},
	{"run", "run number"},
}

// Fields a barcode can carry, with where their value comes from.
func elementValue(ai string, r Run, l Label) (string, error) {
	date := func(t time.Time, name string) (string, error) {
		if t.IsZero() {
			return "", fmt.Errorf("the run has no %s for field (%s)", name, ai)
		}
		return t.Local().Format("060102"), nil
	}
	need := func(v, name string) (string, error) {
		if v == "" {
			return "", fmt.Errorf("the run has no %s for field (%s)", name, ai)
		}
		return v, nil
	}
	switch ai {
	case "00":
		return need(l.SSCC, "SSCC")
	case "01", "02":
		return need(r.Copy.GTIN, "GTIN")
	case "10":
		return need(r.Lot, "lot")
	case "11", "13":
		return date(r.Produced, "production date")
	case "15", "17":
		return date(r.Expires, "expiry date")
	case "21":
		return need(l.Serial, "serial number")
	case "37":
		if r.Copy.PackQty < 1 {
			return "", fmt.Errorf("the product has no pack quantity for field (37)")
		}
		return fmt.Sprint(r.Copy.PackQty), nil
	case "240":
		return need(r.Copy.Code, "product code")
	case "400":
		return need(r.Order, "order number")
	case "3103":
		grams := int64(r.Copy.NetKg*1000 + 0.5)
		if grams < 1 || grams > 999999 {
			return "", fmt.Errorf("the net weight does not fit field (3103)")
		}
		return fmt.Sprintf("%06d", grams), nil
	}
	return "", fmt.Errorf("the controller cannot fill field (%s)", ai)
}

func elements(list string, r Run, l Label) ([]gs1.Element, error) {
	var out []gs1.Element
	for _, ai := range strings.Split(list, ",") {
		ai = strings.TrimSpace(ai)
		v, err := elementValue(ai, r, l)
		if err != nil {
			return nil, err
		}
		out = append(out, gs1.Element{AI: ai, Value: v})
	}
	return out, nil
}

// needs reports which numbers a template asks for.
func needs(body string) (sscc, serial bool) {
	for _, m := range rePlaceholder.FindAllStringSubmatch(body, -1) {
		sscc = sscc || m[1] == "sscc"
		serial = serial || m[1] == "serial"
		if m[1] == "gs1" || m[1] == "hri" {
			for _, ai := range strings.Split(m[2], ",") {
				sscc = sscc || strings.TrimSpace(ai) == "00"
				serial = serial || strings.TrimSpace(ai) == "21"
			}
		}
	}
	return sscc, serial
}

// fill replaces every placeholder. codes is the data of each barcode in the
// order of the template.
func fill(t Template, r Run, l Label) (body string, codes []string, err error) {
	fail := func(e error) {
		if err == nil {
			err = e
		}
	}
	day := func(d time.Time) string {
		if d.IsZero() {
			return ""
		}
		return strings.ToUpper(d.Local().Format(strings.Replace(r.DateFormat, "JAN", "Jan", 1)))
	}
	body = rePlaceholder.ReplaceAllStringFunc(t.Body, func(found string) string {
		m := rePlaceholder.FindStringSubmatch(found)
		switch m[1] {
		case "gs1", "hri":
			e, e2 := elements(m[2], r, l)
			if e2 != nil {
				fail(e2)
				return ""
			}
			if m[1] == "hri" {
				return gs1.Readable(e)
			}
			data, e2 := gs1.Data(e)
			if e2 != nil {
				fail(e2)
				return ""
			}
			codes = append(codes, data)
			return gs1.ZPL(data)
		case "sscc":
			return l.SSCC
		case "serial":
			return l.Serial
		case "gtin":
			return r.Copy.GTIN
		case "product":
			return r.Copy.Code
		case "description":
			return r.Copy.Description
		case "lot":
			return r.Lot
		case "order":
			return r.Order
		case "customer":
			return r.Customer
		case "produced":
			return day(r.Produced)
		case "expires":
			return day(r.Expires)
		case "pack_qty":
			return fmt.Sprint(r.Copy.PackQty)
		case "net_kg":
			return fmt.Sprintf("%.3f", r.Copy.NetKg)
		case "seq":
			return fmt.Sprint(l.Seq)
		case "run":
			return r.Number
		}
		fail(fmt.Errorf("the placeholder %s is not known", found))
		return ""
	})
	return body, codes, err
}

// example is a run with data for every field, to try a template on.
func example(format string) (Run, Label) {
	now := time.Now()
	sscc, _ := gs1.SSCC("0", "0000000", 1)
	return Run{
			Number: "R00001", Customer: "Example customer", Order: "PO-4711", Lot: "L24A07", Produced: now, Expires: now.AddDate(1, 0, 0),
			Copy:       Product{Code: "P-100", Description: "Example product 12 x 500 g", GTIN: "00000000000000", PackQty: 12, NetKg: 6},
			DateFormat: format,
		},
		Label{Seq: 1, SSCC: sscc, Serial: "S000001"}
}

// checkTemplate tries a template with example data.
func checkTemplate(t Template, format string) error {
	if err := zpl.Check(t.Body); err != nil {
		return err
	}
	r, l := example(format)
	body, codes, err := fill(t, r, l)
	if err != nil {
		return err
	}
	if len(codes) == 0 {
		return fmt.Errorf("the template has no barcode; add one with ^BC and {gs1:...}")
	}
	if _, err := zpl.Render(body, t.Dots(t.WidthMM), t.Dots(t.HeightMM)); err != nil {
		return err
	}
	return nil
}

// Picture is a drawn label with the measures that decide if it can be read.
type Picture struct {
	zpl.Label
	Codes    []string // readable form
	Warnings []string
	ZPL      string
}

// picture draws a label and compares its bars with the limits of the site.
func picture(t Template, r Run, l Label, set Settings) (Picture, error) {
	body, codes, err := l.Body, l.Codes, error(nil)
	if body == "" {
		body, codes, err = fill(t, r, l)
	}
	if err != nil {
		return Picture{}, err
	}
	drawn, err := zpl.Render(body, t.Dots(t.WidthMM), t.Dots(t.HeightMM))
	if err != nil {
		return Picture{}, err
	}
	p := Picture{Label: drawn, ZPL: body}
	for _, c := range codes {
		e, err := gs1.Parse(c)
		if err != nil {
			return Picture{}, err
		}
		p.Codes = append(p.Codes, gs1.Readable(e))
	}
	mm := 25.4 / float64(t.DPI)
	for _, s := range drawn.Shapes {
		if s.Kind != zpl.Barcode {
			continue
		}
		if w := float64(s.Module) * mm; w+1e-9 < set.MinModule {
			p.Warnings = append(p.Warnings, fmt.Sprintf("The narrowest bar is %.3f mm; the site limit is %.3f mm.", w, set.MinModule))
		}
		if h := s.H * mm; h+1e-9 < set.MinBar {
			p.Warnings = append(p.Warnings, fmt.Sprintf("The bars are %.1f mm high; the site limit is %.1f mm.", h, set.MinBar))
		}
		// GS1-128 needs a quiet zone of 10 modules on both sides.
		quiet := float64(10 * s.Module)
		if s.X < quiet || s.X+s.W+quiet > float64(drawn.Width) {
			p.Warnings = append(p.Warnings, "A barcode has less than 10 modules of empty space at the edge of the label.")
		}
	}
	if drawn.Width != t.Dots(t.WidthMM) || drawn.Height != t.Dots(t.HeightMM) {
		p.Warnings = append(p.Warnings, fmt.Sprintf("^PW and ^LL give %d x %d dots; the label size is %d x %d dots.", drawn.Width, drawn.Height, t.Dots(t.WidthMM), t.Dots(t.HeightMM)))
	}
	return p, nil
}
