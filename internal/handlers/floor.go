package handlers

import (
	"fmt"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/domain"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/web"
)

const stationPage = "/stations/%d"

var (
	modeOptions = []web.Option{
		{Value: domain.ModeTCP, Label: "Controller sends labels to the printer (TCP)"},
		{Value: domain.ModeAPI, Label: "Machine takes labels from the API"},
	}
	dpiOptions   = []web.Option{{Value: "203", Label: "203 dpi (8 dots/mm)"}, {Value: "300", Label: "300 dpi (12 dots/mm)"}, {Value: "600", Label: "600 dpi (24 dots/mm)"}}
	gradeOptions = []web.Option{{Value: "A", Label: "A only"}, {Value: "B", Label: "B or better"}, {Value: "C", Label: "C or better"}, {Value: "D", Label: "D or better"}}
	runStates    = []web.Option{
		{Value: domain.Planned, Label: "Planned"}, {Value: domain.Setup, Label: "Setup"}, {Value: domain.Running, Label: "Running"},
		{Value: domain.Closed, Label: "Closed"}, {Value: domain.Cancelled, Label: "Cancelled"},
	}
	labelStates = []web.Option{
		{Value: domain.Printed, Label: "Printed, not read"}, {Value: domain.Verified, Label: "Read back"}, {Value: domain.Applied, Label: "Applied, no reader"},
		{Value: domain.NoRead, Label: "Unreadable"}, {Value: domain.Mismatch, Label: "Wrong label"}, {Value: domain.Missing, Label: "Missing"},
		{Value: domain.Failed, Label: "Print failed"}, {Value: domain.Void, Label: "Void"},
	}
)

func (h *handler) stations(c *web.Ctx) error {
	list, err := h.svc.Stations(false)
	if err != nil {
		return err
	}
	return c.Render("stations", "Stations", list)
}

func (h *handler) station(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	b, err := h.svc.Board(id)
	if err != nil {
		return err
	}
	return c.Render("station", b.Station.Code, b)
}

type stationData struct {
	F           *web.Form
	Title       string
	Action      string
	ID          int64
	Modes, DPIs []web.Option
	Grades      []web.Option
}

func (h *handler) stationPage(c *web.Ctx, f *web.Form, id int64, invalid bool) error {
	d := stationData{F: f, Title: "Add station", Action: "/stations/new", ID: id, Modes: modeOptions, DPIs: dpiOptions, Grades: gradeOptions}
	if id != 0 {
		d.Title, d.Action = "Edit station", fmt.Sprintf("/stations/%d/edit", id)
	}
	if invalid {
		return c.RenderInvalid("station_form", d.Title, d)
	}
	return c.Render("station_form", d.Title, d)
}

func (h *handler) stationForm(c *web.Ctx) error {
	if c.R.PathValue("id") == "" {
		return h.stationPage(c, web.NewForm(map[string]string{"mode": domain.ModeTCP, "port": "9100", "dpi": "203", "timeout_ms": "2000",
			"check_status": "on", "verify": "on", "max_no_read": "3", "max_waiting": "3"}), 0, false)
	}
	id, err := c.PathID()
	if err != nil {
		return err
	}
	s, err := h.svc.Station(id)
	if err != nil {
		return err
	}
	return h.stationPage(c, web.NewForm(map[string]string{
		"code": s.Code, "name": s.Name, "area": s.Area, "mode": s.Mode, "host": s.Host, "port": whole(s.Port), "dpi": whole(s.DPI),
		"timeout_ms": whole(s.TimeoutMS), "check_status": web.Checked(s.CheckStatus), "verify": web.Checked(s.Verify), "min_grade": s.MinGrade,
		"max_no_read": whole(s.MaxNoRead), "max_waiting": whole(s.MaxWaiting), "active": web.Checked(s.Active),
	}), id, false)
}

func (h *handler) stationSave(c *web.Ctx) error {
	var id int64
	if c.R.PathValue("id") != "" {
		var err error
		if id, err = c.PathID(); err != nil {
			return err
		}
	}
	f := c.Form()
	v := domain.Station{
		Code: f.Text("code", "Code", 20, true), Name: f.Text("name", "Name", 60, false), Area: f.Text("area", "Area", 40, false),
		Mode: f.Choice("mode", "Mode", modeOptions, true), Host: f.Text("host", "Printer address", 100, false),
		Port:        int(f.Int("port", "Port", 1, 65535, false)),
		TimeoutMS:   int(f.Int("timeout_ms", "Time limit", 100, 10000, true)),
		CheckStatus: f.Bool("check_status"), Verify: f.Bool("verify"),
		MinGrade:   f.Choice("min_grade", "Lowest grade", gradeOptions, false),
		MaxNoRead:  int(f.Int("max_no_read", "Unreadable labels in a row", 1, 100, true)),
		MaxWaiting: int(f.Int("max_waiting", "Labels between printer and reader", 1, 50, true)),
		Active:     f.Bool("active"),
	}
	_, _ = fmt.Sscan(f.Choice("dpi", "Resolution", dpiOptions, true), &v.DPI) // empty after a failed choice
	v.ID = id
	if f.OK() {
		saved, err := h.svc.SaveStation(c.Actor(), v)
		if err == nil {
			return c.Redirect(fmt.Sprintf(stationPage, saved), "ok", "Station saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.stationPage(c, f, id, true)
}

func (h *handler) stationCheck(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	problem, err := h.svc.ReadPrinter(id)
	if err != nil {
		return err
	}
	if problem != "" {
		return c.Redirect(fmt.Sprintf(stationPage, id), "error", problem)
	}
	return c.Redirect(fmt.Sprintf(stationPage, id), "ok", "The printer answers and is ready.")
}

func (h *handler) first(c *web.Ctx) error {
	return act(c, func(id int64) error { _, err := h.svc.PrintSample(actor(c), id); return err }, stationPage,
		"First label printed. Compare it with the product, then scan it.")
}

func (h *handler) release(c *web.Ctx) error {
	scan, err := text(c, "scan", "Scan", 200)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.ReleaseFirst(actor(c), id, scan) }, stationPage, "First label released. The line can run.")
}

func (h *handler) print(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	ref := f.Text("ref", "Unit number", 60, false)
	if !f.OK() {
		return formFault(f)
	}
	p, err := h.svc.Print(actor(c), id, ref)
	if err != nil {
		return err
	}
	if p.Repeated {
		return c.Redirect(fmt.Sprintf(stationPage, id), "ok", "Unit "+ref+" already has label "+p.Label.Name()+". Nothing was printed.")
	}
	return c.Redirect(fmt.Sprintf(stationPage, id), "ok", "Printed "+p.Label.Name()+".")
}

func (h *handler) scan(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	scan, grade := f.Text("scan", "Scan", 200, false), f.Text("grade", "Grade", 1, false)
	if !f.OK() {
		return formFault(f)
	}
	v, err := h.svc.Scan(actor(c), id, scan, grade)
	if err != nil {
		return err
	}
	if v.Reject {
		return c.Redirect(fmt.Sprintf(stationPage, id), "error", "Reject the unit. "+v.Message)
	}
	return c.Redirect(fmt.Sprintf(stationPage, id), "ok", v.Message)
}

func (h *handler) stop(c *web.Ctx) error {
	why, err := text(c, "reason", "Reason", 200)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.StopStation(c.Actor(), id, why) }, stationPage, "The station prints no more labels.")
}

func (h *handler) restart(c *web.Ctx) error {
	action, err := text(c, "action", "What was done", 200)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.Restart(actor(c), id, action) }, stationPage, "The station prints again.")
}

type runsData struct {
	Runs                 []domain.RunRow
	Pager                web.Pager
	Q, Status, StationID string
	States               []web.Option
	Stations             []web.Option
}

func (h *handler) stationOptions(activeOnly bool) ([]web.Option, error) {
	list, err := h.svc.Stations(activeOnly)
	if err != nil {
		return nil, err
	}
	var out []web.Option
	for _, s := range list {
		out = append(out, web.Option{Value: web.IDString(s.ID), Label: s.Label()})
	}
	return out, nil
}

func (h *handler) productOptions(activeOnly bool) ([]web.Option, error) {
	list, err := h.svc.Products("", activeOnly)
	if err != nil {
		return nil, err
	}
	var out []web.Option
	for _, p := range list {
		out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Label()})
	}
	return out, nil
}

func (h *handler) runs(c *web.Ctx) error {
	d := runsData{Q: c.Query("q"), Status: c.Query("status"), StationID: c.Query("station"), States: runStates}
	list, err := h.svc.Runs(d.Q, d.Status, queryID(c, "station"))
	if err != nil {
		return err
	}
	if d.Stations, err = h.stationOptions(false); err != nil {
		return err
	}
	d.Runs, d.Pager = web.Paginate(c, list, 25)
	return c.Render("runs", "Runs", d)
}

func (h *handler) run(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Run(id)
	if err != nil {
		return err
	}
	return c.Render("run", "Run "+v.Number, v)
}

type runFormData struct {
	F                  *web.Form
	Title, Back        string
	Stations, Products []web.Option
}

func (h *handler) runPage(c *web.Ctx, f *web.Form, id int64, invalid bool) error {
	d := runFormData{F: f, Title: "Plan run", Back: "/runs"}
	if id != 0 {
		d.Title, d.Back = "Edit run", fmt.Sprintf("/runs/%d", id)
	}
	var err error
	if d.Stations, err = h.stationOptions(true); err != nil {
		return err
	}
	if d.Products, err = h.productOptions(true); err != nil {
		return err
	}
	if invalid {
		return c.RenderInvalid("run_form", d.Title, d)
	}
	return c.Render("run_form", d.Title, d)
}

func (h *handler) runForm(c *web.Ctx) error {
	if c.R.PathValue("id") == "" {
		return h.runPage(c, web.NewForm(map[string]string{"station_id": c.Query("station"), "produced": web.FormatDate(time.Now())}), 0, false)
	}
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, err := h.svc.Run(id)
	if err != nil {
		return err
	}
	return h.runPage(c, web.NewForm(map[string]string{
		"number": r.Number, "station_id": web.IDString(r.StationID), "product_id": web.IDString(r.ProductID), "customer": r.Customer, "order": r.Order,
		"lot": r.Lot, "produced": web.FormatDate(r.Produced), "expires": web.FormatDate(r.Expires), "quantity": whole(r.Quantity),
	}), id, false)
}

func (h *handler) runSave(c *web.Ctx) error {
	var id int64
	if c.R.PathValue("id") != "" {
		var err error
		if id, err = c.PathID(); err != nil {
			return err
		}
	}
	f := c.Form()
	r := domain.Run{
		Number: f.Text("number", "Run number", 20, false), StationID: f.ID("station_id", "Station", true), ProductID: f.ID("product_id", "Product", true),
		Customer: f.Text("customer", "Customer", 60, false), Order: f.Text("order", "Order number", 30, false), Lot: f.Text("lot", "Lot", 20, true),
		Produced: f.Date("produced", "Production date", true), Expires: f.Date("expires", "Expiry date", false),
		Quantity: int(f.Int("quantity", "Quantity", 1, 1e7, true)),
	}
	r.ID = id
	if f.OK() {
		saved, err := h.svc.SaveRun(c.Actor(), r)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/runs/%d", saved), "ok", "Run saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.runPage(c, f, id, true)
}

func (h *handler) runLoad(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.LoadRun(c.Actor(), id); err != nil {
		return err
	}
	r, err := h.svc.Run(id)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf(stationPage, r.StationID), "ok", "Run "+r.Number+" is loaded. Print a first label and check it.")
}

func (h *handler) runUnload(c *web.Ctx) error {
	return act(c, func(id int64) error { return h.svc.UnloadRun(c.Actor(), id) }, "/runs/%d", "The run is planned again and the station is free.")
}

func (h *handler) runCancel(c *web.Ctx) error {
	return act(c, func(id int64) error { return h.svc.CancelRun(c.Actor(), id) }, "/runs/%d", "Run cancelled.")
}

func (h *handler) runQuantity(c *web.Ctx) error {
	f := c.Form()
	n := f.Int("quantity", "Quantity", 1, 1e7, true)
	if !f.OK() {
		return formFault(f)
	}
	return act(c, func(id int64) error { return h.svc.SetQuantity(c.Actor(), id, int(n)) }, "/runs/%d", "Quantity changed.")
}

func (h *handler) runVoidOpen(c *web.Ctx) error {
	why, err := text(c, "reason", "Reason", 200)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { _, err := h.svc.VoidOpen(actor(c), id, why); return err }, "/runs/%d", "The open labels are void.")
}

func (h *handler) runClose(c *web.Ctx) error {
	f := c.Form()
	note := f.Text("note", "Note", 200, false)
	if !f.OK() {
		return formFault(f)
	}
	return act(c, func(id int64) error { return h.svc.CloseRun(actor(c), id, note) }, "/runs/%d", "Run closed. Every label is accounted for.")
}

type labelsData struct {
	Labels []domain.LabelRow
	Pager  web.Pager
	Filter domain.LabelFilter
	States []web.Option
	Export string
}

func labelFilter(c *web.Ctx) domain.LabelFilter {
	return domain.LabelFilter{Search: c.Query("q"), Status: c.Query("status"), RunID: queryID(c, "run")}
}

func (h *handler) labels(c *web.Ctx) error {
	f := labelFilter(c)
	list, err := h.svc.Labels(f)
	if err != nil {
		return err
	}
	if len(list) == 1 && f.Search != "" && f.Status == "" {
		return c.Redirect(fmt.Sprintf("/labels/%d", list[0].ID), "", "")
	}
	d := labelsData{Filter: f, States: labelStates, Export: "/labels.csv?" + c.R.URL.Query().Encode()}
	d.Labels, d.Pager = web.Paginate(c, list, 50)
	return c.Render("labels", "Labels", d)
}

func (h *handler) labelsCSV(c *web.Ctx) error {
	list, err := h.svc.Labels(labelFilter(c))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, l := range list {
		rows = append(rows, []string{l.Run.Number, whole(l.Seq), l.SSCC, l.Serial, l.UnitRef, l.Run.Copy.Code, l.Run.Copy.GTIN, l.Run.Lot, l.Run.Customer, l.Run.Order,
			l.Station.Code, l.Status, web.FormatDateTime(l.PrintedAt), web.FormatDateTime(l.ScanAt), l.Grade, l.Problem})
	}
	return c.CSV("labels.csv", []string{"Run", "Position", "SSCC", "Serial", "Unit", "Product", "GTIN", "Lot", "Customer", "Order", "Station", "Status", "Printed", "Read", "Grade", "Remark"}, rows)
}

func (h *handler) label(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Label(id)
	if err != nil {
		return err
	}
	return c.Render("label", "Label "+v.Name(), v)
}

func (h *handler) labelScan(c *web.Ctx) error {
	scan, err := text(c, "scan", "Scan", 200)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.ScanByHand(actor(c), id, scan) }, "/labels/%d", "The label is right.")
}

func (h *handler) labelReplace(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	why, err := text(c, "reason", "Reason", 200)
	if err != nil {
		return err
	}
	p, err := h.svc.Replace(actor(c), id, why)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/labels/%d", p.Label.ID), "ok", "New label printed. Put it on the unit, destroy the old one and scan the new one here.")
}

func (h *handler) labelVoid(c *web.Ctx) error {
	why, err := text(c, "reason", "Reason", 200)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.VoidLabel(actor(c), id, why) }, "/labels/%d", "The label is void.")
}
