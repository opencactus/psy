package main

import (
	"context"
	"net/http"
	"strings"

	"psy/pkg/api"
)

// pageTitle keeps the browser title readable when the site name is not
// available, such as in a standalone template test or during a database
// outage.
func pageTitle(title, siteName string) string {
	if siteName == "" {
		return title
	}
	return title + " · " + siteName
}

func (app *App) siteName(ctx context.Context) string {
	if app == nil || app.DB == nil {
		return ""
	}
	var name string
	if err := app.DB.QueryRow(ctx, `SELECT page_title FROM management_homepage WHERE id = true`).Scan(&name); err != nil {
		return ""
	}
	return name
}

func (app *App) emailBrand(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(app.siteName(r.Context()))
	if name == "" {
		http.Error(w, "Organization name unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, api.APIResponse[map[string]string]{Data: map[string]string{"name": name}})
}
