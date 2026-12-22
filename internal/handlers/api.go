package handlers

import (
	"net/http"
	"strings"
	"time"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/domain"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/gs1"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/auth"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/fault"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("GET /api/v1/stations/{code}", auth.Viewer, h.apiStation)
	app.API("POST /api/v1/stations/{code}/print", auth.Operator, h.apiPrint)
	app.API("POST /api/v1/stations/{code}/scan", auth.Operator, h.apiScan)
	app.API("POST /api/v1/stations/{code}/stop", auth.Operator, h.apiStop)
	app.API("POST /api/v1/runs", auth.Operator, h.apiRunCreate)
	app.API("GET /api/v1/runs/{number}", auth.Viewer, h.apiRun)
	app.API("GET /api/v1/labels", auth.Viewer, h.apiLabels)
}

type apiLabel struct {
	ID        int64      `json:"id"`
	Run       string     `json:"run,omitempty"`
	Position  int        `json:"position"`
	SSCC      string     `json:"sscc,omitempty"`
	Serial    string     `json:"serial,omitempty"`
	Unit      string     `json:"unit,omitempty"`
	Status    string     `json:"status"`
	Barcodes  []string   `json:"barcodes"`
	PrintedAt *time.Time `json:"printed_at,omitempty"`
	ReadAt    *time.Time `json:"read_at,omitempty"`
}

func labelJSON(l domain.Label, run string) apiLabel {
	out := apiLabel{ID: l.ID, Run: run, Position: l.Seq, SSCC: l.SSCC, Serial: l.Serial, Unit: l.UnitRef, Status: l.Status, Barcodes: []string{}}
	for _, c := range l.Codes {
		if e, err := gs1.Parse(c); err == nil {
			out.Barcodes = append(out.Barcodes, gs1.Readable(e))
		}
	}
	if !l.PrintedAt.IsZero() {
		out.PrintedAt = &l.PrintedAt
	}
	if !l.ScanAt.IsZero() {
		out.ReadAt = &l.ScanAt
	}
	return out
}

func (h *handler) apiBoard(c *web.Ctx) (domain.Board, error) {
	st, err := h.svc.StationByCode(c.R.PathValue("code"))
	if err != nil {
		return domain.Board{}, err
	}
	return h.svc.Board(st.ID)
}

func (h *handler) apiStation(c *web.Ctx) error {
	b, err := h.apiBoard(c)
	if err != nil {
		return err
	}
	out := map[string]any{"station": b.Station.Code, "state": b.State(), "may_print": b.Loaded && b.Station.StopID == 0 && b.Run.Status == domain.Running && b.Run.Count.Taken() < b.Run.Quantity,
		"printer_problem": b.Station.Problem}
	if b.Station.StopID != 0 {
		out["stop"] = map[string]any{"reason": b.Stop.Kind, "detail": b.Stop.Detail, "since": b.Stop.CreatedAt}
	}
	if b.Loaded {
		out["run"] = runJSON(b.Run)
	}
	return c.JSON(http.StatusOK, out)
}

func runJSON(r domain.RunRow) map[string]any {
	n := r.Count
	return map[string]any{"number": r.Number, "status": r.Status, "product": r.Product.Code, "lot": r.Lot, "customer": r.Customer, "order": r.Order,
		"quantity": r.Quantity, "good": n.Good, "waiting": n.Waiting, "rejected": n.Rejected, "missing": n.Missing, "void": n.Void, "to_settle": n.Open}
}

// apiPrint is the call of the line controller when a unit arrives. With
// "unit" it is safe to repeat.
func (h *handler) apiPrint(c *web.Ctx) error {
	var in struct {
		Unit string `json:"unit"`
	}
	if c.R.ContentLength != 0 {
		if err := c.ReadJSON(&in); err != nil {
			return err
		}
	}
	if len([]rune(in.Unit)) > 60 {
		return fault.Invalid("unit", "The unit number is longer than 60 characters.")
	}
	st, err := h.svc.StationByCode(c.R.PathValue("code"))
	if err != nil {
		return err
	}
	p, err := h.svc.Print(actor(c), st.ID, in.Unit)
	if err != nil {
		return err
	}
	out := map[string]any{"label": labelJSON(p.Label, ""), "repeated": p.Repeated}
	if st.Mode == domain.ModeAPI {
		out["zpl"] = p.ZPL
	}
	status := http.StatusCreated
	if p.Repeated {
		status = http.StatusOK
	}
	return c.JSON(status, out)
}

// apiScan is the call of the reader. A rejected unit is a normal answer, not
// an error, so the status is 200.
func (h *handler) apiScan(c *web.Ctx) error {
	var in struct {
		Data  string `json:"data"`
		Grade string `json:"grade"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len(in.Data) > 200 {
		return fault.Invalid("data", "The scan is longer than 200 characters.")
	}
	st, err := h.svc.StationByCode(c.R.PathValue("code"))
	if err != nil {
		return err
	}
	v, err := h.svc.Scan(actor(c), st.ID, in.Data, in.Grade)
	if err != nil {
		return err
	}
	out := map[string]any{"result": v.Result, "reject": v.Reject, "stopped": v.Stopped, "message": v.Message}
	if v.Label.ID != 0 {
		out["label"] = labelJSON(v.Label, "")
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiStop(c *web.Ctx) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" || len([]rune(in.Reason)) > 200 {
		return fault.Invalid("reason", "Give a reason of at most 200 characters.")
	}
	st, err := h.svc.StationByCode(c.R.PathValue("code"))
	if err != nil {
		return err
	}
	if err := h.svc.StopStation(c.Actor(), st.ID, in.Reason); err != nil {
		return err
	}
	return h.apiStation(c)
}

// apiRunCreate lets a planning system hand over runs. The first label is
// still checked by a person at the station.
func (h *handler) apiRunCreate(c *web.Ctx) error {
	var in struct {
		Number   string `json:"number"`
		Station  string `json:"station"`
		Product  string `json:"product"`
		Customer string `json:"customer"`
		Order    string `json:"order"`
		Lot      string `json:"lot"`
		Produced string `json:"produced"`
		Expires  string `json:"expires"`
		Quantity int    `json:"quantity"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len([]rune(in.Number)) > 20 || len([]rune(in.Customer)) > 60 {
		return fault.Invalid("", "The run number has at most 20 and the customer at most 60 characters.")
	}
	if in.Lot == "" {
		return fault.Invalid("lot", "A lot is required.")
	}
	st, err := h.svc.StationByCode(in.Station)
	if err != nil {
		return fault.Invalid("station", "There is no station %q.", in.Station)
	}
	list, err := h.svc.Products("", true)
	if err != nil {
		return err
	}
	r := domain.Run{Number: strings.TrimSpace(in.Number), StationID: st.ID, Customer: strings.TrimSpace(in.Customer), Order: in.Order, Lot: in.Lot, Quantity: in.Quantity}
	for _, p := range list {
		if strings.EqualFold(p.Code, strings.TrimSpace(in.Product)) {
			r.ProductID = p.ID
		}
	}
	if r.ProductID == 0 {
		return fault.Invalid("product", "There is no product %q in use.", in.Product)
	}
	if r.Produced, err = time.ParseInLocation("2006-01-02", in.Produced, time.Local); err != nil {
		return fault.Invalid("produced", "produced must be a date such as 2026-01-31.")
	}
	if in.Expires != "" {
		if r.Expires, err = time.ParseInLocation("2006-01-02", in.Expires, time.Local); err != nil {
			return fault.Invalid("expires", "expires must be a date such as 2026-01-31.")
		}
	}
	id, err := h.svc.SaveRun(c.Actor(), r)
	if err != nil {
		return err
	}
	v, err := h.svc.Run(id)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, runJSON(v.RunRow))
}

func (h *handler) apiRun(c *web.Ctx) error {
	number := c.R.PathValue("number")
	list, err := h.svc.Runs(number, "", 0)
	if err != nil {
		return err
	}
	for _, r := range list {
		if strings.EqualFold(r.Number, number) {
			return c.JSON(http.StatusOK, runJSON(r))
		}
	}
	return c.JSON(http.StatusNotFound, map[string]string{"error": "There is no run " + number + "."})
}

// apiLabels finds labels by number, unit, lot or a complete scan.
func (h *handler) apiLabels(c *web.Ctx) error {
	q := c.Query("q")
	if q == "" {
		return fault.Invalid("q", "Give q: an SSCC, serial number, unit number, lot or scan.")
	}
	list, err := h.svc.Labels(domain.LabelFilter{Search: q, Status: c.Query("status")})
	if err != nil {
		return err
	}
	total := len(list)
	if total > 500 {
		list = list[:500]
	}
	out := make([]apiLabel, 0, len(list))
	for _, l := range list {
		out = append(out, labelJSON(l.Label, l.Run.Number))
	}
	return c.JSON(http.StatusOK, map[string]any{"total": total, "labels": out})
}
