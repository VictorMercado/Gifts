package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// webManifest makes the site installable ("Add to Home Screen").
func webManifest(w http.ResponseWriter, r *http.Request) {
	// Kept deliberately plain (no ids, purposes or query strings on icon URLs):
	// iOS takes the home-screen icon from here and is picky about the rest.
	icon := func(name, size string) map[string]string {
		return map[string]string{"src": "/static/icons/" + name, "sizes": size, "type": "image/png"}
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(map[string]any{
		"name":             "Gifts",
		"short_name":       "Gifts",
		"description":      "Shared gift lists with live updates.",
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#1b1215",
		"theme_color":      "#d63b5c",
		"icons": []map[string]string{
			icon("icon-192.png", "192x192"),
			icon("icon-512.png", "512x512"),
			icon("icon-1024.png", "1024x1024"),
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

// touchIcon answers the home-screen icon addresses iOS probes on its own,
// whatever size it names: /apple-touch-icon.png, /apple-touch-icon-precomposed.png,
// /apple-touch-icon-240x240.png, /apple-touch-icon-180x180-precomposed.png, ...
// Some iPhones request these instead of the page's <link>, and show a letter
// tile when they 404. The 1024px icon is served; iOS scales it down.
func touchIcon(w http.ResponseWriter, r *http.Request) {
	f := r.PathValue("file")
	if !strings.HasPrefix(f, "apple-touch-icon") || !strings.HasSuffix(f, ".png") {
		http.NotFound(w, r)
		return
	}
	rootIcon("icon-1024.png", "image/png")(w, r)
}
