package domain

import (
	"sort"
	"strings"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/audit"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/fault"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/store"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/zpl"
)

// Count sums up the labels of a run.
type Count struct {
	All      int // every number used, samples included
	Good     int // read back, or applied on a station without a reader
	Waiting  int // between printer and reader
	Rejected int // unreadable or wrong, unit not settled
	Missing  int
	Failed   int
	Void     int
	Samples  int
	Open     int // labels somebody still has to account for
}

// Taken is how much of the quantity is used: good units and units that still
// carry a label to be settled.
func (c Count) Taken() int { return c.Good + c.Waiting + c.Rejected }

func (s *Service) count(tx *store.Tx, r Run) Count {
	var c Count
	for _, l := range s.labels.List(tx, func(l Label) bool { return l.RunID == r.ID }) {
		c.add(l)
	}
	return c
}

func (c *Count) add(l Label) {
	c.All++
	if l.Sample {
		c.Samples++
		return
	}
	if l.Open() {
		c.Open++
	}
	switch l.Status {
	case Verified, Applied:
		c.Good++
	case Printed, Sending:
		c.Waiting++
	case NoRead, Mismatch:
		c.Rejected++
	case Missing:
		c.Missing++
	case Failed:
		c.Failed++
	case Void:
		c.Void++
	}
}

// RunRow is a run in a list.
type RunRow struct {
	Run
	Station Station
	Product Product
	Count   Count
}

// Percent is good labels / ordered quantity * 100.
func (r RunRow) Percent() float64 {
	if r.Quantity < 1 {
		return 0
	}
	return float64(r.Count.Good) / float64(r.Quantity) * 100
}

func (s *Service) runRow(tx *store.Tx, r Run) RunRow {
	row := RunRow{Run: r, Count: s.count(tx, r)}
	row.Station, _ = s.stations.Get(tx, r.StationID) // stations and products are never deleted
	row.Product, _ = s.products.Get(tx, r.ProductID)
	return row
}

// Runs lists runs, newest first.
func (s *Service) Runs(search, status string, station int64) ([]RunRow, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []RunRow
	err := s.db.View(func(tx *store.Tx) error {
		counts := map[int64]*Count{}
		for _, l := range s.labels.List(tx, nil) {
			if counts[l.RunID] == nil {
				counts[l.RunID] = &Count{}
			}
			counts[l.RunID].add(l)
		}
		for _, r := range s.runs.List(tx, func(r Run) bool {
			return (status == "" || r.Status == status) && (station == 0 || r.StationID == station)
		}) {
			row := RunRow{Run: r}
			row.Station, _ = s.stations.Get(tx, r.StationID)
			row.Product, _ = s.products.Get(tx, r.ProductID)
			if c := counts[r.ID]; c != nil {
				row.Count = *c
			}
			if strings.Contains(strings.ToLower(strings.Join([]string{r.Number, r.Lot, r.Order, r.Customer, row.Product.Label()}, " ")), search) {
				out = append(out, row)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, err
}

// RunView is everything on a run page.
type RunView struct {
	RunRow
	Template Template
	Rule     string
	Choice   RuleRow // the rule that would apply now, for a planned run
	HasRule  bool
	Open     []Label
	Stops    []StopRow
	History  []audit.Entry
}

// Run loads one run.
func (s *Service) Run(id int64) (RunView, error) {
	var v RunView
	err := s.db.View(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		v.RunRow = s.runRow(tx, r)
		if r.TemplateID != 0 {
			if v.Template, err = s.templates.Get(tx, r.TemplateID); err != nil {
				return err
			}
		}
		if rule, err := s.rules.Get(tx, r.RuleID); err == nil {
			v.Rule = s.ruleRow(tx, rule).Text()
		}
		v.Choice, v.HasRule = s.choose(tx, r.ProductID, r.Customer)
		v.Open = s.labels.List(tx, func(l Label) bool { return l.RunID == id && l.Open() && !l.Sample })
		v.Stops = s.stopRows(tx, func(x Stop) bool { return x.RunID == id })
		v.History = s.log.For(tx, "run", id)
		return nil
	})
	return v, err
}

// LabelRow is a label in a list.
type LabelRow struct {
	Label
	Run     Run
	Station Station
}

// LabelFilter narrows the label list.
type LabelFilter struct {
	Search string
	Status string
	RunID  int64
}

// Labels lists labels, newest first. The search accepts numbers, unit
// numbers, lots and a complete scan.
func (s *Service) Labels(f LabelFilter) ([]LabelRow, error) {
	search := strings.ToLower(strings.TrimSpace(f.Search))
	data, scanErr := normal(f.Search)
	var out []LabelRow
	err := s.db.View(func(tx *store.Tx) error {
		runs := map[int64]Run{}
		for _, r := range s.runs.List(tx, nil) {
			runs[r.ID] = r
		}
		stations := map[int64]Station{}
		for _, x := range s.stations.List(tx, nil) {
			stations[x.ID] = x
		}
		for _, l := range s.labels.List(tx, func(l Label) bool {
			return (f.Status == "" || l.Status == f.Status) && (f.RunID == 0 || l.RunID == f.RunID)
		}) {
			r := runs[l.RunID]
			found := strings.Contains(strings.ToLower(strings.Join([]string{l.SSCC, l.Serial, l.UnitRef, r.Number, r.Lot}, " ")), search)
			if found || scanErr == nil && holds(l.Codes, data) {
				out = append(out, LabelRow{l, r, stations[l.StationID]})
			}
		}
		return nil
	})
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, err
}

// LabelView is everything on a label page.
type LabelView struct {
	LabelRow
	Picture  Picture
	Template Template
	Replaces Label
	Replaced Label
	History  []audit.Entry
}

// Label loads one label and draws it as it was printed.
func (s *Service) Label(id int64) (LabelView, error) {
	var v LabelView
	err := s.db.View(func(tx *store.Tx) error {
		l, err := s.labels.Get(tx, id)
		if err != nil {
			return err
		}
		v.Label = l
		if v.Run, err = s.runs.Get(tx, l.RunID); err != nil {
			return err
		}
		if v.Station, err = s.stations.Get(tx, l.StationID); err != nil {
			return err
		}
		if v.Template, err = s.templates.Get(tx, v.Run.TemplateID); err != nil {
			return err
		}
		if v.Picture, err = picture(v.Template, v.Run, l, s.config(tx)); err != nil {
			return err
		}
		if l.ReplacesID != 0 {
			v.Replaces, _ = s.labels.Get(tx, l.ReplacesID)
		}
		if l.ReplacedBy != 0 {
			v.Replaced, _ = s.labels.Get(tx, l.ReplacedBy)
		}
		v.History = s.log.For(tx, "label", id)
		return nil
	})
	return v, err
}

// StopRow is a stop with its station and run.
type StopRow struct {
	Stop
	Station Station
	Run     Run
}

func (s *Service) stopRows(tx *store.Tx, keep func(Stop) bool) []StopRow {
	list := s.stops.List(tx, keep)
	out := make([]StopRow, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		row := StopRow{Stop: list[i]}
		row.Station, _ = s.stations.Get(tx, list[i].StationID)
		row.Run, _ = s.runs.Get(tx, list[i].RunID)
		out = append(out, row)
	}
	return out
}

// Board is a station with what happens on it now.
type Board struct {
	Station Station
	Loaded  bool
	Run     RunRow
	Stop    Stop
	Last    []Label // newest first
	Sample  Label   // latest first label during setup
	Picture *Picture
	Planned []RunRow
	Oldest  time.Time // when the oldest waiting label was printed
}

// Kind is the badge colour of the state.
func (b Board) Kind() string {
	switch {
	case b.Station.StopID != 0:
		return "bad"
	case !b.Loaded:
		return "muted"
	case b.Run.Status == Setup:
		return "warn"
	}
	return "good"
}

// State is the state in words.
func (b Board) State() string {
	switch {
	case b.Station.StopID != 0:
		return "Stopped"
	case !b.Loaded:
		return "No run"
	case b.Run.Status == Setup:
		return "Setup"
	case b.Run.Count.Taken() >= b.Run.Quantity:
		return "Quantity reached"
	}
	return "Running"
}

// Board loads one station.
func (s *Service) Board(id int64) (Board, error) {
	var b Board
	err := s.db.View(func(tx *store.Tx) error {
		st, err := s.stations.Get(tx, id)
		if err != nil {
			return err
		}
		b, err = s.board(tx, st, true)
		return err
	})
	return b, err
}

func (s *Service) board(tx *store.Tx, st Station, full bool) (Board, error) {
	b := Board{Station: st}
	if st.StopID != 0 {
		var err error
		if b.Stop, err = s.stops.Get(tx, st.StopID); err != nil {
			return b, err
		}
	}
	if st.RunID == 0 {
		if full {
			for _, r := range s.runs.List(tx, func(r Run) bool { return r.StationID == st.ID && r.Status == Planned }) {
				b.Planned = append(b.Planned, s.runRow(tx, r))
			}
		}
		return b, nil
	}
	r, err := s.runs.Get(tx, st.RunID)
	if err != nil {
		return b, err
	}
	b.Loaded, b.Run = true, s.runRow(tx, r)
	list := s.labels.List(tx, func(l Label) bool { return l.RunID == r.ID })
	for i := len(list) - 1; i >= 0; i-- {
		l := list[i]
		if len(b.Last) < 10 {
			b.Last = append(b.Last, l)
		}
		if l.Sample && l.Status == Printed && b.Sample.ID == 0 {
			b.Sample = l
		}
		if waits(l) {
			b.Oldest = l.PrintedAt
		}
	}
	if full && b.Sample.ID != 0 {
		t, err := s.templates.Get(tx, r.TemplateID)
		if err != nil {
			return b, err
		}
		p, err := picture(t, r, b.Sample, s.config(tx))
		if err != nil {
			return b, err
		}
		b.Picture = &p
	}
	return b, nil
}

// Dashboard is the overview of all stations.
type Dashboard struct {
	Boards   []Board
	Today    Figures
	Open     int // labels to account for
	Drafts   int
	Products int
	Rules    int
}

// Dashboard loads the overview.
func (s *Service) Dashboard() (Dashboard, error) {
	var d Dashboard
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	err := s.db.View(func(tx *store.Tx) error {
		for _, st := range s.stations.List(tx, func(x Station) bool { return x.Active }) {
			b, err := s.board(tx, st, false)
			if err != nil {
				return err
			}
			d.Boards = append(d.Boards, b)
			d.Open += b.Run.Count.Rejected + b.Run.Count.Missing + b.Run.Count.Failed
		}
		for _, l := range s.labels.List(tx, func(l Label) bool { return !l.CreatedAt.Before(midnight) }) {
			d.Today.add(l)
		}
		d.Drafts = s.templates.Count(tx, func(t Template) bool { return t.Status == Draft })
		d.Products, d.Rules = s.products.Count(tx, nil), s.rules.Count(tx, nil)
		return nil
	})
	sort.SliceStable(d.Boards, func(i, j int) bool { return d.Boards[i].Station.Code < d.Boards[j].Station.Code })
	return d, err
}

// Figures are the results of a set of labels.
type Figures struct {
	Printed  int // labels made, samples included
	Units    int // labels for units
	Good     int
	First    int // good at the fixed reader at once, no hand and no replacement
	NoRead   int // refused by the reader as unreadable, whatever happened later
	Wrong    int
	Missing  int
	Void     int // for units and not used, replacements included
	Samples  int
	Reader   int // labels the fixed reader judged
	Replaced int
}

func (f *Figures) add(l Label) {
	if l.Status == Void && l.PrintedAt.IsZero() {
		return // never reached the printer
	}
	f.Printed++
	if l.Sample {
		f.Samples++
		return
	}
	f.Units++
	if l.good() {
		f.Good++
	}
	if l.Status == Void {
		f.Void++
	}
	if l.ReplacesID != 0 {
		f.Replaced++
	}
	switch l.Judged {
	case Verified:
		f.First++
	case NoRead:
		f.NoRead++
	case Mismatch:
		f.Wrong++
	case Missing:
		f.Missing++
	}
	if l.Judged != "" && l.Judged != Missing {
		f.Reader++
	}
}

// ReadRate is labels accepted by the fixed reader / labels it judged * 100.
func (f Figures) ReadRate() float64 {
	if f.Reader == 0 {
		return 0
	}
	return float64(f.First) / float64(f.Reader) * 100
}

// Waste is labels that ended on no unit / labels printed * 100.
func (f Figures) Waste() float64 {
	if f.Printed == 0 {
		return 0
	}
	return float64(f.Void+f.Samples) / float64(f.Printed) * 100
}

// FigureRow is one line of the report.
type FigureRow struct {
	Name string
	Figures
	Stops int
	Down  time.Duration
}

// StopSum is one stop kind.
type StopSum struct {
	Kind string
	N    int
	Down time.Duration
}

// Report covers a period.
type Report struct {
	Total    FigureRow
	Stations []FigureRow
	Products []FigureRow
	Kinds    []StopSum
	Stops    []StopRow
}

// Report counts labels by the time they were made and stops by their start.
func (s *Service) Report(from, to time.Time) (Report, error) {
	r := Report{Total: FigureRow{Name: "Total"}}
	if !to.After(from) {
		return r, fault.Invalid("to", "The end is before the start.")
	}
	in := func(t time.Time) bool { return !t.Before(from) && t.Before(to) }
	err := s.db.View(func(tx *store.Tx) error {
		stations, products, runs := map[int64]*FigureRow{}, map[int64]*FigureRow{}, map[int64]Run{}
		station := func(id int64) *FigureRow {
			if stations[id] == nil {
				st, _ := s.stations.Get(tx, id)
				stations[id] = &FigureRow{Name: st.Label()}
			}
			return stations[id]
		}
		for _, x := range s.runs.List(tx, nil) {
			runs[x.ID] = x
		}
		for _, l := range s.labels.List(tx, func(l Label) bool { return in(l.CreatedAt) }) {
			r.Total.add(l)
			station(l.StationID).add(l)
			run := runs[l.RunID]
			if products[run.ProductID] == nil {
				products[run.ProductID] = &FigureRow{Name: run.Copy.Label()}
			}
			products[run.ProductID].add(l)
		}
		r.Stops = s.stopRows(tx, func(x Stop) bool { return in(x.CreatedAt) })
		kinds := map[string]*StopSum{}
		for _, x := range r.Stops {
			for _, row := range []*FigureRow{&r.Total, station(x.StationID)} {
				row.Stops++
				row.Down += x.Length()
			}
			if kinds[x.Kind] == nil {
				kinds[x.Kind] = &StopSum{Kind: x.Kind}
			}
			kinds[x.Kind].N++
			kinds[x.Kind].Down += x.Length()
		}
		for _, x := range stations {
			r.Stations = append(r.Stations, *x)
		}
		for _, x := range products {
			r.Products = append(r.Products, *x)
		}
		for _, x := range kinds {
			r.Kinds = append(r.Kinds, *x)
		}
		return nil
	})
	sort.Slice(r.Stations, func(i, j int) bool { return r.Stations[i].Name < r.Stations[j].Name })
	sort.Slice(r.Products, func(i, j int) bool { return r.Products[i].Name < r.Products[j].Name })
	sort.Slice(r.Kinds, func(i, j int) bool {
		if r.Kinds[i].Down != r.Kinds[j].Down {
			return r.Kinds[i].Down > r.Kinds[j].Down
		}
		return r.Kinds[i].Kind < r.Kinds[j].Kind
	})
	return r, err
}

// Received is a label on the practice printer.
type Received struct {
	At    time.Time
	Label zpl.Label
}

// PracticeLabels draws what the practice printer received.
func (s *Service) PracticeLabels() (labels []Received, count int) {
	p := s.Practice()
	if p == nil {
		return nil, 0
	}
	_, list, n := p.Snapshot()
	for _, x := range list {
		if l, err := zpl.Render(x.Body, 812, 1218); err == nil {
			labels = append(labels, Received{x.At, l})
		}
	}
	return labels, n
}
