// Command barcode-print-and-apply-controller prints the right label for each
// unit and checks that it was applied.
package main

import (
	"log"

	"zenvosoft.com/barcode-print-and-apply-controller/internal/domain"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/handlers"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/auth"
	"zenvosoft.com/barcode-print-and-apply-controller/internal/platform/web"
	"zenvosoft.com/barcode-print-and-apply-controller/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:      "Print and Apply Controller",
		Tagline:   "Print the right label for each unit",
		Accent:    "#0e7490",
		Port:      8040,
		RoleNames: map[string]string{auth.Operator: "Line operator", auth.Supervisor: "Labelling lead"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Stations", Path: "/stations", Role: auth.Viewer},
			{Label: "Runs", Path: "/runs", Role: auth.Viewer},
			{Label: "Labels", Path: "/labels", Role: auth.Viewer},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Templates and rules", Path: "/templates", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Practice printer", Path: "/practice", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	app.OnStart(svc.Start)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
