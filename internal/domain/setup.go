package domain

import (
	"encoding/csv"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/gs1"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/audit"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/fault"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/store"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/printer"
)

// Service is the entry point to all operations.
type Service struct {
	db        *store.DB
	log       *audit.Log
	settings  *store.Table[Settings, *Settings]
	stations  *store.Table[Station, *Station]
	products  *store.Table[Product, *Product]
	templates *store.Table[Template, *Template]
	rules     *store.Table[Rule, *Rule]
	runs      *store.Table[Run, *Run]
	labels    *store.Table[Label, *Label]
	stops     *store.Table[Stop, *Stop]

	mu       sync.Mutex // guards the fields below
	busy     map[int64]*sync.Mutex
	practice *printer.Practice
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, log: log,
		settings:  store.NewTable[Settings](db, "settings"),
		stations:  store.NewTable[Station](db, "stations"),
		products:  store.NewTable[Product](db, "products"),
		templates: store.NewTable[Template](db, "templates"),
		rules:     store.NewTable[Rule](db, "rules"),
		runs:      store.NewTable[Run](db, "runs"),
		labels:    store.NewTable[Label](db, "labels"),
		stops:     store.NewTable[Stop](db, "stops"),
		busy:      map[int64]*sync.Mutex{},
	}
}

// lock serialises printing on one station, because the network is used
// outside a transaction.
func (s *Service) lock(station int64) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[station] == nil {
		s.busy[station] = &sync.Mutex{}
	}
	return s.busy[station]
}

// plain refuses characters that a printer would read as commands.
func plain(field, label, value string) error {
	for _, c := range value {
		if c == '^' || c == '~' || c < 32 {
			return fault.Invalid(field, "%s must not contain ^, ~ or control characters, because a printer reads them as commands.", label)
		}
	}
	return nil
}

func (s *Service) config(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return Settings{Extension: "0", NextSSCC: 1, DateFormat: DateFormats[0], MinModule: 0.25, MinBar: 12, FourEyes: true}
}

// Settings returns the settings of the site.
func (s *Service) Settings() (Settings, error) {
	var v Settings
	err := s.db.View(func(tx *store.Tx) error { v = s.config(tx); return nil })
	return v, err
}

// SaveSettings changes the settings and restarts the practice printer when
// its port is new.
func (s *Service) SaveSettings(actor string, v Settings) error {
	if len(v.Extension) != 1 || !gs1.Digits(v.Extension) {
		return fault.Invalid("extension", "The extension digit is one digit from 0 to 9.")
	}
	if v.Prefix != "" && (!gs1.Digits(v.Prefix) || len(v.Prefix) < 4 || len(v.Prefix) > 12) {
		return fault.Invalid("prefix", "A GS1 company prefix has 4 to 12 digits.")
	}
	if v.Prefix != "" {
		if _, err := gs1.SSCC(v.Extension, v.Prefix, v.NextSSCC); err != nil {
			return fault.Invalid("next_sscc", "The next serial reference is too long for this prefix.")
		}
	}
	old, err := s.Settings()
	if err != nil {
		return err
	}
	if v.PracticePort != old.PracticePort {
		if err := s.startPractice(v.PracticePort); err != nil {
			return fault.Invalid("practice_port", "The practice printer cannot use port %d: it is taken.", v.PracticePort)
		}
	}
	return s.db.Update(func(tx *store.Tx) error {
		old := s.config(tx)
		if v.Prefix == old.Prefix && v.Extension == old.Extension && v.NextSSCC < old.NextSSCC {
			return fault.Invalid("next_sscc", "The next serial reference cannot go back below %d. A number that was printed once must not appear on another unit.", old.NextSSCC)
		}
		v.Meta = old.Meta
		if v.Prefix != "" {
			code, _ := gs1.SSCC(v.Extension, v.Prefix, v.NextSSCC)
			if _, used := s.labels.First(tx, func(l Label) bool { return l.SSCC == code }); used {
				return fault.Invalid("next_sscc", "SSCC %s is already on a label. Continue after the last number used with this prefix.", code)
			}
		}
		var err error
		if v.ID == 0 {
			err = s.settings.Insert(tx, &v)
		} else {
			err = s.settings.Update(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("SSCC %s %s next %d, dates %s", v.Extension, v.Prefix, v.NextSSCC, v.DateFormat))
	})
}

func (s *Service) startPractice(port int) error {
	var next *printer.Practice
	if port != 0 {
		var err error
		if next, err = printer.StartPractice(port); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.practice != nil {
		s.practice.Close()
	}
	s.practice = next
	return nil
}

// Practice returns the practice printer, or nil when it is off.
func (s *Service) Practice() *printer.Practice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.practice
}

// SaveStation adds a station when v.ID is zero and changes it otherwise.
func (s *Service) SaveStation(actor string, v Station) (int64, error) {
	if strings.ContainsAny(v.Code, " /?#%") {
		return 0, fault.Invalid("code", "The code must not contain spaces or / ? # %%, because machines use it in web addresses.")
	}
	if v.Mode == ModeTCP && (v.Host == "" || strings.ContainsAny(v.Host, " /:@")) {
		return 0, fault.Invalid("host", "Enter the address of the printer as a name or IPv4 address, without port.")
	}
	if v.Mode == ModeTCP && v.Port == 0 {
		return 0, fault.Invalid("port", "Enter the port of the printer.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.stations.First(tx, func(x Station) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Station %s already exists.", v.Code)
		}
		if v.ID == 0 {
			v.Active = true
			if err := s.stations.Insert(tx, &v); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "added", "station", v.ID, v.Label())
		}
		old, err := s.stations.Get(tx, v.ID)
		if err != nil {
			return err
		}
		if old.RunID != 0 && (!v.Active || v.Mode != old.Mode || v.DPI != old.DPI || v.Verify != old.Verify) {
			return fault.Invalid("", "A run is loaded on this station. Close or unload it before you change the mode, the resolution, the reader or switch the station off.")
		}
		v.Meta, v.RunID, v.NoReads, v.StopID, v.ContactAt, v.Problem = old.Meta, old.RunID, old.NoReads, old.StopID, old.ContactAt, old.Problem
		if err := s.stations.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "station", v.ID, v.Label())
	})
	return v.ID, err
}

// Stations lists all stations by code.
func (s *Service) Stations(activeOnly bool) ([]Station, error) {
	var out []Station
	err := s.db.View(func(tx *store.Tx) error {
		out = s.stations.List(tx, func(x Station) bool { return x.Active || !activeOnly })
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, err
}

// StationByCode finds a station for the API.
func (s *Service) StationByCode(code string) (Station, error) {
	var v Station
	err := s.db.View(func(tx *store.Tx) error {
		var ok bool
		if v, ok = s.stations.First(tx, func(x Station) bool { return same(x.Code, code) }); !ok {
			return store.ErrNotFound
		}
		return nil
	})
	return v, err
}

// ReadPrinter asks the printer of a station for its status and keeps the
// answer.
func (s *Service) ReadPrinter(id int64) (string, error) {
	st, err := s.Station(id)
	if err != nil {
		return "", err
	}
	if st.Mode != ModeTCP {
		return "", fault.Invalid("", "The controller has no connection to the printer of this station.")
	}
	status, err := printer.Read(st.Address(), st.timeout())
	problem := status.Problem()
	if err != nil {
		problem = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
	}
	return problem, s.db.Update(func(tx *store.Tx) error {
		st, e := s.stations.Get(tx, id)
		if e != nil {
			return e
		}
		if err == nil {
			st.ContactAt = time.Now().UTC()
		}
		st.Problem = problem
		return s.stations.Update(tx, &st)
	})
}

// Station returns one station.
func (s *Service) Station(id int64) (Station, error) {
	var v Station
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		v, err = s.stations.Get(tx, id)
		return err
	})
	return v, err
}

// SaveProduct adds or changes a product.
func (s *Service) SaveProduct(actor string, v Product) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error { return s.saveProduct(tx, actor, &v) })
	return v.ID, err
}

func (s *Service) saveProduct(tx *store.Tx, actor string, v *Product) error {
	for _, x := range [][3]string{{"code", "The code", v.Code}, {"description", "The description", v.Description}} {
		if err := plain(x[0], x[1], x[2]); err != nil {
			return err
		}
	}
	if v.GTIN != "" {
		full, err := gs1.GTIN14(v.GTIN)
		if err != nil {
			return fault.Invalid("gtin", "GTIN %s: %v.", v.GTIN, err)
		}
		v.GTIN = full
	}
	if !gs1.Text(v.SerialPrefix) || len(v.SerialPrefix) > 10 {
		return fault.Invalid("serial_prefix", "The serial prefix has at most 10 letters, digits or signs without spaces.")
	}
	if _, dup := s.products.First(tx, func(x Product) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
		return fault.Invalid("code", "Product %s already exists.", v.Code)
	}
	if v.GTIN != "" {
		if x, dup := s.products.First(tx, func(x Product) bool { return x.ID != v.ID && x.GTIN == v.GTIN }); dup {
			return fault.Invalid("gtin", "GTIN %s already belongs to product %s.", v.GTIN, x.Code)
		}
	}
	if v.ID == 0 {
		v.Active, v.NextSerial = true, 1
		if err := s.products.Insert(tx, v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added", "product", v.ID, v.Label())
	}
	old, err := s.products.Get(tx, v.ID)
	if err != nil {
		return err
	}
	v.Meta, v.NextSerial = old.Meta, old.NextSerial
	if err := s.products.Update(tx, v); err != nil {
		return err
	}
	return s.log.Add(tx, actor, "changed", "product", v.ID, v.Label())
}

// ImportProducts reads CSV lines: code, description, GTIN, pack quantity, net
// kg, shelf life in days. Existing codes are changed. One bad line refuses
// the whole file.
func (s *Service) ImportProducts(actor, text string) (added, changed int, err error) {
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff")))
	r.FieldsPerRecord, r.TrimLeadingSpace = -1, true
	if first, _, _ := strings.Cut(text, "\n"); strings.Count(first, ";") > strings.Count(first, ",") {
		r.Comma = ';'
	}
	var rows []Product
	seen := map[string]int{}
	for line := 1; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, fault.Invalid("text", "The list cannot be read: %v.", err)
		}
		if line == 1 && len(rec) > 0 && same(rec[0], "code") {
			continue
		}
		if len(rec) < 2 || strings.TrimSpace(rec[0]) == "" || strings.TrimSpace(rec[1]) == "" {
			return 0, 0, fault.Invalid("text", "Line %d needs at least a code and a description.", line)
		}
		for len(rec) < 6 {
			rec = append(rec, "")
		}
		p := Product{Code: strings.TrimSpace(rec[0]), Description: strings.TrimSpace(rec[1]), GTIN: strings.TrimSpace(rec[2])}
		if len([]rune(p.Code)) > 30 || len([]rune(p.Description)) > 80 {
			return 0, 0, fault.Invalid("text", "Line %d: the code has at most 30 and the description at most 80 characters.", line)
		}
		if p.PackQty, err = wholeNumber(rec[3], line, "pack quantity", 99999999); err != nil {
			return 0, 0, err
		}
		if p.ShelfDays, err = wholeNumber(rec[5], line, "shelf life", 36500); err != nil {
			return 0, 0, err
		}
		if v := strings.TrimSpace(rec[4]); v != "" {
			kg, err := strconv.ParseFloat(strings.Replace(v, ",", ".", 1), 64)
			if err != nil || !(kg >= 0 && kg < 1000) {
				return 0, 0, fault.Invalid("text", "Line %d: %q is not a valid net weight.", line, v)
			}
			p.NetKg = kg
		}
		if n, dup := seen[strings.ToUpper(p.Code)]; dup {
			return 0, 0, fault.Invalid("text", "Line %d repeats the code of line %d.", line, n)
		}
		seen[strings.ToUpper(p.Code)] = line
		rows = append(rows, p)
	}
	if len(rows) == 0 {
		return 0, 0, fault.Invalid("text", "The list is empty.")
	}
	err = s.db.Update(func(tx *store.Tx) error {
		for _, p := range rows {
			if old, ok := s.products.First(tx, func(x Product) bool { return same(x.Code, p.Code) }); ok {
				p.ID, p.SerialPrefix, p.Active = old.ID, old.SerialPrefix, old.Active
				changed++
			} else {
				added++
			}
			if err := s.saveProduct(tx, actor, &p); err != nil {
				if f, ok := fault.As(err); ok {
					return fault.Invalid("text", "%s: %s", p.Code, f.Message)
				}
				return err
			}
		}
		return nil
	})
	return added, changed, err
}

// wholeNumber reads an optional number of an import line.
func wholeNumber(text string, line int, name string, most int) (int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 || n > most {
		return 0, fault.Invalid("text", "Line %d: %q is not a valid %s.", line, text, name)
	}
	return n, nil
}

// Products lists products by code.
func (s *Service) Products(search string, activeOnly bool) ([]Product, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	var out []Product
	err := s.db.View(func(tx *store.Tx) error {
		out = s.products.List(tx, func(p Product) bool {
			return (p.Active || !activeOnly) && strings.Contains(strings.ToLower(p.Label()+" "+p.GTIN), search)
		})
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, err
}

// Product returns one product.
func (s *Service) Product(id int64) (Product, error) {
	var v Product
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		v, err = s.products.Get(tx, id)
		return err
	})
	return v, err
}

// SaveTemplate stores a draft. With v.ID zero it becomes the next version of
// its name. Versions that were released never change.
func (s *Service) SaveTemplate(actor string, v Template) (int64, error) {
	set, err := s.Settings()
	if err != nil {
		return 0, err
	}
	if err := checkTemplate(v, set.DateFormat); err != nil {
		return 0, fault.Invalid("body", "The template cannot be used: %v.", err)
	}
	err = s.db.Update(func(tx *store.Tx) error {
		if v.ID == 0 {
			for _, t := range s.templates.List(tx, func(t Template) bool { return same(t.Name, v.Name) }) {
				if t.Status == Draft {
					return fault.Invalid("name", "Version %d of %s is still a draft. Finish that one.", t.Revision, t.Name)
				}
				v.Name, v.Revision = t.Name, max(v.Revision, t.Revision)
			}
			v.Revision++
			v.Status, v.Author = Draft, actor
			if err := s.templates.Insert(tx, &v); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "added", "template", v.ID, v.Label())
		}
		old, err := s.templates.Get(tx, v.ID)
		if err != nil {
			return err
		}
		if old.Status != Draft {
			return fault.Invalid("", "%s was released and cannot change. Make a new version.", old.Label())
		}
		v.Meta, v.Name, v.Revision, v.Status, v.Author = old.Meta, old.Name, old.Revision, Draft, actor
		if err := s.templates.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "template", v.ID, v.Label())
	})
	return v.ID, err
}

// ApproveTemplate releases a draft and supersedes the version before it. Runs
// that are already loaded keep the version they were loaded with.
func (s *Service) ApproveTemplate(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		t, err := s.templates.Get(tx, id)
		if err != nil {
			return err
		}
		if t.Status != Draft {
			return fault.Invalid("", "Only a draft can be approved.")
		}
		if s.config(tx).FourEyes && t.Author == actor {
			return fault.Invalid("", "You wrote this version. Somebody else has to approve it.")
		}
		for _, old := range s.templates.List(tx, func(x Template) bool { return same(x.Name, t.Name) && x.Status == Approved }) {
			old.Status = Superseded
			if err := s.templates.Update(tx, &old); err != nil {
				return err
			}
		}
		t.Status, t.ApprovedBy, t.ApprovedAt = Approved, actor, time.Now().UTC()
		if err := s.templates.Update(tx, &t); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "approved", "template", id, t.Label())
	})
}

// WithdrawTemplate takes a draft or an approved version out of use.
func (s *Service) WithdrawTemplate(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		t, err := s.templates.Get(tx, id)
		if err != nil {
			return err
		}
		if t.Status != Draft && t.Status != Approved {
			return fault.Invalid("", "This version is not in use.")
		}
		if r, used := s.runs.First(tx, func(r Run) bool { return r.TemplateID == id && (r.Status == Setup || r.Status == Running) }); used {
			return fault.Invalid("", "Run %s prints with this version now.", r.Number)
		}
		t.Status = Withdrawn
		if err := s.templates.Update(tx, &t); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "withdrew", "template", id, t.Label())
	})
}

// TemplateView is a template with its preview.
type TemplateView struct {
	Template Template
	Picture  Picture
	Versions []Template
	Rules    []RuleRow
	History  []audit.Entry
}

// Template loads one version and draws it with example data.
func (s *Service) Template(id int64) (TemplateView, error) {
	var v TemplateView
	err := s.db.View(func(tx *store.Tx) error {
		t, err := s.templates.Get(tx, id)
		if err != nil {
			return err
		}
		v.Template = t
		set := s.config(tx)
		r, l := example(set.DateFormat)
		if v.Picture, err = picture(t, r, l, set); err != nil {
			return err
		}
		v.Versions = s.templates.List(tx, func(x Template) bool { return same(x.Name, t.Name) })
		for _, r := range s.rules.List(tx, func(r Rule) bool { return same(r.Template, t.Name) }) {
			v.Rules = append(v.Rules, s.ruleRow(tx, r))
		}
		v.History = s.log.For(tx, "template", id)
		return nil
	})
	return v, err
}

// Templates lists the newest version of each name first, then older ones.
func (s *Service) Templates(status string) ([]Template, error) {
	var out []Template
	err := s.db.View(func(tx *store.Tx) error {
		out = s.templates.List(tx, func(t Template) bool { return status == "" || t.Status == status })
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name); a != b {
			return a < b
		}
		return out[i].Revision > out[j].Revision
	})
	return out, err
}

// RuleRow is a rule with its product and the template it leads to.
type RuleRow struct {
	Rule
	Product  Product
	Approved Template // zero when no version is approved
}

// Text describes the rule in words.
func (r RuleRow) Text() string {
	switch {
	case r.ProductID != 0 && r.Customer != "":
		return "product " + r.Product.Code + " for customer " + r.Customer
	case r.Customer != "":
		return "customer " + r.Customer
	case r.ProductID != 0:
		return "product " + r.Product.Code
	}
	return "everything else"
}

func (s *Service) ruleRow(tx *store.Tx, r Rule) RuleRow {
	row := RuleRow{Rule: r}
	if r.ProductID != 0 {
		row.Product, _ = s.products.Get(tx, r.ProductID) // products are never deleted
	}
	row.Approved, _ = s.templates.First(tx, func(t Template) bool { return same(t.Name, r.Template) && t.Status == Approved })
	return row
}

// Rules lists the rules, the most specific first.
func (s *Service) Rules() ([]RuleRow, error) {
	var out []RuleRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.rules.List(tx, nil) {
			out = append(out, s.ruleRow(tx, r))
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank() > out[j].rank() })
	return out, err
}

// AddRule adds a rule. Two rules can never apply with the same rank.
func (s *Service) AddRule(actor string, r Rule) error {
	return s.db.Update(func(tx *store.Tx) error {
		if r.ProductID != 0 {
			if _, err := s.products.Get(tx, r.ProductID); err != nil {
				return fault.Invalid("product_id", "Choose a product.")
			}
		}
		if _, ok := s.templates.First(tx, func(t Template) bool { return same(t.Name, r.Template) }); !ok {
			return fault.Invalid("template", "Choose a template.")
		}
		if _, dup := s.rules.First(tx, func(x Rule) bool { return x.ProductID == r.ProductID && same(x.Customer, r.Customer) }); dup {
			return fault.Invalid("", "There is already a rule for this product and customer. Delete it first.")
		}
		if err := s.rules.Insert(tx, &r); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added", "rule", r.ID, s.ruleRow(tx, r).Text()+" uses "+r.Template)
	})
}

// DeleteRule removes a rule.
func (s *Service) DeleteRule(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.rules.Get(tx, id)
		if err != nil {
			return err
		}
		if err := s.rules.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted", "rule", id, s.ruleRow(tx, r).Text()+" used "+r.Template)
	})
}

// choose finds the template for a run: the rule for product and customer
// wins over customer, then product, then the general rule.
func (s *Service) choose(tx *store.Tx, productID int64, customer string) (RuleRow, bool) {
	var best Rule
	for _, r := range s.rules.List(tx, nil) {
		if (r.ProductID != 0 && r.ProductID != productID) || (r.Customer != "" && !same(r.Customer, customer)) {
			continue
		}
		if best.ID == 0 || r.rank() > best.rank() {
			best = r
		}
	}
	if best.ID == 0 {
		return RuleRow{}, false
	}
	return s.ruleRow(tx, best), true
}
