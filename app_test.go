package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func TestParseJSONLD(t *testing.T) {
	page := `<html><head><title>Shop</title>
	<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"WebSite"},
	 {"@type":"Product","name":"Cozy Blanket","image":["/img/b.jpg"],
	  "offers":[{"@type":"Offer","price":"1249.5","priceCurrency":"USD"}]}]}</script>
	<meta property="og:title" content="Wrong title"></head></html>`
	p := parseProduct(strings.NewReader(page), mustURL("https://shop.example/p/1"))
	if p.Title != "Cozy Blanket" || p.Price != "$1,249.50" || p.ImageURL != "https://shop.example/img/b.jpg" {
		t.Fatalf("got %+v", p)
	}
}

func TestParseOpenGraph(t *testing.T) {
	page := `<html><head>
	<meta property="og:title" content="Trail Shoes">
	<meta property="og:image" content="https://cdn.example/shoe.png">
	<meta property="product:price:amount" content="89.00">
	<meta property="product:price:currency" content="EUR"></head></html>`
	p := parseProduct(strings.NewReader(page), mustURL("https://shop.example/"))
	if p.Title != "Trail Shoes" || p.Price != "€89.00" || p.ImageURL != "https://cdn.example/shoe.png" {
		t.Fatalf("got %+v", p)
	}
}

func TestParseAmazonish(t *testing.T) {
	page := `<html><head><title>Amazon.com: Kettle : Home &amp; Kitchen</title></head><body>
	<span id="productTitle">  Electric   Kettle  </span>
	<span class="a-price"><span class="a-offscreen">$34.99</span></span>
	<img id="landingImage" data-old-hires="https://m.media-amazon.com/k.jpg" src="x.gif"></body></html>`
	p := parseProduct(strings.NewReader(page), mustURL("https://www.amazon.com/dp/X"))
	if p.Title != "Electric Kettle" || p.Price != "$34.99" || p.ImageURL != "https://m.media-amazon.com/k.jpg" {
		t.Fatalf("got %+v", p)
	}
}

func TestNormalizeLink(t *testing.T) {
	cases := map[string]string{
		"Check this out! https://amzn.to/abc123 via app": "https://amzn.to/abc123",
		"target.com/p/thing":                             "https://target.com/p/thing",
		"https://etsy.com/listing/1.":                    "https://etsy.com/listing/1",
	}
	for in, want := range cases {
		if got, ok := normalizeLink(in); !ok || got != want {
			t.Errorf("normalizeLink(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	if _, ok := normalizeLink("javascript:alert(1)"); ok {
		t.Error("javascript: link accepted")
	}
}

func TestScrapeBlocksPrivate(t *testing.T) {
	if _, err := Scrape(t.Context(), "http://127.0.0.1:1/"); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("expected private-address refusal, got %v", err)
	}
}

func TestAutoTheme(t *testing.T) {
	cases := map[string]string{
		"2026-12-13": "christmas",
		"2026-12-31": "newyear",
		"2027-01-02": "newyear",
		"2026-11-24": "thanksgiving", // Thanksgiving 2026 is Nov 26
		"2026-11-10": "fall",
		"2026-10-31": "halloween",
		"2026-02-14": "valentines",
		"2026-04-05": "easter", // Easter 2026
		"2026-05-10": "mothersday",
		"2026-07-04": "july4",
		"2026-08-01": "summer",
		"2026-04-20": "spring",
		"2027-01-20": "winter",
	}
	for d, want := range cases {
		day, _ := time.Parse("2006-01-02", d)
		if got := autoThemeKey(day); got != want {
			t.Errorf("%s: got %s want %s", d, got, want)
		}
	}
}

func TestStripSiteSuffix(t *testing.T) {
	if got := stripSiteSuffix("Acer Chromebook - Walmart.com", "www.walmart.com"); got != "Acer Chromebook" {
		t.Fatal(got)
	}
	if got := stripSiteSuffix("Spider-Man - Toy", "www.target.com"); got != "Spider-Man - Toy" {
		t.Fatal(got)
	}
}

func TestHomeListsAllEvents(t *testing.T) {
	app := testApp(t)
	// The countdown reads the real clock, so dates are relative to today.
	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format("2006-01-02") }
	app.store.CreateEvent("Undated Swap", "", "")
	app.store.CreateEvent("Xmas Eve", day(11), "")
	app.store.CreateEvent("Office Party", day(5), "halloween")
	old, _ := app.store.CreateEvent("Last Year", day(-357), "")

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin") // browsing, not launching
	req.AddCookie(&http.Cookie{Name: "recent", Value: old.ID})
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	page := rec.Body.String()

	office, xmas, undated := strings.Index(page, "Office Party"), strings.Index(page, "Xmas Eve"), strings.Index(page, "Undated Swap")
	past, completed := strings.Index(page, "Last Year"), strings.Index(page, "Completed events (1)")
	if !(office < xmas && xmas < undated && undated < completed && completed < past) || office < 0 {
		t.Fatalf("wrong order: office=%d xmas=%d undated=%d completed=%d past=%d", office, xmas, undated, completed, past)
	}
	if !strings.Contains(page, "Active events (3)") || !strings.Contains(page, "T-minus 5 days") || strings.Count(page, "✓ joined") != 1 {
		t.Error("missing counts, countdown, or joined marker")
	}
	if !strings.Contains(page, "🎃") { // per-event theme override shows its emoji
		t.Error("event theme emoji missing")
	}
}

func TestIsHTTPSBehindProxies(t *testing.T) {
	for _, tc := range []struct {
		h    map[string]string
		want bool
	}{
		{map[string]string{}, false},
		{map[string]string{"X-Forwarded-Proto": "https"}, true},
		{map[string]string{"X-Forwarded-Proto": "http", "CF-Visitor": `{"scheme":"https"}`}, true},
		{map[string]string{"CF-Visitor": `{"scheme":"http"}`}, false},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		for k, v := range tc.h {
			r.Header.Set(k, v)
		}
		if got := isHTTPS(r); got != tc.want {
			t.Errorf("isHTTPS(%v) = %v, want %v", tc.h, got, tc.want)
		}
	}
}

func TestPWAEndpoints(t *testing.T) {
	srv := httptest.NewServer(testApp(t).routes())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/manifest.webmanifest")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("manifest: %v %v", err, resp.Status)
	}
	var m struct {
		Display string `json:"display"`
		Icons   []struct{ Src, Sizes, Purpose string }
	}
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m.Display != "standalone" || len(m.Icons) < 3 {
		t.Fatalf("manifest content: %+v", m)
	}
	for _, ic := range m.Icons {
		r, err := http.Get(srv.URL + ic.Src)
		if err != nil || r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" {
			t.Errorf("icon %s: %v %v", ic.Src, err, r.Header.Get("Content-Type"))
		}
		r.Body.Close()
	}

	for _, p := range []string{"/apple-touch-icon.png", "/apple-touch-icon-precomposed.png", "/apple-touch-icon-240x240.png", "/apple-touch-icon-240x240-precomposed.png", "/favicon.ico"} {
		r, err := http.Get(srv.URL + p)
		if err != nil || r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" {
			t.Errorf("%s: %v %v", p, err, r.Status)
		}
		r.Body.Close()
	}

	if r, _ := http.Get(srv.URL + "/random-file.png"); r.StatusCode != 404 {
		t.Errorf("unrelated root file should 404, got %v", r.Status)
	}

	resp, err = http.Get(srv.URL + "/sw.js")
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw.js: %v %v %q", err, resp.Status, resp.Header.Get("Cache-Control"))
	}
	resp.Body.Close()
}

func TestEventChat(t *testing.T) {
	app := testApp(t)
	ev, _ := app.store.CreateEvent("Party", "", "")
	alice, _ := app.store.AddPerson(ev.ID, "Alice")
	app.store.AddPerson(ev.ID, "Bob")
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Without an identity: page asks to pick a name, posting is refused.
	resp, _ := http.Get(srv.URL + "/e/" + ev.ID + "/chat")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "Identity required") || !strings.Contains(string(body), "Channel empty") {
		t.Fatalf("chat page without identity:\n%s", body)
	}
	resp, _ = noRedirect.PostForm(srv.URL+"/e/"+ev.ID+"/chat", url.Values{"body": {"hi"}})
	if resp.StatusCode != 403 {
		t.Fatalf("anonymous post: %v", resp.Status)
	}

	// Subscribe to the event stream, then post as Alice.
	ch := app.broker.subscribe(ev.ID)
	defer app.broker.unsubscribe(ev.ID, ch)
	req, _ := http.NewRequest("POST", srv.URL+"/e/"+ev.ID+"/chat", strings.NewReader(url.Values{"body": {"  Budget is $30 <b>max</b>  "}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "me_" + ev.ID, Value: itoa(alice)})
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("post: %v %v", err, resp.Status)
	}
	frag, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(frag), "Budget is $30 &lt;b&gt;max&lt;/b&gt;") || !strings.Contains(string(frag), `class="msg mine first"`) {
		t.Fatalf("fragment should show Alice's escaped message as hers:\n%s", frag)
	}
	select {
	case name := <-ch:
		if name != "chat" {
			t.Fatalf("published %q, want chat", name)
		}
	case <-time.After(time.Second):
		t.Fatal("no SSE publish for chat")
	}

	// Someone else sees it as Alice's, with her name.
	resp, _ = http.Get(srv.URL + "/e/" + ev.ID + "/chat/messages")
	frag, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(frag), `<strong class="who">Alice</strong>`) || strings.Contains(string(frag), "msg mine") {
		t.Fatalf("other viewer fragment:\n%s", frag)
	}

	// Picking a name from the chat page returns to the chat.
	resp, _ = noRedirect.PostForm(srv.URL+"/e/"+ev.ID+"/me", url.Values{"pid": {itoa(alice)}, "next": {"chat"}})
	if loc := resp.Header.Get("Location"); loc != "/e/"+ev.ID+"/chat#chat-end" {
		t.Fatalf("next=chat redirect: %q", loc)
	}

	// Deleting the event removes its messages.
	app.store.DeleteEvent(ev.ID)
	if n := app.store.MessageCount(ev.ID); n != 0 {
		t.Fatalf("messages left after event delete: %d", n)
	}
}

func TestLaunchOpensOnlyEvent(t *testing.T) {
	app := testApp(t)
	ev, _ := app.store.CreateEvent("Xmas", "", "")
	other, _ := app.store.CreateEvent("Other", "", "")
	get := func(cookie string, hdr map[string]string, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "recent", Value: cookie})
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.routes().ServeHTTP(rec, req)
		return rec
	}
	launch := map[string]string{"Sec-Fetch-Site": "none"}
	if rec := get(ev.ID, launch, "/"); rec.Code != 303 || rec.Header().Get("Location") != "/e/"+ev.ID {
		t.Fatalf("one event, fresh launch: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := get(ev.ID+".gone1", nil, "/"); rec.Code != 303 { // deleted events don't count
		t.Fatalf("stale id should be ignored: %d", rec.Code)
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"two events":     get(ev.ID+"."+other.ID, launch, "/"),
		"no events":      get("", launch, "/"),
		"in-app tap":     get(ev.ID, map[string]string{"Sec-Fetch-Site": "same-origin"}, "/"),
		"in-app referer": get(ev.ID, map[string]string{"Referer": "http://example.com/e/" + ev.ID}, "/"),
	} {
		if rec.Code != 200 {
			t.Errorf("%s: want event list, got %d", name, rec.Code)
		}
	}

	ios := get("", map[string]string{"User-Agent": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)"}, "/e/"+ev.ID).Body.String()
	if !strings.Contains(ios, "Add to Home Screen") || !strings.Contains(ios, "Open as Web App") || strings.Contains(ios, "Add to Home screen</strong>, then") {
		t.Error("iOS should get Safari steps only")
	}
	android := get("", map[string]string{"User-Agent": "Mozilla/5.0 (Linux; Android 15) Chrome/131"}, "/e/"+ev.ID).Body.String()
	if strings.Contains(android, "Open as Web App") || !strings.Contains(android, "Add to Home screen</strong>, then") {
		t.Error("Android should get Chrome steps only")
	}
}
