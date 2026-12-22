// Package domain decides which label belongs on which unit, prints it once and
// follows it until it was read back.
package domain

import (
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/store"
)

// How labels leave the controller.
const (
	ModeTCP = "tcp" // sent to a network printer
	ModeAPI = "api" // returned to the caller, which sends it to the printer
)

// Settings holds the numbering and the limits of the site. There is one record.
type Settings struct {
	store.Meta
	Extension    string  `json:"extension"`     // first digit of an SSCC
	Prefix       string  `json:"prefix"`        // GS1 company prefix
	NextSSCC     int64   `json:"next_sscc"`     // next serial reference
	DateFormat   string  `json:"date_format"`   // Go layout for readable dates
	MinModule    float64 `json:"min_module"`    // mm, warning only
	MinBar       float64 `json:"min_bar"`       // mm, warning only
	PracticePort int     `json:"practice_port"` // 0 is off
	FourEyes     bool    `json:"four_eyes"`     // the author may not approve a template
}

// DateFormats are the readable dates that a label can show.
var DateFormats = []string{"02.01.2006", "02/01/2006", "01/02/2006", "2006-01-02", "02 JAN 2006"}

// Station is one print and apply machine with its printer and reader.
type Station struct {
	store.Meta
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Area        string    `json:"area"`
	Mode        string    `json:"mode"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	DPI         int       `json:"dpi"`
	TimeoutMS   int       `json:"timeout_ms"`
	CheckStatus bool      `json:"check_status"` // ask ~HS before each label
	Verify      bool      `json:"verify"`       // a fixed reader checks every label
	MaxNoRead   int       `json:"max_no_read"`  // unreadable labels in a row that stop the station
	MinGrade    string    `json:"min_grade"`    // lowest print quality grade accepted, "" is any
	MaxWaiting  int       `json:"max_waiting"`  // labels allowed between printer and reader
	Active      bool      `json:"active"`
	RunID       int64     `json:"run_id"` // run loaded now
	NoReads     int       `json:"no_reads"`
	StopID      int64     `json:"stop_id"` // open stop, 0 when free to print
	ContactAt   time.Time `json:"contact_at"`
	Problem     string    `json:"problem"` // result of the last contact, "" is good
}

// Label is the code and name together.
func (s Station) Label() string { return strings.TrimSpace(s.Code + " " + s.Name) }

// Address is the network address of the printer.
func (s Station) Address() string { return fmt.Sprintf("%s:%d", s.Host, s.Port) }

func (s Station) timeout() time.Duration { return time.Duration(s.TimeoutMS) * time.Millisecond }

// Product is what is packed and labelled.
type Product struct {
	store.Meta
	Code         string  `json:"code"`
	Description  string  `json:"description"`
	GTIN         string  `json:"gtin"` // 14 digits, of the labelled unit
	PackQty      int     `json:"pack_qty"`
	NetKg        float64 `json:"net_kg"`
	ShelfDays    int     `json:"shelf_days"` // 0 means no expiry
	SerialPrefix string  `json:"serial_prefix"`
	NextSerial   int64   `json:"next_serial"`
	Active       bool    `json:"active"`
}

// Label is the code and description together.
func (p Product) Label() string { return p.Code + " " + p.Description }

// Template states.
const (
	Draft      = "draft"
	Approved   = "approved"
	Superseded = "superseded"
	Withdrawn  = "withdrawn"
)

// Template is one version of a label layout in ZPL.
type Template struct {
	store.Meta
	Name       string    `json:"name"`
	Revision   int       `json:"revision"`
	WidthMM    float64   `json:"width_mm"`
	HeightMM   float64   `json:"height_mm"`
	DPI        int       `json:"dpi"`
	Body       string    `json:"body"`
	Change     string    `json:"change"` // what is new in this version
	Status     string    `json:"status"`
	Author     string    `json:"author"`
	ApprovedBy string    `json:"approved_by"`
	ApprovedAt time.Time `json:"approved_at"`
}

// Label is the name with its version.
func (t Template) Label() string { return fmt.Sprintf("%s v%d", t.Name, t.Revision) }

// Dots converts millimetres to printer dots.
func (t Template) Dots(mm float64) int { return int(mm/25.4*float64(t.DPI) + 0.5) }

// Rule assigns a template to a product, a customer, both, or everything.
type Rule struct {
	store.Meta
	ProductID int64  `json:"product_id"` // 0 is any product
	Customer  string `json:"customer"`   // "" is any customer
	Template  string `json:"template"`   // name; the approved version is used
}

// rank orders rules: product and customer, customer, product, everything.
func (r Rule) rank() int {
	n := 0
	if r.ProductID != 0 {
		n++
	}
	if r.Customer != "" {
		n += 2
	}
	return n
}

// Run states.
//
//	planned -> setup -> running -> closed
//	planned -> cancelled, setup -> planned (unloaded)
const (
	Planned   = "planned"
	Setup     = "setup"
	Running   = "running"
	Closed    = "closed"
	Cancelled = "cancelled"
)

// Run is a quantity of one product and lot for one station. Product data is
// copied when the run is loaded, so that a label can be drawn again later
// exactly as it was printed.
type Run struct {
	store.Meta
	Number     string    `json:"number"`
	StationID  int64     `json:"station_id"`
	ProductID  int64     `json:"product_id"`
	Customer   string    `json:"customer"`
	Order      string    `json:"order"`
	Lot        string    `json:"lot"`
	Produced   time.Time `json:"produced"`
	Expires    time.Time `json:"expires"` // zero without shelf life
	Quantity   int       `json:"quantity"`
	Status     string    `json:"status"`
	TemplateID int64     `json:"template_id"`
	RuleID     int64     `json:"rule_id"`
	Copy       Product   `json:"copy"`
	DateFormat string    `json:"date_format"`
	LoadedAt   time.Time `json:"loaded_at"`
	StartedAt  time.Time `json:"started_at"`
	CheckedBy  string    `json:"checked_by"` // who released the first label
	ClosedAt   time.Time `json:"closed_at"`
	Note       string    `json:"note"`
}

// Label states.
//
//	sending -> printed -> verified
//	                   -> noread | mismatch | missing -> verified (by hand) | void
//	sending -> failed -> void
//	sample labels: sending -> printed -> void
//	stations without a reader: sending -> applied
const (
	Sending  = "sending"
	Failed   = "failed"
	Printed  = "printed"
	Applied  = "applied"
	Verified = "verified"
	NoRead   = "noread"
	Mismatch = "mismatch"
	Missing  = "missing"
	Void     = "void"
)

// Label is one printed label. Its numbers are never given to another label.
type Label struct {
	store.Meta
	RunID      int64     `json:"run_id"`
	StationID  int64     `json:"station_id"`
	Seq        int       `json:"seq"` // position in the run, samples included
	Sample     bool      `json:"sample"`
	SSCC       string    `json:"sscc"`
	Serial     string    `json:"serial"`
	UnitRef    string    `json:"unit_ref"` // number the line gave to the unit
	Codes      []string  `json:"codes"`    // data of every barcode
	Status     string    `json:"status"`
	By         string    `json:"by"`
	PrintedAt  time.Time `json:"printed_at"`
	Scan       string    `json:"scan"`
	ScanAt     time.Time `json:"scan_at"`
	Grade      string    `json:"grade"`  // as reported by a verifier
	Judged     string    `json:"judged"` // first result of the fixed reader, never changed later
	ByHand     bool      `json:"by_hand"`
	Problem    string    `json:"problem"`
	Body       string    `json:"body,omitempty"` // ZPL of a first label; its run may be loaded again with other data
	ReplacesID int64     `json:"replaces_id"`
	ReplacedBy int64     `json:"replaced_by"`
}

// Name identifies the label for people: its SSCC, serial number or position.
func (l Label) Name() string {
	switch {
	case l.SSCC != "":
		return l.SSCC
	case l.Serial != "":
		return l.Serial
	}
	return fmt.Sprintf("label %d", l.Seq)
}

// Open reports whether somebody still has to say what happened to the label.
func (l Label) Open() bool {
	switch l.Status {
	case Printed, NoRead, Mismatch, Missing, Failed, Sending:
		return true
	}
	return false
}

// good reports whether the label counts towards the ordered quantity.
func (l Label) good() bool {
	return !l.Sample && (l.Status == Verified || l.Status == Applied)
}

// Stop kinds.
const (
	StopPrinter   = "Printer"
	StopNoRead    = "Unreadable labels"
	StopWrong     = "Wrong label"
	StopDuplicate = "Duplicate label"
	StopReader    = "Reader silent"
	StopManual    = "Stopped by hand"
)

// StopKinds lists the kinds for filters.
var StopKinds = []string{StopPrinter, StopNoRead, StopWrong, StopDuplicate, StopReader, StopManual}

// Stop is a time in which a station refuses to print.
type Stop struct {
	store.Meta
	StationID int64     `json:"station_id"`
	RunID     int64     `json:"run_id"`
	Kind      string    `json:"kind"`
	Detail    string    `json:"detail"`
	EndedAt   time.Time `json:"ended_at"`
	EndedBy   string    `json:"ended_by"`
	Action    string    `json:"action"` // what was done about it
}

// Open reports whether the station still stands.
func (s Stop) Open() bool { return s.EndedAt.IsZero() }

// Length is the duration of the stop, until now while it is open.
func (s Stop) Length() time.Duration {
	if s.Open() {
		return time.Since(s.CreatedAt)
	}
	return s.EndedAt.Sub(s.CreatedAt)
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
