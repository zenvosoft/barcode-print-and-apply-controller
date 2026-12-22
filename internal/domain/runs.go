package domain

import (
	"context"
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/gs1"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/fault"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/store"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/printer"
)

// Actor is the person or machine doing something.
type Actor struct {
	Name string
	Lead bool // labelling lead or administrator
}

// Start opens the practice printer and settles labels that were being sent
// when the program ended.
func (s *Service) Start(ctx context.Context) error {
	set, err := s.Settings()
	if err != nil {
		return err
	}
	// A taken port must not keep the real stations from working.
	_ = s.startPractice(set.PracticePort)
	go func() {
		<-ctx.Done()
		_ = s.startPractice(0)
	}()
	return s.db.Update(func(tx *store.Tx) error {
		for _, l := range s.labels.List(tx, func(l Label) bool { return l.Status == Sending }) {
			l.Status, l.Problem = Failed, "The program ended while this label was sent. Check whether it was printed."
			if err := s.labels.Update(tx, &l); err != nil {
				return err
			}
			if err := s.log.Add(tx, "system", "interrupted", "label", l.ID, l.Name()); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveRun plans a run or changes a planned one.
func (s *Service) SaveRun(actor string, r Run) (int64, error) {
	for _, x := range [][3]string{{"customer", "The customer", r.Customer}, {"number", "The run number", r.Number}} {
		if err := plain(x[0], x[1], x[2]); err != nil {
			return 0, err
		}
	}
	if !gs1.Text(r.Lot) || len(r.Lot) > 20 {
		return 0, fault.Invalid("lot", "The lot has at most 20 letters, digits or signs without spaces, as GS1 barcodes require.")
	}
	if !gs1.Text(r.Order) || len(r.Order) > 30 {
		return 0, fault.Invalid("order", "The order number has at most 30 letters, digits or signs without spaces, as GS1 barcodes require.")
	}
	if r.Quantity < 1 {
		return 0, fault.Invalid("quantity", "The quantity must be at least 1.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		st, err := s.stations.Get(tx, r.StationID)
		if err != nil || !st.Active {
			return fault.Invalid("station_id", "Choose a station that is in use.")
		}
		p, err := s.products.Get(tx, r.ProductID)
		if err != nil || !p.Active {
			return fault.Invalid("product_id", "Choose a product that is in use.")
		}
		if r.Expires.IsZero() && p.ShelfDays > 0 {
			r.Expires = r.Produced.AddDate(0, 0, p.ShelfDays)
		}
		if !r.Expires.IsZero() && !r.Expires.After(r.Produced) {
			return fault.Invalid("expires", "The expiry date must be after the production date.")
		}
		if r.ID != 0 {
			old, err := s.runs.Get(tx, r.ID)
			if err != nil {
				return err
			}
			if old.Status != Planned {
				return fault.Invalid("", "Run %s is %s. Only a planned run can change.", old.Number, old.Status)
			}
			r.Meta, r.Status = old.Meta, old.Status
			if r.Number == "" {
				r.Number = old.Number
			}
		}
		if r.Number == "" {
			r.Number = fmt.Sprintf("R%05d", s.runs.Count(tx, nil)+1)
		}
		if _, dup := s.runs.First(tx, func(x Run) bool { return x.ID != r.ID && same(x.Number, r.Number) }); dup {
			return fault.Invalid("number", "Run %s already exists.", r.Number)
		}
		action := "changed"
		if r.ID == 0 {
			r.Status, action = Planned, "planned"
			err = s.runs.Insert(tx, &r)
		} else {
			err = s.runs.Update(tx, &r)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "run", r.ID, fmt.Sprintf("%s: %d of %s, lot %s", r.Number, r.Quantity, p.Code, r.Lot))
	})
	return r.ID, err
}

// SetQuantity changes the quantity of a run that is already loaded.
func (s *Service) SetQuantity(actor string, id int64, quantity int) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		if r.Status != Setup && r.Status != Running {
			return fault.Invalid("", "The run is not on a station.")
		}
		if n := s.count(tx, r).Taken(); quantity < n || quantity < 1 {
			return fault.Invalid("", "The quantity cannot be below the %d labels already used.", n)
		}
		was := r.Quantity
		r.Quantity = quantity
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed quantity", "run", id, fmt.Sprintf("%d to %d", was, quantity))
	})
}

// CancelRun gives up a planned run.
func (s *Service) CancelRun(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		if r.Status != Planned {
			return fault.Invalid("", "Only a planned run can be cancelled.")
		}
		r.Status, r.ClosedAt = Cancelled, time.Now().UTC()
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "cancelled", "run", id, r.Number)
	})
}

// LoadRun puts a planned run on its station. The template is chosen by the
// rules, and one label is tried, so that missing data shows before the line
// starts.
func (s *Service) LoadRun(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		if r.Status != Planned {
			return fault.Invalid("", "Run %s is %s, not planned.", r.Number, r.Status)
		}
		st, err := s.stations.Get(tx, r.StationID)
		if err != nil {
			return err
		}
		if !st.Active {
			return fault.Invalid("", "Station %s is not in use.", st.Code)
		}
		if st.RunID != 0 {
			other, err := s.runs.Get(tx, st.RunID)
			if err != nil {
				return err
			}
			return fault.Invalid("", "Run %s is on station %s. Close or unload it first.", other.Number, st.Code)
		}
		p, err := s.products.Get(tx, r.ProductID)
		if err != nil {
			return err
		}
		rule, ok := s.choose(tx, p.ID, r.Customer)
		if !ok {
			return fault.Invalid("", "No label rule applies to product %s and customer %q. Add a rule first.", p.Code, r.Customer)
		}
		t := rule.Approved
		if t.ID == 0 {
			return fault.Invalid("", "Template %s, chosen by the rule for %s, has no approved version.", rule.Template, rule.Text())
		}
		if t.DPI != st.DPI {
			return fault.Invalid("", "Template %s is made for %d dpi; the printer of %s has %d dpi. The label would have the wrong size.", t.Label(), t.DPI, st.Code, st.DPI)
		}
		set := s.config(tx)
		r.Copy, r.TemplateID, r.RuleID, r.DateFormat = p, t.ID, rule.ID, set.DateFormat
		if p.ShelfDays > 0 && r.Expires.IsZero() {
			r.Expires = r.Produced.AddDate(0, 0, p.ShelfDays)
		}
		trial := Label{Seq: 1}
		if sscc, serial := needs(t.Body); sscc || serial {
			if sscc {
				if trial.SSCC, err = nextSSCC(set); err != nil {
					return err
				}
			}
			if serial {
				trial.Serial = serialNumber(p)
			}
		}
		if _, _, err := fill(t, r, trial); err != nil {
			return fault.Invalid("", "The label cannot be made: %v.", err)
		}
		r.Status, r.LoadedAt = Setup, time.Now().UTC()
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		st.RunID, st.NoReads = r.ID, 0
		if err := s.stations.Update(tx, &st); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "loaded", "run", id, fmt.Sprintf("%s on %s with %s, by the rule for %s", r.Number, st.Code, t.Label(), rule.Text()))
	})
}

func nextSSCC(set Settings) (string, error) {
	if set.Prefix == "" {
		return "", fault.Invalid("", "The template prints an SSCC, but the settings have no GS1 company prefix.")
	}
	code, err := gs1.SSCC(set.Extension, set.Prefix, set.NextSSCC)
	if err != nil {
		return "", fault.Invalid("", "No SSCC is left: %v.", err)
	}
	return code, nil
}

func serialNumber(p Product) string { return fmt.Sprintf("%s%06d", p.SerialPrefix, p.NextSerial) }

// UnloadRun takes a run that has not started off its station.
func (s *Service) UnloadRun(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		if r.Status != Setup {
			return fault.Invalid("", "Only a run that has not started can be unloaded. Close it instead.")
		}
		if err := s.voidSamples(tx, r.ID, "Run was unloaded"); err != nil {
			return err
		}
		if _, sending := s.labels.First(tx, func(l Label) bool { return l.RunID == id && l.Open() }); sending {
			return fault.Invalid("", "A label is being printed or was not settled.")
		}
		r.Status, r.LoadedAt = Planned, time.Time{}
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		if err := s.free(tx, r.StationID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "unloaded", "run", id, r.Number)
	})
}

func (s *Service) free(tx *store.Tx, station int64) error {
	st, err := s.stations.Get(tx, station)
	if err != nil {
		return err
	}
	if st.StopID != 0 {
		return fault.Invalid("", "The station is stopped. Restart it first, so that the reason is recorded.")
	}
	st.RunID, st.NoReads = 0, 0
	return s.stations.Update(tx, &st)
}

func (s *Service) voidSamples(tx *store.Tx, run int64, why string) error {
	for _, l := range s.labels.List(tx, func(l Label) bool { return l.RunID == run && l.Sample && (l.Status == Printed || l.Status == Failed) }) {
		l.Status, l.Problem = Void, why
		if err := s.labels.Update(tx, &l); err != nil {
			return err
		}
	}
	return nil
}

// Printout is the result of a print request.
type Printout struct {
	Label    Label
	ZPL      string
	Repeated bool // the unit already had a label; nothing was printed
}

// printRequest says what to print.
type printRequest struct {
	station  int64
	ref      string
	sample   bool
	replaces int64
	reason   string
}

// Print makes the next label of the running run. ref is the number the line
// gave to the unit; the same number never gets a second label, so a machine
// may repeat a request when it did not see the answer.
func (s *Service) Print(a Actor, station int64, ref string) (Printout, error) {
	return s.print(a, printRequest{station: station, ref: strings.TrimSpace(ref)})
}

// PrintSample makes a label that is checked before the line runs.
func (s *Service) PrintSample(a Actor, station int64) (Printout, error) {
	return s.print(a, printRequest{station: station, sample: true})
}

// Replace voids a label and prints a new one with new numbers. A label that
// was already read back can be replaced by a labelling lead only.
func (s *Service) Replace(a Actor, label int64, reason string) (Printout, error) {
	var station int64
	err := s.db.View(func(tx *store.Tx) error {
		l, err := s.labels.Get(tx, label)
		station = l.StationID
		return err
	})
	if err != nil {
		return Printout{}, err
	}
	return s.print(a, printRequest{station: station, replaces: label, reason: reason})
}

func (s *Service) print(a Actor, q printRequest) (Printout, error) {
	lock := s.lock(q.station)
	lock.Lock()
	defer lock.Unlock()
	var (
		out     Printout
		st      Station
		refused error // committed together with a stop
	)
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if st, err = s.stations.Get(tx, q.station); err != nil {
			return err
		}
		r, err := s.ready(tx, st)
		if err != nil {
			return err
		}
		if q.sample != (r.Status == Setup) {
			if q.sample {
				return fault.Invalid("", "The run has already started. First labels are printed before that.")
			}
			return fault.Invalid("", "The first label of run %s is not released yet.", r.Number)
		}
		t, err := s.templates.Get(tx, r.TemplateID)
		if err != nil {
			return err
		}
		if q.ref != "" {
			if old, ok := s.labels.First(tx, func(l Label) bool { return l.RunID == r.ID && l.UnitRef == q.ref && l.Status != Void }); ok {
				out.Label, out.Repeated = old, true
				out.ZPL, _, err = fill(t, r, old)
				return err
			}
		}
		n := s.count(tx, r)
		l := Label{RunID: r.ID, StationID: st.ID, Seq: n.All + 1, Sample: q.sample, UnitRef: q.ref, By: a.Name, Status: Sending}
		if q.replaces != 0 {
			old, err := s.labels.Get(tx, q.replaces)
			if err != nil {
				return err
			}
			if err := s.mayVoid(a, old, r); err != nil {
				return err
			}
			l.ReplacesID, l.UnitRef, l.ByHand = old.ID, old.UnitRef, true
		} else if !q.sample {
			if n.Taken() >= r.Quantity {
				return fault.Invalid("", "Run %s already has its %d labels. Raise the quantity or close the run.", r.Number, r.Quantity)
			}
			if st.Verify && n.Waiting >= st.MaxWaiting {
				refused = fault.Invalid("", "%d labels were printed and none was read since. The station is stopped: check the applicator and the reader.", n.Waiting)
				return s.stop(tx, a.Name, st, StopReader, fmt.Sprintf("%d labels were printed without a reading", n.Waiting))
			}
		}
		if err := s.number(tx, t, r, &l); err != nil {
			return err
		}
		if out.ZPL, l.Codes, err = fill(t, r, l); err != nil {
			return fault.Invalid("", "The label cannot be made: %v.", err)
		}
		if q.sample {
			l.Body = out.ZPL
		}
		if err := s.labels.Insert(tx, &l); err != nil {
			return err
		}
		out.Label = l
		if q.replaces == 0 {
			return nil
		}
		old, err := s.labels.Get(tx, q.replaces)
		if err != nil {
			return err
		}
		old.Status, old.ReplacedBy, old.Problem = Void, l.ID, "Replaced: "+q.reason
		if err := s.labels.Update(tx, &old); err != nil {
			return err
		}
		return s.log.Add(tx, a.Name, "replaced", "label", old.ID, old.Name()+" by "+l.Name()+": "+q.reason)
	})
	if err != nil || refused != nil || out.Repeated {
		if err == nil {
			err = refused
		}
		return out, err
	}

	// The network is used outside the transaction. The number is already
	// taken, so a crash here can lose a label but never print a number twice.
	sent, sendErr := true, error(nil)
	if st.Mode == ModeTCP {
		sent, sendErr = printer.Send(st.Address(), out.ZPL, st.CheckStatus, st.timeout())
	}
	err = s.db.Update(func(tx *store.Tx) error {
		l, err := s.labels.Get(tx, out.Label.ID)
		if err != nil {
			return err
		}
		st, err := s.stations.Get(tx, q.station)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		switch {
		case sendErr == nil:
			l.Status, l.PrintedAt = Printed, now
			if !st.Verify && !l.Sample {
				l.Status = Applied
			}
			st.Problem = ""
			if st.Mode == ModeTCP {
				st.ContactAt = now
			}
		case sent:
			l.Status, l.PrintedAt, l.Problem = Failed, now, sentence(sendErr)+" Check whether the label was printed."
		default:
			l.Status, l.Problem = Void, "Not printed. "+sentence(sendErr)
		}
		if err := s.labels.Update(tx, &l); err != nil {
			return err
		}
		out.Label = l
		if sendErr != nil {
			st.Problem = sentence(sendErr)
			return s.stop(tx, a.Name, st, StopPrinter, st.Problem)
		}
		return s.stations.Update(tx, &st)
	})
	if err != nil {
		return out, err
	}
	if sendErr != nil {
		return out, fault.Invalid("", "No label for this unit. %s The station is stopped.", sentence(sendErr))
	}
	return out, nil
}

func sentence(err error) string {
	m := err.Error()
	return strings.ToUpper(m[:1]) + m[1:] + "."
}

// ready returns the run of a station that is free to print.
func (s *Service) ready(tx *store.Tx, st Station) (Run, error) {
	if !st.Active {
		return Run{}, fault.Invalid("", "Station %s is not in use.", st.Code)
	}
	if st.RunID == 0 {
		return Run{}, fault.Invalid("", "No run is loaded on station %s.", st.Code)
	}
	if st.StopID != 0 {
		stop, err := s.stops.Get(tx, st.StopID)
		if err != nil {
			return Run{}, err
		}
		return Run{}, fault.Invalid("", "Station %s is stopped: %s. %s.", st.Code, stop.Kind, stop.Detail)
	}
	return s.runs.Get(tx, st.RunID)
}

// number takes the next SSCC and serial number as the template needs them.
func (s *Service) number(tx *store.Tx, t Template, r Run, l *Label) error {
	sscc, serial := needs(t.Body)
	if sscc {
		set := s.config(tx)
		code, err := nextSSCC(set)
		if err != nil {
			return err
		}
		l.SSCC = code
		set.NextSSCC++
		if err := s.settings.Update(tx, &set); err != nil {
			return err
		}
	}
	if serial {
		p, err := s.products.Get(tx, r.ProductID)
		if err != nil {
			return err
		}
		l.Serial = serialNumber(p)
		p.NextSerial++
		return s.products.Update(tx, &p)
	}
	return nil
}

// stop halts a station and remembers why. st must be current.
func (s *Service) stop(tx *store.Tx, actor string, st Station, kind, detail string) error {
	if st.StopID == 0 {
		x := Stop{StationID: st.ID, RunID: st.RunID, Kind: kind, Detail: strings.TrimSuffix(detail, ".")}
		if err := s.stops.Insert(tx, &x); err != nil {
			return err
		}
		st.StopID = x.ID
		if err := s.log.Add(tx, actor, "stopped", "station", st.ID, st.Code+": "+kind+", "+x.Detail); err != nil {
			return err
		}
	}
	return s.stations.Update(tx, &st)
}

// StopStation halts a station by hand.
func (s *Service) StopStation(actor string, id int64, why string) error {
	return s.db.Update(func(tx *store.Tx) error {
		st, err := s.stations.Get(tx, id)
		if err != nil {
			return err
		}
		if st.StopID != 0 {
			return fault.Invalid("", "The station is already stopped.")
		}
		if st.RunID == 0 {
			return fault.Invalid("", "No run is loaded, so there is nothing to stop.")
		}
		return s.stop(tx, actor, st, StopManual, why)
	})
}

// Restart ends a stop. After a wrong or duplicate label a labelling lead has
// to look at the units around it first.
func (s *Service) Restart(a Actor, id int64, action string) error {
	return s.db.Update(func(tx *store.Tx) error {
		st, err := s.stations.Get(tx, id)
		if err != nil {
			return err
		}
		if st.StopID == 0 {
			return fault.Invalid("", "The station is not stopped.")
		}
		x, err := s.stops.Get(tx, st.StopID)
		if err != nil {
			return err
		}
		if (x.Kind == StopWrong || x.Kind == StopDuplicate) && !a.Lead {
			return fault.Invalid("", "After a wrong or duplicate label only a labelling lead can restart the station.")
		}
		x.EndedAt, x.EndedBy, x.Action = time.Now().UTC(), a.Name, action
		if err := s.stops.Update(tx, &x); err != nil {
			return err
		}
		st.StopID, st.NoReads = 0, 0
		if err := s.stations.Update(tx, &st); err != nil {
			return err
		}
		return s.log.Add(tx, a.Name, "restarted", "station", id, st.Code+": "+action)
	})
}

// ReleaseFirst checks the first label by a scan and starts the run.
func (s *Service) ReleaseFirst(a Actor, station int64, scan string) error {
	return s.db.Update(func(tx *store.Tx) error {
		st, err := s.stations.Get(tx, station)
		if err != nil {
			return err
		}
		r, err := s.ready(tx, st)
		if err != nil {
			return err
		}
		if r.Status != Setup {
			return fault.Invalid("", "The run has already started.")
		}
		samples := s.labels.List(tx, func(l Label) bool { return l.RunID == r.ID && l.Sample && l.Status == Printed })
		if len(samples) == 0 {
			return fault.Invalid("", "Print a first label.")
		}
		last := samples[len(samples)-1]
		data, err := normal(scan)
		if err != nil {
			return fault.Invalid("", "The first label is not readable: %v.", err)
		}
		if !holds(last.Codes, data) {
			return fault.Invalid("", "This is not the latest first label. %s", difference(last.Codes, data))
		}
		last.Scan, last.ScanAt = scan, time.Now().UTC()
		if err := s.labels.Update(tx, &last); err != nil {
			return err
		}
		if err := s.voidSamples(tx, r.ID, "First label, not used on a unit"); err != nil {
			return err
		}
		r.Status, r.StartedAt, r.CheckedBy = Running, time.Now().UTC(), a.Name
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		return s.log.Add(tx, a.Name, "released first label", "run", r.ID, r.Number+", "+last.Name())
	})
}

func normal(scan string) (string, error) {
	e, err := gs1.Parse(scan)
	if err != nil {
		return "", err
	}
	return gs1.Data(e)
}

func holds(codes []string, data string) bool {
	for _, c := range codes {
		if c == data {
			return true
		}
	}
	return false
}

// unique reports whether barcode data names a single unit.
func unique(data string) bool {
	e, err := gs1.Parse(data)
	if err != nil {
		return false
	}
	for _, x := range e {
		if x.AI == "00" || x.AI == "21" {
			return true
		}
	}
	return false
}

// difference says in words which field of a scan is wrong.
func difference(codes []string, data string) string {
	got, err := gs1.Parse(data)
	if err != nil || len(codes) == 0 {
		return "Something else was expected."
	}
	best, text := -1, ""
	for _, c := range codes {
		want, err := gs1.Parse(c)
		if err != nil {
			continue
		}
		shared, first := 0, ""
		for _, g := range got {
			for _, w := range want {
				if g.AI != w.AI {
					continue
				}
				shared++
				if g.Value != w.Value && first == "" {
					a, _ := gs1.Lookup(g.AI)
					first = fmt.Sprintf("%s (%s) is %s instead of %s.", a.Name, g.AI, g.Value, w.Value)
				}
			}
		}
		if first == "" {
			first = "The barcode has other fields than " + gs1.Readable(want) + "."
		}
		if shared > best {
			best, text = shared, first
		}
	}
	return text
}

// Scan verdicts.
const (
	Pass         = "pass"
	Unreadable   = "no_read"
	Wrong        = "wrong_label"
	DuplicateTag = "duplicate"
)

// Verdict is the answer to the reader: what to do with the unit.
type Verdict struct {
	Result  string
	Reject  bool
	Stopped bool
	Message string
	Label   Label // the label that was expected or found
}

// Scan compares what the reader saw with the oldest label that was printed
// and not read yet. An empty scan means that nothing could be read. When a
// later label is seen, the labels before it never passed the reader; they
// become missing.
func (s *Service) Scan(a Actor, station int64, scan, grade string) (Verdict, error) {
	grade = strings.ToUpper(strings.TrimSpace(grade))
	if grade != "" && (len(grade) != 1 || !strings.Contains("ABCDF", grade)) {
		return Verdict{}, fault.Invalid("grade", "The grade is A, B, C, D or F.")
	}
	var v Verdict
	err := s.db.Update(func(tx *store.Tx) error {
		v = Verdict{}
		st, err := s.stations.Get(tx, station)
		if err != nil {
			return err
		}
		if st.RunID == 0 {
			return fault.Invalid("", "No run is loaded on station %s.", st.Code)
		}
		if !st.Verify {
			return fault.Invalid("", "Station %s has no reader.", st.Code)
		}
		waiting := s.labels.List(tx, func(l Label) bool { return l.RunID == st.RunID && waits(l) })
		now := time.Now().UTC()
		var next Label
		if len(waiting) > 0 {
			next = waiting[0]
		}
		// settle records the result on the label that was expected.
		settle := func(status, problem string) error {
			if next.ID == 0 {
				return nil
			}
			next.Status, next.Judged, next.Problem, next.Scan, next.ScanAt, next.Grade = status, status, problem, scan, now, grade
			v.Label = next
			return s.labels.Update(tx, &next)
		}
		unread := func(problem string) error {
			if next.ID == 0 {
				return fault.Invalid("", "No printed label is waiting to be read.")
			}
			v.Result, v.Reject, v.Message = Unreadable, true, problem
			if err := settle(NoRead, problem); err != nil {
				return err
			}
			st.NoReads++
			if st.NoReads >= st.MaxNoRead && st.StopID == 0 {
				v.Stopped = true
				v.Message += fmt.Sprintf(" %d in a row: the station is stopped.", st.NoReads)
				return s.stop(tx, a.Name, st, StopNoRead, fmt.Sprintf("%d labels in a row could not be read", st.NoReads))
			}
			return s.stations.Update(tx, &st)
		}
		if t := strings.ToUpper(strings.TrimSpace(scan)); t == "" || t == "NOREAD" {
			scan = ""
			return unread("The label could not be read.")
		}
		data, err := normal(scan)
		if err == nil {
			for i, l := range waiting {
				if !holds(l.Codes, data) {
					continue
				}
				for _, lost := range waiting[:i] {
					lost.Status, lost.Judged, lost.Problem = Missing, Missing, "A later label was read first. This one never reached the reader."
					if err := s.labels.Update(tx, &lost); err != nil {
						return err
					}
				}
				next = l
				if grade != "" && st.MinGrade != "" && grade > st.MinGrade {
					return unread("Print quality " + grade + " is below " + st.MinGrade + ".")
				}
				v.Result, v.Message = Pass, "Right label."
				if i > 0 {
					v.Message = fmt.Sprintf("Right label. %d labels before it are missing.", i)
				}
				if err := settle(Verified, ""); err != nil {
					return err
				}
				st.NoReads = 0
				return s.stations.Update(tx, &st)
			}
		}
		// A rejected or lost unit that somebody put back on the line is accepted
		// at the second attempt. Its first result stays in the figures.
		if err == nil && unique(data) {
			if again, ok := s.labels.First(tx, func(l Label) bool { return l.RunID == st.RunID && !l.Sample && l.Open() && holds(l.Codes, data) }); ok && again.Status != Sending {
				if grade != "" && st.MinGrade != "" && grade > st.MinGrade {
					v.Result, v.Reject, v.Message, v.Label = Unreadable, true, "Print quality "+grade+" is still below "+st.MinGrade+".", again
					return nil
				}
				again.Status, again.Problem, again.Scan, again.ScanAt, again.Grade = Verified, "", scan, now, grade
				v.Result, v.Message, v.Label = Pass, "Right label, read at a later attempt.", again
				st.NoReads = 0
				if err := s.labels.Update(tx, &again); err != nil {
					return err
				}
				return s.stations.Update(tx, &st)
			}
		}
		// Anything else on a unit is dangerous: it would be shipped with false
		// data. The station stops at once.
		kind := StopWrong
		v.Result, v.Reject, v.Stopped = Wrong, true, true
		switch {
		case err != nil:
			v.Message = "Not a label of this station: " + err.Error() + "."
		case next.ID == 0:
			v.Message = "A label was read, but none is waiting."
		default:
			v.Message = "Wrong label. " + difference(next.Codes, data)
		}
		if err == nil && unique(data) {
			if old, ok := s.labels.First(tx, func(l Label) bool { return holds(l.Codes, data) }); ok {
				kind, v.Result = StopDuplicate, DuplicateTag
				v.Message = fmt.Sprintf("%s was already read at %s. Two units may carry the same number.", old.Name(), old.ScanAt.Local().Format("15:04:05"))
				if old.Status == Void {
					v.Message = old.Name() + " was made void, but it is on a unit."
				} else if old.Status != Verified {
					v.Message = old.Name() + " belongs to another place in the line; its state is " + old.Status + "."
				}
			}
		}
		if err := settle(Mismatch, v.Message); err != nil {
			return err
		}
		return s.stop(tx, a.Name, st, kind, v.Message)
	})
	return v, err
}

// waits reports whether a label should still pass the fixed reader.
func waits(l Label) bool { return l.Status == Printed && !l.Sample && !l.ByHand }

// ScanByHand settles one label with a hand scanner: a relabelled unit, or a
// label the fixed reader could not read.
func (s *Service) ScanByHand(a Actor, id int64, scan string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.labels.Get(tx, id)
		if err != nil {
			return err
		}
		if !l.Open() || l.Status == Sending || l.Sample {
			return fault.Invalid("", "This label does not need a check.")
		}
		data, err := normal(scan)
		if err != nil {
			return fault.Invalid("", "The label is not readable: %v.", err)
		}
		if !holds(l.Codes, data) {
			return fault.Invalid("", "This is not label %s. %s", l.Name(), difference(l.Codes, data))
		}
		l.Status, l.Scan, l.ScanAt, l.ByHand, l.Problem = Verified, scan, time.Now().UTC(), true, ""
		if err := s.labels.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, a.Name, "checked by hand", "label", id, l.Name())
	})
}

func (s *Service) mayVoid(a Actor, l Label, r Run) error {
	switch {
	case l.RunID != r.ID:
		return fault.Invalid("", "The run of this label is no longer on the station.")
	case l.Sample || l.Status == Void || l.Status == Sending:
		return fault.Invalid("", "This label is not on a unit.")
	case !l.Open() && !a.Lead:
		return fault.Invalid("", "The label was accepted. Only a labelling lead can take it back.")
	}
	return nil
}

// VoidLabel records that a label was destroyed or its unit removed.
func (s *Service) VoidLabel(a Actor, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.labels.Get(tx, id)
		if err != nil {
			return err
		}
		r, err := s.runs.Get(tx, l.RunID)
		if err != nil {
			return err
		}
		if r.Status != Running {
			return fault.Invalid("", "The run is not open.")
		}
		if err := s.mayVoid(a, l, r); err != nil {
			return err
		}
		return s.void(tx, a.Name, l, reason)
	})
}

func (s *Service) void(tx *store.Tx, actor string, l Label, reason string) error {
	was := l.Status
	l.Status, l.Problem = Void, reason
	if err := s.labels.Update(tx, &l); err != nil {
		return err
	}
	return s.log.Add(tx, actor, "made void", "label", l.ID, l.Name()+", was "+was+": "+reason)
}

// VoidOpen makes every unsettled label of a run void with one reason.
func (s *Service) VoidOpen(a Actor, run int64, reason string) (int, error) {
	n := 0
	err := s.db.Update(func(tx *store.Tx) error {
		n = 0
		r, err := s.runs.Get(tx, run)
		if err != nil {
			return err
		}
		if r.Status != Running {
			return fault.Invalid("", "The run is not open.")
		}
		for _, l := range s.labels.List(tx, func(l Label) bool { return l.RunID == run && l.Open() && l.Status != Sending }) {
			if err := s.void(tx, a.Name, l, reason); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return fault.Invalid("", "Every label is settled.")
		}
		return nil
	})
	return n, err
}

// CloseRun ends a run. Every printed label must be accounted for.
func (s *Service) CloseRun(a Actor, id int64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.runs.Get(tx, id)
		if err != nil {
			return err
		}
		if r.Status != Running {
			return fault.Invalid("", "Only a running run can be closed.")
		}
		n := s.count(tx, r)
		if n.Open > 0 {
			return fault.Invalid("", "%d labels are not accounted for. Check them, replace them or make them void.", n.Open)
		}
		if n.Good < r.Quantity && note == "" {
			return fault.Invalid("", "The run has %d of %d labels. Enter why it ends short.", n.Good, r.Quantity)
		}
		if err := s.free(tx, r.StationID); err != nil {
			return err
		}
		r.Status, r.ClosedAt, r.Note = Closed, time.Now().UTC(), note
		if err := s.runs.Update(tx, &r); err != nil {
			return err
		}
		return s.log.Add(tx, a.Name, "closed", "run", id, fmt.Sprintf("%s with %d of %d labels. %s", r.Number, n.Good, r.Quantity, note))
	})
}
