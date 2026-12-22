// Command stability-study-tracker plans long-term product tests, follows every
// sample pull and result, and estimates the shelf life from the trend.
package main

import (
	"log"

	"zenvosoft.com/stability-study-tracker/internal/domain"
	"zenvosoft.com/stability-study-tracker/internal/handlers"
	"zenvosoft.com/stability-study-tracker/internal/platform/auth"
	"zenvosoft.com/stability-study-tracker/internal/platform/web"
	"zenvosoft.com/stability-study-tracker/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Stability Study Tracker",
		Tagline: "Schedule and trend long-term product tests",
		Accent:  "#0e7490",
		Port:    8065,
		RoleNames: map[string]string{
			auth.Viewer:     "Viewer",
			auth.Operator:   "Analyst",
			auth.Supervisor: "Study manager",
		},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Schedule", Path: "/schedule", Role: auth.Viewer},
			{Label: "Studies", Path: "/studies", Role: auth.Viewer},
			{Label: "Shelf life", Path: "/analysis", Role: auth.Viewer},
			{Label: "Results to review", Path: "/review", Role: auth.Operator},
			{Label: "Chambers", Path: "/chambers", Role: auth.Viewer},
			{Label: "Protocols", Path: "/protocols", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Master data", Path: "/setup-data", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
