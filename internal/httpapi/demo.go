package httpapi

import (
	"embed"
	"html/template"
	"net/http"
)

//go:embed demo/*
var demoFiles embed.FS

var demoIndex = template.Must(template.ParseFS(demoFiles, "demo/index.html"))

func demoHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
}

func (a *API) registerDemo(mux *http.ServeMux) {
	mux.HandleFunc("GET /demo/{$}", func(w http.ResponseWriter, _ *http.Request) {
		demoHeaders(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = demoIndex.Execute(w, a.demoTable != nil)
	})
	if a.demoTable != nil {
		mux.HandleFunc("GET /demo/database", a.normal(a.demoDatabase))
	}
	files := http.FileServerFS(demoFiles)
	mux.HandleFunc("GET /demo/", func(w http.ResponseWriter, r *http.Request) {
		demoHeaders(w)
		switch r.URL.Path {
		case "/demo/app.js", "/demo/style.css", "/demo/index.html":
			files.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}
