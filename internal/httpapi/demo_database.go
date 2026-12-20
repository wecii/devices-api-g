package httpapi

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strconv"
)

type demoTableReader func(context.Context, string, int, int64) ([]string, [][]*string, error)

var databasePage = template.Must(template.ParseFS(demoFiles, "demo/database.gohtml"))

func (a *API) WithDatabaseDemo(read demoTableReader) *API {
	a.demoTable = read
	return a
}

func (a *API) demoDatabase(w http.ResponseWriter, r *http.Request) {
	demoHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	table := r.URL.Query().Get("table")
	if table == "" {
		table = "devices"
	}
	if table != "devices" && table != "brands" {
		http.NotFound(w, r)
		return
	}
	const pageSize = 25
	var page int64 = 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.ParseInt(raw, 10, 32)
		if err != nil || page < 1 {
			http.Error(w, "Invalid page number.", http.StatusBadRequest)
			return
		}
	}
	columns, rows, err := a.demoTable(r.Context(), table, pageSize+1, (page-1)*pageSize)
	if err != nil {
		a.logger.ErrorContext(r.Context(), "Could not read demo database table", "table", table, "error_type", errorType(err))
		http.Error(w, "Could not load database records.", http.StatusServiceUnavailable)
		return
	}

	var next int64
	if len(rows) > pageSize {
		next = page + 1
		rows = rows[:pageSize]
	}
	data := struct {
		Table                string
		Columns              []string
		Rows                 [][]*string
		Page, Previous, Next int64
	}{Table: table, Columns: columns, Rows: rows, Page: page, Previous: page - 1, Next: next}

	var body bytes.Buffer
	if err := databasePage.Execute(&body, data); err != nil {
		http.Error(w, "Could not render database records.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = body.WriteTo(w)
}
