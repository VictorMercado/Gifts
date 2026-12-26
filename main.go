package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

type App struct {
	store     *Store
	broker    *Broker
	pages     map[string]*template.Template
	uploadDir string
	now       func() time.Time
	admin     adminAuth
}

func main() {
	addr := flag.String("addr", envOr("ADDR", ":8080"), "listen address")
	dataDir := flag.String("data", envOr("DATA_DIR", "data"), "directory for the database and uploads")
	scrapeURL := flag.String("scrape", "", "debug: scrape one product URL, print the result and exit")
	flag.Parse()

	if *scrapeURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		p, err := Scrape(ctx, *scrapeURL)
		fmt.Printf("product: %+v\nerror:   %v\n", p, err)
		return
	}

	uploads := filepath.Join(*dataDir, "uploads")
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		log.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(*dataDir, "gifts.db"))
	if err != nil {
		log.Fatal(err)
	}
	app := &App{store: store, broker: NewBroker(), uploadDir: uploads, now: time.Now}
	app.pages = mustParseTemplates()
	app.initAdmin(*addr)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           logRequests(app.routes()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: SSE streams are long-lived.
	}
	log.Printf("🎁 Gifts listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", cacheFor(365*24*time.Hour, http.StripPrefix("/static/", http.FileServerFS(static))))
	mux.Handle("GET /uploads/", cacheFor(30*24*time.Hour, http.StripPrefix("/uploads/", noListing(http.FileServer(http.Dir(a.uploadDir))))))

	mux.HandleFunc("GET /manifest.webmanifest", webManifest)
	mux.HandleFunc("GET /sw.js", serviceWorker)
	mux.HandleFunc("GET /{file}", touchIcon) // /apple-touch-icon*.png in any size iOS asks for
	mux.HandleFunc("GET /favicon.ico", rootIcon("icon-192.png", "image/png"))
	mux.HandleFunc("GET /apple-touch-icon.png", rootIcon("icon-1024.png", "image/png"))
	mux.HandleFunc("GET /{$}", a.home)
	mux.HandleFunc("POST /events", a.createEvent)
	mux.HandleFunc("GET /join", a.join)
	mux.HandleFunc("GET /mode", a.setMode)
	mux.HandleFunc("GET /themes", a.themeGallery)

	mux.HandleFunc("GET /admin", a.adminHome)
	mux.HandleFunc("GET /admin/setup", a.adminSetupPage)
	mux.HandleFunc("POST /admin/setup", a.adminSetup)
	mux.HandleFunc("POST /admin/login", a.adminLogin)
	mux.HandleFunc("POST /admin/logout", a.adminLogout)
	mux.HandleFunc("POST /admin/ai", a.adminSaveAI)
	mux.HandleFunc("POST /admin/ai/test", a.adminTestAI)
	mux.HandleFunc("POST /admin/password", a.adminChangePassword)

	mux.HandleFunc("GET /e/{eid}", a.eventPage)
	mux.HandleFunc("GET /e/{eid}/people", a.peopleFragment)
	mux.HandleFunc("GET /e/{eid}/stream", a.stream)
	mux.HandleFunc("GET /e/{eid}/chat", a.chatPage)
	mux.HandleFunc("GET /e/{eid}/chat/messages", a.chatFragment)
	mux.HandleFunc("POST /e/{eid}/chat", a.postMessage)
	mux.HandleFunc("GET /e/{eid}/draw", a.drawPage)
	mux.HandleFunc("GET /e/{eid}/draw/room", a.drawFragment)
	mux.HandleFunc("POST /e/{eid}/draw/{action}", a.drawAction)
	mux.HandleFunc("GET /e/{eid}/host", a.claimHost)
	mux.HandleFunc("POST /e/{eid}/people", a.addPeople)
	mux.HandleFunc("POST /e/{eid}/people/{pid}/delete", a.deletePerson)
	mux.HandleFunc("POST /e/{eid}/settings", a.updateEvent)
	mux.HandleFunc("POST /e/{eid}/delete", a.deleteEvent)
	mux.HandleFunc("POST /e/{eid}/me", a.pickMe)
	mux.HandleFunc("POST /e/{eid}/switch", a.switchPerson)

	mux.HandleFunc("GET /e/{eid}/p/{pid}", a.personPage)
	mux.HandleFunc("GET /e/{eid}/p/{pid}/gifts", a.giftsFragment)
	mux.HandleFunc("GET /e/{eid}/p/{pid}/about", a.aboutFragment)
	mux.HandleFunc("GET /e/{eid}/p/{pid}/about/edit", a.editAboutPage)
	mux.HandleFunc("POST /e/{eid}/p/{pid}/about", a.saveAbout)
	mux.HandleFunc("POST /e/{eid}/p/{pid}/about/voice", a.parseAbout)
	mux.HandleFunc("POST /e/{eid}/p/{pid}/gifts", a.addGift)
	mux.HandleFunc("GET /e/{eid}/g/{gid}/edit", a.editGiftPage)
	mux.HandleFunc("POST /e/{eid}/g/{gid}", a.updateGift)
	mux.HandleFunc("POST /e/{eid}/g/{gid}/delete", a.deleteGift)
	mux.HandleFunc("POST /e/{eid}/g/{gid}/star", a.starGift)
	mux.HandleFunc("POST /e/{eid}/g/{gid}/refresh", a.refreshGift)
	return mux
}

func mustParseTemplates() map[string]*template.Template {
	pages := map[string]*template.Template{}
	for _, name := range []string{"home", "event", "person", "edit", "themes", "error", "admin", "about", "chat", "draw"} {
		t := template.New(name).Funcs(funcs)
		template.Must(t.ParseFS(templateFS, "templates/layout.html", "templates/partials.html", "templates/"+name+".html"))
		pages[name] = t
	}
	return pages
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func cacheFor(d time.Duration, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age="+itoa(int64(d.Seconds())))
		h.ServeHTTP(w, r)
	})
}

func noListing(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || r.URL.Path[len(r.URL.Path)-1] == '/' {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		h.ServeHTTP(w, r)
	})
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.ServeHTTP(w, r)
		if r.URL.Path != "/favicon.ico" && !isStatic(r.URL.Path) {
			log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
		}
	})
}

func isStatic(p string) bool {
	return len(p) > 8 && (p[:8] == "/static/" || p[:9] == "/uploads/")
}
