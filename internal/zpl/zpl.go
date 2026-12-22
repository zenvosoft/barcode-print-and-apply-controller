// Package zpl reads the part of the ZPL II label language that this
// application uses and turns it into shapes for a preview on the screen. The
// printer remains the judge: fonts and commands outside the list differ.
package zpl

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/gs1"
)

// Shape kinds.
const (
	Rect    = "rect"
	Text    = "text"
	Barcode = "barcode"
	Other   = "other" // a symbol the preview shows as an empty frame
)

// Shape is one thing on the label. All measures are printer dots.
type Shape struct {
	Kind   string
	X, Y   float64
	W, H   float64
	Text   string
	Path   string // bars, drawn as an SVG path
	Module int    // width of the narrowest bar
	White  bool
	Stroke float64 // frame thickness; 0 is filled
}

// Baseline is where SVG text of this height starts.
func (s Shape) Baseline() float64 { return s.Y + s.H*0.8 }

// FontSize matches the height of the capital letters of printer font 0.
func (s Shape) FontSize() float64 { return s.H }

// Middle is the centre, for the caption of a frame.
func (s Shape) Middle() float64 { return s.X + s.W/2 }

// Label is a rendered label.
type Label struct {
	Width, Height int
	Shapes        []Shape
	Notes         []string // what the preview does not show exactly
}

type command struct{ name, args string }

// split cuts ZPL into commands. Line ends between commands have no meaning.
func split(body string) ([]command, error) {
	body = strings.NewReplacer("\r", "", "\n", "").Replace(body)
	parts := strings.Split(body, "^")
	if strings.TrimSpace(parts[0]) != "" {
		return nil, fmt.Errorf("a label must start with ^XA")
	}
	var out []command
	for _, p := range parts[1:] {
		if len(p) < 2 {
			return nil, fmt.Errorf("^%s is not a command", p)
		}
		out = append(out, command{strings.ToUpper(p[:2]), p[2:]})
	}
	return out, nil
}

// storing lists commands that change the printer itself or its memory. A
// label template has no reason to use them.
var storing = map[string]string{
	"DF": "stores a format in the printer", "XF": "calls a format stored in the printer", "ID": "deletes files in the printer",
	"JU": "changes the saved settings of the printer", "KD": "changes the printer clock", "KN": "changes the printer name",
	"NS": "changes the network settings", "ND": "changes the network settings", "NI": "changes the network settings",
	"PQ": "sets a quantity; the controller prints one label for each unit", "SC": "changes the serial port settings",
	"KP": "changes the printer password", "HH": "sends the configuration instead of a label", "JZ": "changes reprinting after an error",
	"CC": "changes the command character", "CT": "changes the control character", "CD": "changes the delimiter character",
}

// Check tests the frame of a template and refuses commands that would affect
// more than the label itself.
func Check(body string) error {
	if strings.Contains(body, "~") {
		return fmt.Errorf("commands that start with ~ control the printer and are not allowed in a template")
	}
	commands, err := split(body)
	if err != nil {
		return err
	}
	if len(commands) < 3 || commands[0].name != "XA" || commands[len(commands)-1].name != "XZ" {
		return fmt.Errorf("a template must start with ^XA and end with ^XZ")
	}
	open := false
	for i, c := range commands {
		if i > 0 && c.name == "XA" || i < len(commands)-1 && c.name == "XZ" {
			return fmt.Errorf("a template must hold exactly one label")
		}
		if why, bad := storing[c.name]; bad {
			return fmt.Errorf("^%s %s and is not allowed in a template", c.name, why)
		}
		switch c.name {
		case "FD":
			if open {
				return fmt.Errorf("the field %q starts before the field before it is closed with ^FS", c.args)
			}
			open = true
		case "FS":
			open = false
		}
	}
	if open {
		return fmt.Errorf("the last field is not closed with ^FS")
	}
	return nil
}

func number(args string, index, fallback int) int {
	parts := strings.Split(args, ",")
	if index < len(parts) {
		if n, err := strconv.Atoi(strings.TrimSpace(parts[index])); err == nil {
			return n
		}
	}
	return fallback
}

func word(args string, index int, fallback string) string {
	parts := strings.Split(args, ",")
	if index < len(parts) && strings.TrimSpace(parts[index]) != "" {
		return strings.ToUpper(strings.TrimSpace(parts[index]))
	}
	return fallback
}

// Render draws a label. width and height are used until ^PW and ^LL say
// something else.
func Render(body string, width, height int) (Label, error) {
	l := Label{Width: width, Height: height}
	commands, err := split(body)
	if err != nil {
		return l, err
	}
	notes := map[string]bool{}
	var (
		homeX, homeY     int
		x, y             int
		baseline         bool
		fontH, fontW     = 9, 0
		nextH, nextW     = 0, 0
		module, barH     = 2, 10
		symbol, readable = "", false
		symbolH          int
		blockW           int
		align            = "L"
		reverse          bool
	)
	reset := func() {
		symbol, nextH, nextW, symbolH, blockW, align, reverse, baseline = "", 0, 0, 0, 0, "L", false, false
	}
	place := func(s Shape) {
		if s.X < 0 || s.Y < 0 || s.X+s.W > float64(l.Width) || s.Y+s.H > float64(l.Height) {
			notes[fmt.Sprintf("Something at %d,%d reaches beyond the edge of the label.", int(s.X), int(s.Y))] = true
		}
		l.Shapes = append(l.Shapes, s)
	}
	for _, c := range commands {
		switch c.name {
		case "XA", "XZ", "CI", "FX", "PR", "MD", "MM", "MN", "MT", "PO", "LS", "LT", "FH":
			if c.name == "PO" && word(c.args, 0, "N") == "I" {
				notes["The printer turns the whole label (^POI); the preview shows it upright."] = true
			}
		case "PW":
			l.Width = number(c.args, 0, l.Width)
		case "LL":
			l.Height = number(c.args, 0, l.Height)
		case "LH":
			homeX, homeY = number(c.args, 0, 0), number(c.args, 1, 0)
		case "FO", "FT":
			x, y = homeX+number(c.args, 0, 0), homeY+number(c.args, 1, 0)
			baseline = c.name == "FT"
		case "FS":
			reset()
		case "FR":
			reverse = true
		case "CF":
			fontH, fontW = number(c.args, 1, fontH), number(c.args, 2, 0)
		case "FB":
			blockW, align = number(c.args, 0, 0), word(c.args, 3, "L")
			if number(c.args, 1, 1) > 1 {
				notes["Text blocks (^FB) wrap in the printer; the preview shows one line."] = true
			}
		case "BY":
			module, barH = number(c.args, 0, module), number(c.args, 2, barH)
		case "GB":
			w, h, t := number(c.args, 0, 1), number(c.args, 1, 1), number(c.args, 2, 1)
			s := Shape{Kind: Rect, X: float64(x), Y: float64(y), W: float64(max(w, t)), H: float64(max(h, t)), White: word(c.args, 3, "B") == "W"}
			if 2*t < w && 2*t < h {
				s.Stroke = float64(t)
			}
			place(s)
		case "BC":
			symbol, symbolH, readable = "BC", number(c.args, 1, barH), word(c.args, 2, "Y") == "Y"
			if word(c.args, 0, "N") != "N" {
				notes["The preview shows turned barcodes and text upright."] = true
			}
			if mode := word(c.args, 5, "N"); mode != "N" {
				notes["Barcode mode "+mode+" of ^BC may encode other bars than the preview shows. Use mode N."] = true
			}
		case "BX", "BQ", "B7", "BE", "B3", "BU", "B0", "BO":
			symbol, symbolH = c.name, 0
			if c.name == "BX" {
				symbolH = number(c.args, 1, 5) * 22
			} else if c.name == "BQ" {
				symbolH = number(c.args, 2, 4) * 25
			}
		case "FD":
			data := c.args
			switch {
			case symbol == "BC":
				widths, err := gs1.Bars(data)
				if err != nil {
					return l, err
				}
				total := 0
				for _, w := range widths {
					total += w * module
				}
				top := y
				if baseline {
					top = y - symbolH
				}
				var path strings.Builder
				at := x
				for i, w := range widths {
					if i%2 == 0 {
						fmt.Fprintf(&path, "M%d %dh%dv%dh-%dz", at, top, w*module, symbolH, w*module)
					}
					at += w * module
				}
				place(Shape{Kind: Barcode, X: float64(x), Y: float64(top), W: float64(total), H: float64(symbolH), Path: path.String(), Module: module})
				if readable {
					notes["The line of text that ^BC prints below the bars is not shown."] = true
				}
			case symbol != "":
				size := max(symbolH, 60)
				notes["Only Code 128 (^BC) is drawn. Other symbols appear as a frame."] = true
				place(Shape{Kind: Other, X: float64(x), Y: float64(y), W: float64(size), H: float64(size), Text: "^" + symbol})
			default:
				h, w := nextH, nextW
				if h == 0 {
					h, w = fontH, fontW
				}
				if w == 0 {
					w = h
				}
				top := y
				if baseline {
					top = y - h*4/5
				}
				// Font 0 is proportional; half the character width is close to
				// the average for capitals and digits.
				width := float64(len([]rune(data))*w) * 0.52
				left := float64(x)
				if blockW > 0 {
					switch align {
					case "C":
						left += (float64(blockW) - width) / 2
					case "R":
						left += float64(blockW) - width
					}
				}
				if data != "" {
					place(Shape{Kind: Text, X: left, Y: float64(top), W: width, H: float64(h), Text: data, White: reverse})
				}
			}
		default:
			if c.name[0] == 'A' {
				nextH, nextW = number(c.args, 1, fontH), number(c.args, 2, 0)
				if o := strings.TrimSpace(strings.Split(c.args, ",")[0]); o != "" && o != "N" && o != "n" {
					notes["The preview shows turned barcodes and text upright."] = true
				}
				continue
			}
			notes["The command ^"+c.name+" is sent to the printer but not shown here."] = true
		}
	}
	for n := range notes {
		l.Notes = append(l.Notes, n)
	}
	sort.Strings(l.Notes)
	return l, nil
}
