package httpapi

import (
	"embed"
	"net/http"
)

//go:embed demo/*
var demoFiles embed.FS

func registerDemo(mux *http.ServeMux) {
	files := http.FileServerFS(demoFiles)
	mux.HandleFunc("GET /demo/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		files.ServeHTTP(w, r)
	})
}
