package main

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"image"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Page is the single view-model handed to every template.
type Page struct {
	Title      string
	Theme      Theme
	Themes     []Theme
	Mode       string // "", "light", "dark"
	Platform   string // "ios", "android", "" (other): picks install instructions
	Path       string
	Event      *Event
	IsHost     bool
	HostURL    string
	ShareURL   string
	People     []Person
	Me         *Person // who this browser picked in the current event
	Person     *Person // whose list is being shown
	Gifts      []Gift
	Gift       *Gift
	CanEdit    bool
	Events     []EventCard
	PastEvents []EventCard
	Error      string
	Flash      string
	AI         bool // screenshot reading available
	Answers    map[string]string
	Sections   []QSection
	QCount     int
	Tab        string          // "about" or "list"
	Filled     map[string]bool // answers just filled in by voice
	Chat       []ChatLine      // event chat messages
	ChatCount  int
	Draw       *DrawRoom
	Admin      *AdminView
}

func (a *App) page(r *http.Request, ev *Event) *Page {
	p := &Page{Path: r.URL.RequestURI(), Themes: themes, Event: ev}
	if c, err := r.Cookie("mode"); err == nil && (c.Value == "light" || c.Value == "dark") {
		p.Mode = c.Value
	}
	key := ""
	if ev != nil {
		key = ev.Theme
		p.IsHost = hostCookie(r, ev)
		base := baseURL(r)
		p.ShareURL = base + "/e/" + ev.ID
		p.HostURL = base + "/e/" + ev.ID + "/host?key=" + ev.HostKey
	}
	if q := r.URL.Query().Get("theme"); q != "" { // ?theme=halloween previews any theme
		key = q
	}
	p.Theme = ThemeFor(key, a.now())
	p.AI = a.aiConfig().Enabled()
	return p
}

func (a *App) render(w http.ResponseWriter, status int, name string, p *Page) {
	a.renderBlock(w, status, name, "layout", p)
}

func (a *App) renderBlock(w http.ResponseWriter, status int, page, block string, p *Page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := a.pages[page].ExecuteTemplate(w, block, p); err != nil {
		log.Printf("template %s/%s: %v", page, block, err)
	}
}

func (a *App) fail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	p := a.page(r, nil)
	p.Title, p.Error = http.StatusText(status), msg
	a.render(w, status, "error", p)
}

func (a *App) serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("error %s %s: %v", r.Method, r.URL.Path, err)
	a.fail(w, r, 500, "Internal server error. Retry the request.")
}

func isHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

func redirect(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---------- loading helpers ----------

func (a *App) loadEvent(w http.ResponseWriter, r *http.Request) (*Event, bool) {
	ev, err := a.store.Event(r.PathValue("eid"))
	if errors.Is(err, ErrNotFound) {
		a.fail(w, r, 404, "Event not found. Verify the link with the host.")
		return nil, false
	}
	if err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	return ev, true
}

func (a *App) loadPerson(w http.ResponseWriter, r *http.Request, ev *Event) (*Person, bool) {
	pid, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	p, err := a.store.Person(ev.ID, pid)
	if errors.Is(err, ErrNotFound) {
		a.fail(w, r, 404, "Member not found in this event.")
		return nil, false
	}
	if err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	return p, true
}

// me returns the person this browser has picked for the event, if any.
func (a *App) me(r *http.Request, ev *Event) *Person {
	c, err := r.Cookie("me_" + ev.ID)
	if err != nil {
		return nil
	}
	pid, _ := strconv.ParseInt(c.Value, 10, 64)
	p, err := a.store.Person(ev.ID, pid)
	if err != nil {
		return nil
	}
	return p
}

// loadOwnGift loads a gift and checks that it belongs to the person this browser picked.
func (a *App) loadOwnGift(w http.ResponseWriter, r *http.Request) (*Event, *Gift, bool) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return nil, nil, false
	}
	gid, _ := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	g, err := a.store.Gift(ev.ID, gid)
	if errors.Is(err, ErrNotFound) {
		a.fail(w, r, 404, "Gift record not found. It may have been deleted.")
		return nil, nil, false
	}
	if err != nil {
		a.serverError(w, r, err)
		return nil, nil, false
	}
	if me := a.me(r, ev); me == nil || me.ID != g.PersonID {
		a.fail(w, r, 403, "Access denied. Edit rights apply to your own list only.")
		return nil, nil, false
	}
	return ev, g, true
}

func (a *App) requireHost(w http.ResponseWriter, r *http.Request) (*Event, bool) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return nil, false
	}
	if !hostCookie(r, ev) {
		a.fail(w, r, 403, "Access denied. Host credentials required. Open the host link to gain access.")
		return nil, false
	}
	return ev, true
}

func hostCookie(r *http.Request, ev *Event) bool {
	c, err := r.Cookie("host_" + ev.ID)
	return err == nil && c.Value == ev.HostKey
}

// ---------- cookies ----------

const yearSecs = 365 * 24 * 3600

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r),
	})
}

func recentIDs(r *http.Request) []string {
	c, err := r.Cookie("recent")
	if err != nil || c.Value == "" {
		return nil
	}
	return strings.Split(c.Value, ".")
}

// onlyEvent returns the event ID when exactly one event this browser has
// opened still exists, else "".
func onlyEvent(r *http.Request, all []EventSummary) string {
	exists := map[string]bool{}
	for _, e := range all {
		exists[e.ID] = true
	}
	found := ""
	for _, id := range recentIDs(r) {
		if exists[id] && id != found {
			if found != "" {
				return ""
			}
			found = id
		}
	}
	return found
}

// freshLaunch reports whether the request opens the app (home-screen icon,
// bookmark, typed address, link from another site) rather than navigating
// inside it. In-app taps on the home button keep showing the event list.
func freshLaunch(r *http.Request) bool {
	if r.URL.RawQuery != "" || r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return false
	}
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host {
		return false
	}
	return true
}

// platformOf picks which install instructions to show.
func platformOf(ua string) string {
	switch {
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"), strings.Contains(ua, "iPod"):
		return "ios"
	case strings.Contains(ua, "Android"):
		return "android"
	}
	return ""
}

func rememberEvent(w http.ResponseWriter, r *http.Request, id string) {
	ids := []string{id}
	for _, old := range recentIDs(r) {
		if old != id && len(ids) < 8 {
			ids = append(ids, old)
		}
	}
	setCookie(w, r, "recent", strings.Join(ids, "."), yearSecs)
}

// isHTTPS is true for direct TLS or HTTPS terminated by a proxy (e.g. tailscale serve).
// isHTTPS reports whether the visitor reached the app over HTTPS: directly,
// via a proxy's X-Forwarded-Proto, or via Cloudflare's CF-Visitor header
// (which survives proxies like Traefik that rewrite X-Forwarded-Proto).
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil ||
		r.Header.Get("X-Forwarded-Proto") == "https" ||
		strings.Contains(r.Header.Get("CF-Visitor"), `"scheme":"https"`)
}

func baseURL(r *http.Request) string {
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// ---------- home / events ----------

// EventCard is one entry in the home page's event directory.
type EventCard struct {
	EventSummary
	Theme  Theme
	Joined bool // this browser has visited it
}

func (a *App) home(w http.ResponseWriter, r *http.Request) {
	p := a.page(r, nil)
	p.Title = "Gift Lists"
	all, err := a.store.AllEvents()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if id := onlyEvent(r, all); id != "" && freshLaunch(r) {
		redirect(w, r, "/e/"+url.PathEscape(id))
		return
	}
	joined := map[string]bool{}
	for _, id := range recentIDs(r) {
		joined[id] = true
	}
	today := a.now().Format("2006-01-02")
	for _, e := range all {
		c := EventCard{EventSummary: e, Theme: ThemeFor(e.Theme, a.now()), Joined: joined[e.ID]}
		if e.Date != "" && e.Date < today {
			p.PastEvents = append(p.PastEvents, c)
		} else {
			p.Events = append(p.Events, c)
		}
	}
	// Upcoming: soonest date first, undated events after (newest first).
	sort.SliceStable(p.Events, func(i, j int) bool {
		a, b := p.Events[i].Date, p.Events[j].Date
		if (a == "") != (b == "") {
			return a != ""
		}
		return a < b
	})
	// Past: most recent first.
	sort.SliceStable(p.PastEvents, func(i, j int) bool { return p.PastEvents[i].Date > p.PastEvents[j].Date })
	a.render(w, 200, "home", p)
}

func (a *App) join(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	// Accept a full pasted link as well as a bare code.
	if i := strings.Index(code, "/e/"); i >= 0 {
		code = strings.SplitN(code[i+3:], "/", 2)[0]
	}
	code = strings.ToLower(code)
	if code == "" {
		redirect(w, r, "/")
		return
	}
	redirect(w, r, "/e/"+url.PathEscape(code))
}

func cleanTheme(k string) string {
	if _, ok := themeByKey[k]; ok {
		return k
	}
	return ""
}

func cleanDate(d string) string {
	if _, err := time.Parse("2006-01-02", d); err == nil {
		return d
	}
	return ""
}

func splitNames(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' }) {
		n = truncate(strings.Join(strings.Fields(n), " "), 40)
		if n != "" && !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	return out
}

func (a *App) createEvent(w http.ResponseWriter, r *http.Request) {
	name := truncate(strings.TrimSpace(r.FormValue("name")), 80)
	if name == "" {
		name = "Gift Exchange"
	}
	ev, err := a.store.CreateEvent(name, cleanDate(r.FormValue("date")), cleanTheme(r.FormValue("theme")))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	for _, n := range splitNames(r.FormValue("people")) {
		a.store.AddPerson(ev.ID, n)
	}
	setCookie(w, r, "host_"+ev.ID, ev.HostKey, yearSecs)
	rememberEvent(w, r, ev.ID)
	redirect(w, r, "/e/"+ev.ID+"?created=1")
}

func (a *App) eventPage(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	people, err := a.store.People(ev.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	rememberEvent(w, r, ev.ID)
	p := a.page(r, ev)
	p.Title, p.People, p.Me = ev.Name, people, a.me(r, ev)
	p.ChatCount = a.store.MessageCount(ev.ID)
	if p.Draw, err = a.drawRoom(ev, people, p.Me, p.IsHost); err != nil {
		a.serverError(w, r, err)
		return
	}
	p.Platform = platformOf(r.UserAgent())
	if r.URL.Query().Get("created") == "1" && p.IsHost {
		p.Flash = "Event initialized. Store the host access key below, then distribute the event link to all members."
	}
	a.render(w, 200, "event", p)
}

func (a *App) peopleFragment(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	people, err := a.store.People(ev.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	p := a.page(r, ev)
	p.People, p.Me = people, a.me(r, ev)
	a.renderBlock(w, 200, "event", "people-grid", p)
}

func (a *App) claimHost(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("key") != ev.HostKey {
		a.fail(w, r, 403, "Host key invalid.")
		return
	}
	setCookie(w, r, "host_"+ev.ID, ev.HostKey, yearSecs)
	redirect(w, r, "/e/"+ev.ID+"#host")
}

func (a *App) addPeople(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.requireHost(w, r)
	if !ok {
		return
	}
	for _, n := range splitNames(r.FormValue("names")) {
		if _, err := a.store.AddPerson(ev.ID, n); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	a.broker.Publish(ev.ID, "people")
	redirect(w, r, "/e/"+ev.ID+"#host")
}

func (a *App) deletePerson(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.requireHost(w, r)
	if !ok {
		return
	}
	pid, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	if err := a.store.DeletePerson(ev.ID, pid); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.broker.Publish(ev.ID, "people", "gifts-"+itoa(pid))
	redirect(w, r, "/e/"+ev.ID+"#host")
}

func (a *App) updateEvent(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.requireHost(w, r)
	if !ok {
		return
	}
	name := truncate(strings.TrimSpace(r.FormValue("name")), 80)
	if name == "" {
		name = ev.Name
	}
	if err := a.store.UpdateEvent(ev.ID, name, cleanDate(r.FormValue("date")), cleanTheme(r.FormValue("theme"))); err != nil {
		a.serverError(w, r, err)
		return
	}
	redirect(w, r, "/e/"+ev.ID)
}

func (a *App) deleteEvent(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.requireHost(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteEvent(ev.ID); err != nil {
		a.serverError(w, r, err)
		return
	}
	setCookie(w, r, "host_"+ev.ID, "", -1)
	redirect(w, r, "/")
}

func (a *App) pickMe(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	pid, _ := strconv.ParseInt(r.FormValue("pid"), 10, 64)
	if _, err := a.store.Person(ev.ID, pid); err != nil {
		redirect(w, r, "/e/"+ev.ID)
		return
	}
	setCookie(w, r, "me_"+ev.ID, itoa(pid), yearSecs)
	if r.FormValue("next") == "chat" {
		redirect(w, r, "/e/"+ev.ID+"/chat#chat-end")
		return
	}
	if r.FormValue("next") == "draw" {
		redirect(w, r, "/e/"+ev.ID+"/draw")
		return
	}
	redirect(w, r, fmt.Sprintf("/e/%s/p/%d", ev.ID, pid))
}

func (a *App) switchPerson(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	setCookie(w, r, "me_"+ev.ID, "", -1)
	redirect(w, r, "/e/"+ev.ID)
}

func (a *App) stream(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	a.broker.ServeEvent(w, r, ev.ID)
}

// ---------- person / gifts ----------

func (a *App) personPageData(w http.ResponseWriter, r *http.Request) (*Page, bool) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return nil, false
	}
	person, ok := a.loadPerson(w, r, ev)
	if !ok {
		return nil, false
	}
	gifts, err := a.store.Gifts(person.ID)
	if err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	answers, err := a.store.Answers(person.ID)
	if err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	p := a.page(r, ev)
	p.Person, p.Gifts, p.Me = person, gifts, a.me(r, ev)
	p.Answers, p.Sections, p.QCount = answers, questionnaire, questionCount
	p.CanEdit = p.Me != nil && p.Me.ID == person.ID
	return p, true
}

func (a *App) personPage(w http.ResponseWriter, r *http.Request) {
	p, ok := a.personPageData(w, r)
	if !ok {
		return
	}
	people, err := a.store.People(p.Event.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	p.People = people
	p.Title = p.Person.Name + "'s list"
	// The profile is the default view for everyone; ?tab=list opens the gift list.
	p.Tab = "about"
	if r.URL.Query().Get("tab") == "list" {
		p.Tab = "list"
	}
	rememberEvent(w, r, p.Event.ID)
	a.render(w, 200, "person", p)
}

func (a *App) giftsFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := a.personPageData(w, r)
	if !ok {
		return
	}
	a.renderBlock(w, 200, "person", "gift-list", p)
}

func (a *App) aboutFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := a.personPageData(w, r)
	if !ok {
		return
	}
	a.renderBlock(w, 200, "person", "about-panel", p)
}

func (a *App) editAboutPage(w http.ResponseWriter, r *http.Request) {
	p, ok := a.personPageData(w, r)
	if !ok {
		return
	}
	if !p.CanEdit {
		a.fail(w, r, 403, "Access denied. Profile edits apply to your own profile only.")
		return
	}
	p.Title = "About me"
	a.render(w, 200, "about", p)
}

func (a *App) saveAbout(w http.ResponseWriter, r *http.Request) {
	p, ok := a.personPageData(w, r)
	if !ok {
		return
	}
	if !p.CanEdit {
		a.fail(w, r, 403, "Access denied. Profile edits apply to your own profile only.")
		return
	}
	answers := cleanAnswers(r.FormValue)
	if err := a.store.SaveAnswers(p.Person.ID, answers); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.broker.Publish(p.Event.ID, "people", "about-"+itoa(p.Person.ID))
	redirect(w, r, fmt.Sprintf("/e/%s/p/%d?tab=about", p.Event.ID, p.Person.ID))
}

// cleanAnswers reads one value per question, dropping invalid dropdown values.
func cleanAnswers(get func(string) string) map[string]string {
	answers := map[string]string{}
	for key, q := range questionKeys {
		v := strings.TrimSpace(get(key))
		if q.Kind == "select" && v != "" && !slices.Contains(q.Options, v) {
			v = ""
		}
		answers[key] = truncate(v, 400)
	}
	return answers
}

// parseAbout fills the "about me" form from a spoken (or typed) ramble.
// Nothing is saved: the person reviews the filled-in form and taps Save.
func (a *App) parseAbout(w http.ResponseWriter, r *http.Request) {
	p, ok := a.personPageData(w, r)
	if !ok {
		return
	}
	if !p.CanEdit {
		a.fail(w, r, 403, "Access denied. Profile edits apply to your own profile only.")
		return
	}
	cfg := a.aiConfig()
	transcript := strings.TrimSpace(r.FormValue("transcript"))
	problem := ""
	switch {
	case !cfg.Enabled():
		problem = "Voice parsing offline. An admin must configure an Anthropic API key."
	case len(transcript) < 3:
		problem = "Transcript empty. Provide input first."
	case len(transcript) > 10000:
		problem = "Transcript exceeds limit (~10 minutes of speech). Shorten input."
	}
	if problem != "" {
		a.voiceError(w, r, problem)
		return
	}

	// With htmx the current (unsaved) form values come along; otherwise use what's stored.
	current := p.Answers
	if r.Form.Has("colors") {
		current = cleanAnswers(r.FormValue)
	}
	for k := range questionKeys { // the model expects every key
		if _, ok := current[k]; !ok {
			current[k] = ""
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	parsed, err := cfg.ParseAbout(ctx, transcript, current)
	if err != nil {
		log.Printf("parse about: %v", err)
		a.voiceError(w, r, "Parse failed. Retry.")
		return
	}
	merged := cleanAnswers(func(k string) string {
		if v, ok := parsed[k]; ok {
			return v
		}
		return current[k]
	})
	p.Filled = map[string]bool{}
	for k, v := range merged {
		if v != current[k] {
			p.Filled[k] = true
		}
	}
	p.Answers = merged
	p.Title = "About me"
	if len(p.Filled) == 0 {
		p.Flash = "0 fields updated. No mappable data detected. Mention colors, hobbies or sizes."
	} else {
		p.Flash = fmt.Sprintf("%d %s updated. Verify values, then Save.", len(p.Filled), plural(len(p.Filled), "field", "fields"))
	}
	if isHTMX(r) {
		a.renderBlock(w, 200, "about", "about-fields", p)
		return
	}
	a.render(w, 200, "about", p)
}

func (a *App) voiceError(w http.ResponseWriter, r *http.Request, msg string) {
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#voice-error")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, template.HTMLEscapeString(msg))
		return
	}
	a.fail(w, r, 400, msg)
}

// respondGifts answers an htmx action with the refreshed list, or redirects plain form posts.
func (a *App) respondGifts(w http.ResponseWriter, r *http.Request, ev *Event, personID int64) {
	a.broker.Publish(ev.ID, "people", "gifts-"+itoa(personID))
	if !isHTMX(r) {
		redirect(w, r, fmt.Sprintf("/e/%s/p/%d?tab=list", ev.ID, personID))
		return
	}
	r.SetPathValue("pid", itoa(personID))
	a.giftsFragment(w, r)
}

var urlInText = regexp.MustCompile(`https?://[^\s<>"']+`)

// normalizeLink accepts what people actually paste: share-sheet text with a
// link inside it, or a bare "amazon.com/..." without a scheme.
func normalizeLink(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	if m := urlInText.FindString(s); m != "" {
		s = strings.TrimRight(m, ".,);")
	} else if !strings.Contains(s, " ") && strings.Contains(s, ".") {
		s = "https://" + s
	}
	u, ok := validHTTPURL(s)
	if !ok {
		return "", false
	}
	return u.String(), true
}

type giftForm struct {
	Title, URL, Price, Description, ImageURL string
	Priority, RemoveImage                    bool
}

func (a *App) readGiftForm(w http.ResponseWriter, r *http.Request) (*giftForm, string) {
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return nil, "Image rejected: exceeds 20 MB."
	}
	f := &giftForm{
		Title:       truncate(strings.TrimSpace(r.FormValue("title")), 200),
		Price:       truncate(strings.TrimSpace(r.FormValue("price")), 32),
		Description: truncate(strings.TrimSpace(r.FormValue("description")), 1000),
		Priority:    r.FormValue("priority") != "",
		RemoveImage: r.FormValue("remove_image") != "",
	}
	if f.Price != "" && !strings.ContainsAny(f.Price, "$€£¥₹ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") {
		f.Price = formatPrice(f.Price, "USD")
		if f.Price == "" {
			f.Price = truncate(strings.TrimSpace(r.FormValue("price")), 32)
		}
	}
	var ok bool
	if f.URL, ok = normalizeLink(r.FormValue("url")); !ok {
		return nil, "Invalid URL. Provide the full product link (https://…)."
	}
	if img := strings.TrimSpace(r.FormValue("image_url")); img != "" {
		if u, ok := validHTTPURL(img); ok {
			f.ImageURL = u.String()
		} else {
			return nil, "Invalid image URL. Must begin with https://"
		}
	}
	if file, hdr, err := r.FormFile("image"); err == nil {
		defer file.Close()
		if hdr.Size > 0 {
			saved, msg := a.saveUpload(file)
			if msg != "" {
				return nil, msg
			}
			f.ImageURL = saved
		}
	}
	return f, ""
}

var imageExt = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp"}

func (a *App) saveUpload(file io.Reader) (string, string) {
	head := make([]byte, 512)
	n, _ := io.ReadFull(file, head)
	ext, ok := imageExt[http.DetectContentType(head[:n])]
	if !ok {
		return "", "Please upload a JPG, PNG, GIF or WebP photo."
	}
	name := randomID(12) + ext
	out, err := os.Create(filepath.Join(a.uploadDir, name))
	if err != nil {
		log.Printf("upload: %v", err)
		return "", "Couldn't save that photo. Please try again."
	}
	defer out.Close()
	if _, err := io.Copy(out, io.MultiReader(strings.NewReader(string(head[:n])), file)); err != nil {
		os.Remove(out.Name())
		return "", "Couldn't save that photo. Please try again."
	}
	return "/uploads/" + name, ""
}

func (a *App) addGiftError(w http.ResponseWriter, r *http.Request, ev *Event, pid int64, msg string) {
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#add-error")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, template.HTMLEscapeString(msg))
		return
	}
	a.fail(w, r, 400, msg)
}

func (a *App) addGift(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	person, ok := a.loadPerson(w, r, ev)
	if !ok {
		return
	}
	if me := a.me(r, ev); me == nil || me.ID != person.ID {
		a.fail(w, r, 403, "Access denied. Gifts can only be added to your own list.")
		return
	}
	f, msg := a.readGiftForm(w, r)
	var shot image.Image
	if msg == "" {
		shot, msg = a.readScreenshotUpload(r)
	}
	if msg == "" && f.URL == "" && f.Title == "" && shot == nil {
		msg = "Input required: URL, name or screenshot."
	}
	if msg != "" {
		a.addGiftError(w, r, ev, person.ID, msg)
		return
	}
	g := &Gift{PersonID: person.ID, Title: f.Title, URL: f.URL, Price: f.Price,
		Description: f.Description, ImageURL: f.ImageURL, Priority: f.Priority}

	var shotPath string
	var shotJPEG []byte
	if shot != nil {
		var err error
		if shotPath, shotJPEG, err = a.prepareScreenshot(shot); err != nil {
			a.serverError(w, r, err)
			return
		}
		if g.ImageURL == "" {
			g.ImageURL = shotPath
		}
	}
	needsScrape := shot == nil && g.URL != "" && (g.Title == "" || g.Price == "" || g.ImageURL == "")
	if needsScrape || shot != nil {
		g.Status = "fetching"
	}
	if err := a.store.AddGift(g); err != nil {
		a.serverError(w, r, err)
		return
	}
	switch {
	case shot != nil:
		go a.readScreenshot(ev.ID, g.ID, shot, shotJPEG, shotPath)
	case needsScrape:
		go a.enrich(ev.ID, g.ID, false)
	}
	a.respondGifts(w, r, ev, person.ID)
}

// enrich scrapes a gift's link in the background and fills in whatever the
// person left blank, then pushes the update to everyone via SSE.
func (a *App) enrich(eventID string, giftID int64, refreshPrice bool) {
	g, err := a.store.giftByID(giftID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	prod, scrapeErr := Scrape(ctx, g.URL)
	if scrapeErr != nil {
		log.Printf("scrape %s: %v", g.URL, scrapeErr)
	}

	// Re-read: the person may have edited the gift while we were fetching.
	g, err = a.store.giftByID(giftID)
	if err != nil {
		return
	}
	if prod != nil {
		fill(&g.Title, prod.Title)
		fill(&g.ImageURL, prod.ImageURL)
		if refreshPrice && prod.Price != "" {
			g.Price = prod.Price
		} else {
			fill(&g.Price, prod.Price)
		}
	}
	if g.Title == "" {
		g.Title = "Item · " + hostOf(g.URL)
	}
	g.Status = ""
	if scrapeErr != nil && (prod == nil || prod.Price == "") && g.Price == "" {
		g.Status = "failed"
	}
	if err := a.store.SaveGift(g); err != nil {
		log.Printf("enrich save: %v", err)
		return
	}
	a.broker.Publish(eventID, "gifts-"+itoa(g.PersonID))
}

func (a *App) editGiftPage(w http.ResponseWriter, r *http.Request) {
	ev, g, ok := a.loadOwnGift(w, r)
	if !ok {
		return
	}
	p := a.page(r, ev)
	p.Title, p.Gift, p.Me = "Edit gift", g, a.me(r, ev)
	a.render(w, 200, "edit", p)
}

func (a *App) updateGift(w http.ResponseWriter, r *http.Request) {
	ev, g, ok := a.loadOwnGift(w, r)
	if !ok {
		return
	}
	f, msg := a.readGiftForm(w, r)
	if msg == "" && f.URL == "" && f.Title == "" {
		msg = "Input required: URL or name."
	}
	if msg != "" {
		a.fail(w, r, 400, msg)
		return
	}
	linkChanged := f.URL != g.URL
	g.Title, g.URL, g.Price, g.Description, g.Priority = f.Title, f.URL, f.Price, f.Description, f.Priority
	if f.ImageURL != "" {
		g.ImageURL = f.ImageURL
	} else if f.RemoveImage {
		g.ImageURL = ""
	}
	needsScrape := g.URL != "" && (linkChanged || g.Title == "") && (g.Title == "" || g.Price == "" || g.ImageURL == "")
	if needsScrape {
		g.Status = "fetching"
	} else if g.Status == "failed" && g.Price != "" {
		g.Status = ""
	}
	if g.Title == "" && !needsScrape {
		g.Title = "Item · " + hostOf(g.URL)
	}
	if err := a.store.SaveGift(g); err != nil {
		a.serverError(w, r, err)
		return
	}
	if needsScrape {
		go a.enrich(ev.ID, g.ID, false)
	}
	a.broker.Publish(ev.ID, "people", "gifts-"+itoa(g.PersonID))
	redirect(w, r, fmt.Sprintf("/e/%s/p/%d?tab=list#gift-%d", ev.ID, g.PersonID, g.ID))
}

func (a *App) deleteGift(w http.ResponseWriter, r *http.Request) {
	ev, g, ok := a.loadOwnGift(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteGift(g.ID); err != nil {
		a.serverError(w, r, err)
		return
	}
	if strings.HasPrefix(g.ImageURL, "/uploads/") {
		os.Remove(filepath.Join(a.uploadDir, filepath.Base(g.ImageURL)))
	}
	a.respondGifts(w, r, ev, g.PersonID)
}

func (a *App) starGift(w http.ResponseWriter, r *http.Request) {
	ev, g, ok := a.loadOwnGift(w, r)
	if !ok {
		return
	}
	g.Priority = !g.Priority
	if err := a.store.SaveGift(g); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.respondGifts(w, r, ev, g.PersonID)
}

func (a *App) refreshGift(w http.ResponseWriter, r *http.Request) {
	ev, g, ok := a.loadOwnGift(w, r)
	if !ok {
		return
	}
	if g.URL != "" && g.Status != "fetching" {
		g.Status = "fetching"
		if err := a.store.SaveGift(g); err != nil {
			a.serverError(w, r, err)
			return
		}
		go a.enrich(ev.ID, g.ID, true)
	}
	a.respondGifts(w, r, ev, g.PersonID)
}

// ---------- misc ----------

func (a *App) setMode(w http.ResponseWriter, r *http.Request) {
	switch m := r.URL.Query().Get("to"); m {
	case "light", "dark":
		setCookie(w, r, "mode", m, yearSecs)
	default:
		setCookie(w, r, "mode", "", -1)
	}
	back := r.URL.Query().Get("back")
	if !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") || strings.HasPrefix(back, "/\\") {
		back = "/"
	}
	redirect(w, r, back)
}

func (a *App) themeGallery(w http.ResponseWriter, r *http.Request) {
	p := a.page(r, nil)
	p.Title = "Themes"
	a.render(w, 200, "themes", p)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
