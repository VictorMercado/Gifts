package main

import (
	"encoding/json"
	"net/http"
)

// webManifest makes the site installable ("Add to Home Screen").
func webManifest(w http.ResponseWriter, r *http.Request) {
	icon := func(name, size, purpose string) map[string]string {
		return map[string]string{"src": assetURL(name), "sizes": size, "type": "image/png", "purpose": purpose}
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(map[string]any{
		"id":               "/",
		"name":             "Gifts",
		"short_name":       "Gifts",
		"description":      "Shared gift lists with live updates.",
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"orientation":      "portrait",
		"background_color": "#1b1215",
		"theme_color":      "#d63b5c",
		"icons": []map[string]string{
			icon("icons/icon-192.png", "192x192", "any"),
			icon("icons/icon-512.png", "512x512", "any"),
			icon("icons/icon-512.png", "512x512", "maskable"),
		},
	})
}

// serviceWorker is served from the root so its scope covers the whole site.
// It is never cached by the browser, so updates take effect on next visit.
func serviceWorker(w http.ResponseWriter, r *http.Request) {
	data, err := staticFS.ReadFile("static/sw.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(data)
}

// rootIcon serves an embedded icon at the fixed addresses iOS and browsers
// probe on their own (/apple-touch-icon.png, /favicon.ico), so a home-screen
// icon still appears even when the page's <link> tags were never read.
func rootIcon(file, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := staticFS.ReadFile("static/icons/" + file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Write(data)
	}
}
