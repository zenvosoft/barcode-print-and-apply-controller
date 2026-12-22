package handlers

import (
	"fmt"
	"strings"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/domain"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/web"
)

type productsData struct {
	Products []domain.Product
	Pager    web.Pager
	Q        string
}

func (h *handler) products(c *web.Ctx) error {
	d := productsData{Q: c.Query("q")}
	list, err := h.svc.Products(d.Q, false)
	if err != nil {
		return err
	}
	d.Products, d.Pager = web.Paginate(c, list, 25)
	return c.Render("products", "Products", d)
}

type productData struct {
	F     *web.Form
	Title string
	ID    int64
	Next  int64
}

func (h *handler) productPage(c *web.Ctx, f *web.Form, p domain.Product, invalid bool) error {
	d := productData{F: f, Title: "Add product", ID: p.ID, Next: p.NextSerial}
	if p.ID != 0 {
		d.Title = "Edit product"
	}
	if invalid {
		return c.RenderInvalid("product_form", d.Title, d)
	}
	return c.Render("product_form", d.Title, d)
}

// pathProduct loads the product in the path; the zero value on the new page.
func (h *handler) pathProduct(c *web.Ctx) (domain.Product, error) {
	if c.R.PathValue("id") == "" {
		return domain.Product{}, nil
	}
	id, err := c.PathID()
	if err != nil {
		return domain.Product{}, err
	}
	return h.svc.Product(id)
}

func (h *handler) productForm(c *web.Ctx) error {
	p, err := h.pathProduct(c)
	if err != nil {
		return err
	}
	return h.productPage(c, web.NewForm(map[string]string{
		"code": p.Code, "description": p.Description, "gtin": p.GTIN, "pack_qty": whole(p.PackQty), "net_kg": number(p.NetKg),
		"shelf_days": whole(p.ShelfDays), "serial_prefix": p.SerialPrefix, "active": web.Checked(p.Active),
	}), p, false)
}

func (h *handler) productSave(c *web.Ctx) error {
	old, err := h.pathProduct(c)
	if err != nil {
		return err
	}
	f := c.Form()
	p := domain.Product{
		Code: f.Text("code", "Code", 30, true), Description: f.Text("description", "Description", 80, true), GTIN: f.Text("gtin", "GTIN", 14, false),
		PackQty: int(f.Int("pack_qty", "Pieces in the unit", 0, 99999999, false)), NetKg: f.Float("net_kg", "Net weight", 0, 999.999, false),
		ShelfDays: int(f.Int("shelf_days", "Shelf life", 0, 36500, false)), SerialPrefix: f.Text("serial_prefix", "Serial prefix", 10, false), Active: f.Bool("active"),
	}
	p.ID = old.ID
	if f.OK() {
		_, err := h.svc.SaveProduct(c.Actor(), p)
		if err == nil {
			return c.Redirect("/products", "ok", "Product "+p.Code+" saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.productPage(c, f, old, true)
}

func (h *handler) productImportForm(c *web.Ctx) error {
	return c.Render("product_import", "Import products", web.NewForm(nil))
}

func (h *handler) productImport(c *web.Ctx) error {
	f := c.Form()
	list := f.Get("text")
	if raw, err := c.Upload("file"); err == nil && len(raw) > 0 {
		list = string(raw)
	}
	if list == "" {
		f.Fail("text", "Choose a file or paste the list.")
	}
	if f.OK() {
		added, changed, err := h.svc.ImportProducts(c.Actor(), list)
		if err == nil {
			return c.Redirect("/products", "ok", fmt.Sprintf("%d products added, %d changed.", added, changed))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("product_import", "Import products", f)
}

type templatesData struct {
	Templates []domain.Template
	Rules     []domain.RuleRow
	Products  []web.Option
	Names     []web.Option
	F         *web.Form
}

func (h *handler) templates(c *web.Ctx) error {
	return h.templatesPage(c, web.NewForm(nil), false)
}

func (h *handler) templatesPage(c *web.Ctx, f *web.Form, invalid bool) error {
	d := templatesData{F: f}
	var err error
	if d.Templates, err = h.svc.Templates(""); err != nil {
		return err
	}
	last := ""
	for _, t := range d.Templates {
		if !strings.EqualFold(t.Name, last) {
			d.Names = append(d.Names, web.Option{Value: t.Name, Label: t.Name})
		}
		last = t.Name
	}
	if d.Rules, err = h.svc.Rules(); err != nil {
		return err
	}
	if d.Products, err = h.productOptions(true); err != nil {
		return err
	}
	if invalid {
		return c.RenderInvalid("templates", "Templates and rules", d)
	}
	return c.Render("templates", "Templates and rules", d)
}

func (h *handler) template(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Template(id)
	if err != nil {
		return err
	}
	return c.Render("template", v.Template.Label(), v)
}

type templateData struct {
	F      *web.Form
	Title  string
	Back   string
	Named  bool // the name is fixed
	DPIs   []web.Option
	Fields []domain.Placeholder
}

func (h *handler) templatePage(c *web.Ctx, f *web.Form, d templateData, invalid bool) error {
	d.F, d.DPIs, d.Fields = f, dpiOptions, domain.Placeholders
	if invalid {
		return c.RenderInvalid("template_form", d.Title, d)
	}
	return c.Render("template_form", d.Title, d)
}

// starter is a 4 x 3 inch case label for a 203 dpi printer.
const starter = `^XA
^CI28^PW812^LL609^LH0,0
^FO40,30^A0N,44,44^FD{description}^FS
^FO40,90^A0N,30,30^FDProduct {product}^FS
^FO40,130^A0N,30,30^FDLot {lot}^FS
^FO420,130^A0N,30,30^FDExpires {expires}^FS
^FO40,175^GB732,3,3^FS
^FO60,200^BY2^BCN,140,N,N,N,N^FD{gs1:01,17,10}^FS
^FO60,350^A0N,26,26^FD{hri:01,17,10}^FS
^FO60,400^BY2^BCN,140,N,N,N,N^FD{gs1:00}^FS
^FO60,550^A0N,26,26^FD{hri:00}^FS
^XZ`

func templateValues(t domain.Template) map[string]string {
	return map[string]string{"name": t.Name, "width_mm": number(t.WidthMM), "height_mm": number(t.HeightMM), "dpi": whole(t.DPI), "body": t.Body, "change": t.Change}
}

func (h *handler) templateForm(c *web.Ctx) error {
	if c.R.PathValue("id") != "" {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		v, err := h.svc.Template(id)
		if err != nil {
			return err
		}
		return h.templatePage(c, web.NewForm(templateValues(v.Template)), templateData{Title: "Edit " + v.Template.Label(), Back: fmt.Sprintf("/templates/%d", id), Named: true}, false)
	}
	if from := queryID(c, "from"); from != 0 {
		v, err := h.svc.Template(from)
		if err != nil {
			return err
		}
		values := templateValues(v.Template)
		values["change"] = ""
		return h.templatePage(c, web.NewForm(values), templateData{Title: "New version of " + v.Template.Name, Back: fmt.Sprintf("/templates/%d", from), Named: true}, false)
	}
	return h.templatePage(c, web.NewForm(map[string]string{"width_mm": "101.6", "height_mm": "76.2", "dpi": "203", "body": starter}), templateData{Title: "New template", Back: "/templates"}, false)
}

func (h *handler) templateSave(c *web.Ctx) error {
	d := templateData{Title: "New template", Back: "/templates"}
	var id int64
	if c.R.PathValue("id") != "" {
		var err error
		if id, err = c.PathID(); err != nil {
			return err
		}
		d = templateData{Title: "Edit template", Back: fmt.Sprintf("/templates/%d", id), Named: true}
	}
	f := c.Form()
	t := domain.Template{
		Name: f.Text("name", "Name", 40, true), WidthMM: f.Float("width_mm", "Width", 10, 300, true), HeightMM: f.Float("height_mm", "Height", 5, 600, true),
		Body: f.Text("body", "ZPL", 20000, true), Change: f.Text("change", "What is new", 200, false),
	}
	_, _ = fmt.Sscan(f.Choice("dpi", "Resolution", dpiOptions, true), &t.DPI) // empty after a failed choice
	t.ID = id
	if f.OK() {
		saved, err := h.svc.SaveTemplate(c.Actor(), t)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/templates/%d", saved), "ok", "Draft saved. Check the preview, then have it approved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.templatePage(c, f, d, true)
}

func (h *handler) templateApprove(c *web.Ctx) error {
	return act(c, func(id int64) error { return h.svc.ApproveTemplate(c.Actor(), id) }, "/templates/%d", "Approved. Runs loaded from now on use this version.")
}

func (h *handler) templateWithdraw(c *web.Ctx) error {
	return act(c, func(id int64) error { return h.svc.WithdrawTemplate(c.Actor(), id) }, "/templates/%d", "The version is out of use.")
}

func (h *handler) ruleAdd(c *web.Ctx) error {
	f := c.Form()
	r := domain.Rule{ProductID: f.ID("product_id", "Product", false), Customer: f.Text("customer", "Customer", 60, false), Template: f.Text("template", "Template", 40, true)}
	if f.OK() {
		err := h.svc.AddRule(c.Actor(), r)
		if err == nil {
			return c.Redirect("/templates", "ok", "Rule added.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.templatesPage(c, f, true)
}

func (h *handler) ruleDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.DeleteRule(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/templates", "ok", "Rule deleted.")
}
