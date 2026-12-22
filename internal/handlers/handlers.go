// Package handlers connects HTTP routes to the labelling service.
package handlers

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/domain"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/auth"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/fault"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/web"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/printer"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.dashboard)

	app.Page("GET /stations", auth.Viewer, h.stations)
	app.Page("GET /stations/new", auth.Supervisor, h.stationForm)
	app.Page("POST /stations/new", auth.Supervisor, h.stationSave)
	app.Page("GET /stations/{id}", auth.Viewer, h.station)
	app.Page("GET /stations/{id}/edit", auth.Supervisor, h.stationForm)
	app.Page("POST /stations/{id}/edit", auth.Supervisor, h.stationSave)
	app.Page("POST /stations/{id}/check", auth.Operator, h.stationCheck)
	app.Page("POST /stations/{id}/first", auth.Operator, h.first)
	app.Page("POST /stations/{id}/release", auth.Operator, h.release)
	app.Page("POST /stations/{id}/print", auth.Operator, h.print)
	app.Page("POST /stations/{id}/scan", auth.Operator, h.scan)
	app.Page("POST /stations/{id}/stop", auth.Operator, h.stop)
	app.Page("POST /stations/{id}/restart", auth.Operator, h.restart)

	app.Page("GET /runs", auth.Viewer, h.runs)
	app.Page("GET /runs/new", auth.Operator, h.runForm)
	app.Page("POST /runs/new", auth.Operator, h.runSave)
	app.Page("GET /runs/{id}", auth.Viewer, h.run)
	app.Page("GET /runs/{id}/edit", auth.Operator, h.runForm)
	app.Page("POST /runs/{id}/edit", auth.Operator, h.runSave)
	app.Page("POST /runs/{id}/load", auth.Operator, h.runLoad)
	app.Page("POST /runs/{id}/unload", auth.Operator, h.runUnload)
	app.Page("POST /runs/{id}/cancel", auth.Operator, h.runCancel)
	app.Page("POST /runs/{id}/quantity", auth.Supervisor, h.runQuantity)
	app.Page("POST /runs/{id}/void-open", auth.Supervisor, h.runVoidOpen)
	app.Page("POST /runs/{id}/close", auth.Operator, h.runClose)

	app.Page("GET /labels", auth.Viewer, h.labels)
	app.Page("GET /labels.csv", auth.Viewer, h.labelsCSV)
	app.Page("GET /labels/{id}", auth.Viewer, h.label)
	app.Page("POST /labels/{id}/scan", auth.Operator, h.labelScan)
	app.Page("POST /labels/{id}/replace", auth.Operator, h.labelReplace)
	app.Page("POST /labels/{id}/void", auth.Operator, h.labelVoid)

	app.Page("GET /products", auth.Viewer, h.products)
	app.Page("GET /products/new", auth.Supervisor, h.productForm)
	app.Page("POST /products/new", auth.Supervisor, h.productSave)
	app.Page("GET /products/{id}/edit", auth.Supervisor, h.productForm)
	app.Page("POST /products/{id}/edit", auth.Supervisor, h.productSave)
	app.Page("GET /products/import", auth.Supervisor, h.productImportForm)
	app.Page("POST /products/import", auth.Supervisor, h.productImport)

	app.Page("GET /templates", auth.Viewer, h.templates)
	app.Page("GET /templates/new", auth.Supervisor, h.templateForm)
	app.Page("POST /templates/new", auth.Supervisor, h.templateSave)
	app.Page("GET /templates/{id}", auth.Viewer, h.template)
	app.Page("GET /templates/{id}/edit", auth.Supervisor, h.templateForm)
	app.Page("POST /templates/{id}/edit", auth.Supervisor, h.templateSave)
	app.Page("POST /templates/{id}/approve", auth.Supervisor, h.templateApprove)
	app.Page("POST /templates/{id}/withdraw", auth.Supervisor, h.templateWithdraw)
	app.Page("POST /rules/new", auth.Supervisor, h.ruleAdd)
	app.Page("POST /rules/{id}/delete", auth.Supervisor, h.ruleDelete)

	app.Page("GET /practice", auth.Viewer, h.practice)
	app.Page("POST /practice", auth.Operator, h.practiceSet)
	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /reports/stops.csv", auth.Viewer, h.stopsCSV)
	app.Page("GET /settings", auth.Supervisor, h.settings)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

func actor(c *web.Ctx) domain.Actor {
	return domain.Actor{Name: c.Actor(), Lead: c.User.Can(auth.Supervisor)}
}

// formFault turns the errors of a small form into one message, for forms that
// have no page of their own to show again.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func options(values ...string) []web.Option {
	out := make([]web.Option, 0, len(values))
	for _, v := range values {
		out = append(out, web.Option{Value: v, Label: v})
	}
	return out
}

func number(v float64) string {
	if v == 0 {
		return ""
	}
	return web.FormatFloat(v)
}

func whole(v int) string { return web.IDString(int64(v)) }

func queryID(c *web.Ctx, name string) int64 {
	n, _ := strconv.ParseInt(c.Query(name), 10, 64) // a bad value means no filter
	return n
}

// text reads one required field of a small form.
func text(c *web.Ctx, name, label string, most int) (string, error) {
	f := c.Form()
	v := f.Text(name, label, most, true)
	if !f.OK() {
		return "", formFault(f)
	}
	return v, nil
}

// act runs a button for the record in the path and goes to a page.
func act(c *web.Ctx, do func(id int64) error, to, message string) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := do(id); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf(to, id), "ok", message)
}

func (h *handler) dashboard(c *web.Ctx) error {
	d, err := h.svc.Dashboard()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", d)
}

type practiceData struct {
	On      bool
	Address string
	Count   int
	Labels  []domain.Received
	F       *web.Form
}

func (h *handler) practice(c *web.Ctx) error {
	d := practiceData{F: web.NewForm(nil)}
	if p := h.svc.Practice(); p != nil {
		st, _, _ := p.Snapshot()
		d.On, d.Address = true, p.Address()
		d.F = web.NewForm(map[string]string{"paper": web.Checked(st.PaperOut), "ribbon": web.Checked(st.RibbonOut), "head": web.Checked(st.HeadOpen), "pause": web.Checked(st.Paused)})
		d.Labels, d.Count = h.svc.PracticeLabels()
	}
	return c.Render("practice", "Practice printer", d)
}

func (h *handler) practiceSet(c *web.Ctx) error {
	p := h.svc.Practice()
	if p == nil {
		return fault.Invalid("", "The practice printer is off. A labelling lead can give it a port in the settings.")
	}
	f := c.Form()
	p.Set(printer.Status{PaperOut: f.Bool("paper"), RibbonOut: f.Bool("ribbon"), HeadOpen: f.Bool("head"), Paused: f.Bool("pause")})
	return c.Redirect("/practice", "ok", "The practice printer reports this from now on.")
}

type settingsData struct {
	F     *web.Form
	Dates []web.Option
}

func dateOptions() []web.Option {
	var out []web.Option
	at := time.Date(2026, 1, 31, 12, 0, 0, 0, time.Local)
	for _, f := range domain.DateFormats {
		out = append(out, web.Option{Value: f, Label: strings.ToUpper(at.Format(strings.Replace(f, "JAN", "Jan", 1)))})
	}
	return out
}

func (h *handler) settings(c *web.Ctx) error {
	s, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", settingsData{web.NewForm(map[string]string{
		"extension": s.Extension, "prefix": s.Prefix, "next_sscc": web.IDString(s.NextSSCC), "date_format": s.DateFormat,
		"min_module": number(s.MinModule), "min_bar": number(s.MinBar), "practice_port": whole(s.PracticePort), "four_eyes": web.Checked(s.FourEyes),
	}), dateOptions()})
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{
		Extension:    f.Text("extension", "Extension digit", 1, true),
		Prefix:       f.Text("prefix", "GS1 company prefix", 12, false),
		NextSSCC:     f.Int("next_sscc", "Next serial reference", 1, 1e15, true),
		DateFormat:   f.Choice("date_format", "Date format", dateOptions(), true),
		MinModule:    f.Float("min_module", "Narrowest bar", 0, 5, false),
		MinBar:       f.Float("min_bar", "Lowest bar height", 0, 200, false),
		PracticePort: int(f.Int("practice_port", "Practice printer port", 1024, 65535, false)),
		FourEyes:     f.Bool("four_eyes"),
	}
	if f.OK() {
		err := h.svc.SaveSettings(c.Actor(), v)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", settingsData{f, dateOptions()})
}

type reportData struct {
	F      *web.Form
	Report domain.Report
	Kinds  []web.Point
	Export string
}

// period reads from and to dates; the default is the last seven days. The
// end date is included.
func period(c *web.Ctx) (from, to time.Time, f *web.Form) {
	now := time.Now()
	f = web.NewForm(map[string]string{"from": c.Query("from"), "to": c.Query("to")})
	if f.Get("from") == "" {
		f.Values.Set("from", web.FormatDate(now.AddDate(0, 0, -6)))
	}
	if f.Get("to") == "" {
		f.Values.Set("to", web.FormatDate(now))
	}
	from, to = f.Date("from", "From", true), f.Date("to", "To", true)
	if f.OK() && to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
	}
	return from, to.AddDate(0, 0, 1), f
}

func (h *handler) reports(c *web.Ctx) error {
	from, to, f := period(c)
	d := reportData{F: f}
	if !f.OK() {
		return c.RenderInvalid("reports", "Reports", d)
	}
	var err error
	if d.Report, err = h.svc.Report(from, to); err != nil {
		return err
	}
	for _, k := range d.Report.Kinds {
		d.Kinds = append(d.Kinds, web.Point{Label: k.Kind, Value: k.Down.Minutes(), Text: fmt.Sprintf("%s, stops: %d", web.Duration(k.Down), k.N)})
	}
	d.Export = "/reports/stops.csv?" + url.Values{"from": {f.Get("from")}, "to": {f.Get("to")}}.Encode()
	return c.Render("reports", "Reports", d)
}

func (h *handler) stopsCSV(c *web.Ctx) error {
	from, to, f := period(c)
	if !f.OK() {
		return formFault(f)
	}
	r, err := h.svc.Report(from, to)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(r.Stops))
	for _, x := range r.Stops {
		rows = append(rows, []string{x.Station.Code, x.Run.Number, x.Kind, x.Detail, web.FormatDateTime(x.CreatedAt), web.FormatDateTime(x.EndedAt),
			fmt.Sprintf("%.1f", x.Length().Minutes()), x.EndedBy, x.Action})
	}
	return c.CSV("label-stops.csv", []string{"Station", "Run", "Reason", "Detail", "Stopped", "Restarted", "Minutes", "Restarted by", "Action"}, rows)
}
