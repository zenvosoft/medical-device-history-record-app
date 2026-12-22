// Command medical-device-history-record-app collects the production record of
// each medical device: steps, results, component lots, labels and release.
package main

import (
	"log"
	"os"

	"zenvosoft.com/medical-device-history-record-app/internal/domain"
	"zenvosoft.com/medical-device-history-record-app/internal/handlers"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/auth"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/web"
	"zenvosoft.com/medical-device-history-record-app/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Medical Device History Record App",
		Tagline: "How this device was made, by whom, and with which parts",
		Accent:  "#9d174d",
		Port:    8090,
		RoleNames: map[string]string{
			auth.Viewer:     "Reader",
			auth.Operator:   "Production",
			auth.Supervisor: "Quality",
		},
		Nav: []web.NavItem{
			{Label: "Overview", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Records", Path: "/orders", Role: auth.Viewer},
			{Label: "Nonconformances", Path: "/ncs", Role: auth.Viewer},
			{Label: "Trace", Path: "/trace", Role: auth.Viewer},
			{Label: "Shipments", Path: "/shipments", Role: auth.Viewer},
			{Label: "Component lots", Path: "/lots", Role: auth.Viewer},
			{Label: "Equipment", Path: "/equipment", Role: auth.Viewer},
			{Label: "Devices", Path: "/devices", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "data"
	}
	svc, err := domain.New(app.DB, app.Audit, dir)
	if err != nil {
		log.Fatal(err)
	}
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
