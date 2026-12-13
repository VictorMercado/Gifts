package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"
)

type Product struct {
	Title    string
	Price    string // display string, e.g. "$24.99"
	ImageURL string
}

var errPrivateAddr = errors.New("refusing to fetch private address")

// scrapeClient refuses to connect to loopback/private/link-local addresses so
// a pasted link can't be used to probe the server's own network (SSRF).
var scrapeClient = &http.Client{
	Timeout: 12 * time.Second,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 6 * time.Second,
			Control: func(network, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				ip := net.ParseIP(host)
				if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
					ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
					return errPrivateAddr
				}
				return nil
			},
		}).DialContext,
		ForceAttemptHTTP2:     true, // a custom dialer turns HTTP/2 off unless asked
		TLSHandshakeTimeout:   6 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	},
}

func validHTTPURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, false
	}
	return u, true
}

// Scrape fetches a product page and extracts its name, price and photo.
// Shopify stores also get their public product JSON, merged with the page.
func Scrape(ctx context.Context, rawURL string) (*Product, error) {
	u, ok := validHTTPURL(rawURL)
	if !ok {
		return nil, errors.New("not an http(s) link")
	}
	var best Product
	if strings.Contains(u.Path, "/products/") {
		if p := scrapeShopify(ctx, u); p != nil {
			best = *p
		}
	}
	if best.Title != "" && best.Price != "" && best.ImageURL != "" {
		return &best, nil
	}
	p, err := scrapePage(ctx, u.String())
	if p != nil {
		fill(&best.Title, p.Title)
		fill(&best.Price, p.Price)
		fill(&best.ImageURL, p.ImageURL)
	}
	if best.Title == "" && best.Price == "" && best.ImageURL == "" {
		if err == nil {
			err = errors.New("no product details found")
		}
		return nil, err
	}
	return &best, nil
}

// scrapeShopify reads /products/<handle>.js, a public endpoint on every Shopify store.
func scrapeShopify(ctx context.Context, u *url.URL) *Product {
	j := *u
	j.RawQuery, j.Fragment = "", ""
	j.Path = strings.TrimSuffix(j.Path, "/") + ".js"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.String(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := scrapeClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "json") {
		return nil // not a Shopify store
	}
	var data struct {
		Title         string  `json:"title"`
		Price         float64 `json:"price"` // in cents
		FeaturedImage string  `json:"featured_image"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data) != nil || data.Title == "" {
		return nil
	}
	p := &Product{Title: cleanTitle(data.Title), ImageURL: data.FeaturedImage}
	if data.Price > 0 {
		p.Price = formatPrice(strconv.FormatFloat(data.Price/100, 'f', 2, 64), "")
	}
	if strings.HasPrefix(p.ImageURL, "//") {
		p.ImageURL = "https:" + p.ImageURL
	}
	return p
}

// Interstitial / bot-check pages whose <title> must not become a gift name.
var junkTitles = []string{"amazon.com", "access denied", "robot check", "just a moment...", "attention required",
	"are you a robot", "page not found", "403 forbidden", "products", "pardon our interruption", "security check"}

func isJunkTitle(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	for _, j := range junkTitles {
		if t == j || (len(j) > 10 && strings.Contains(t, j)) {
			return true
		}
	}
	return false
}

func scrapePage(ctx context.Context, rawURL string) (*Product, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// Many shops serve bots a stripped page; look like a normal browser.
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := scrapeClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "html") {
		return nil, fmt.Errorf("not a web page (%s)", ct)
	}
	p := parseProduct(io.LimitReader(resp.Body, 4<<20), resp.Request.URL)
	if isJunkTitle(p.Title) {
		p.Title = ""
	}
	return p, nil
}

// ---------- parsing ----------

type pageData struct {
	meta      map[string]string // og:title, product:price:amount, itemprop:price, ...
	jsonLD    []string
	title     string
	amzTitle  string
	amzPrice  string
	amzImage  string
	itemPrice string // first element with itemprop=price (text or content attr)
}

func parseProduct(r io.Reader, base *url.URL) *Product {
	doc, err := html.Parse(r)
	if err != nil {
		return &Product{}
	}
	pd := &pageData{meta: map[string]string{}}
	walk(doc, pd)

	p := &Product{}
	// 1. Structured data (most reliable: Shopify, Target, Walmart, Etsy, Best Buy, ...)
	for _, raw := range pd.jsonLD {
		if ld := productFromJSONLD(raw); ld != nil {
			fill(&p.Title, ld.Title)
			fill(&p.Price, ld.Price)
			fill(&p.ImageURL, ld.ImageURL)
		}
	}
	// 2. Site-specific (Amazon has no JSON-LD on product pages)
	fill(&p.Title, pd.amzTitle)
	fill(&p.Price, pd.amzPrice)
	fill(&p.ImageURL, pd.amzImage)
	// 3. OpenGraph / meta / microdata
	m := pd.meta
	fill(&p.Title, m["og:title"], m["twitter:title"], m["itemprop:name"], pd.title)
	if p.Price == "" {
		amt := first(m["product:price:amount"], m["og:price:amount"], m["itemprop:price"], m["twitter:data1"], pd.itemPrice)
		cur := first(m["product:price:currency"], m["og:price:currency"], m["itemprop:pricecurrency"])
		p.Price = formatPrice(amt, cur)
	}
	fill(&p.ImageURL, m["og:image:secure_url"], m["og:image"], m["twitter:image"], m["twitter:image:src"], m["itemprop:image"], m["link:image_src"])

	p.Title = stripSiteSuffix(cleanTitle(p.Title), base.Hostname())
	if p.ImageURL != "" {
		if u, err := base.Parse(strings.TrimSpace(p.ImageURL)); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			p.ImageURL = u.String()
		} else {
			p.ImageURL = ""
		}
	}
	return p
}

func walk(n *html.Node, pd *pageData) {
	if n.Type == html.ElementNode {
		a := attrs(n)
		switch n.Data {
		case "meta":
			key := strings.ToLower(first(a["property"], a["name"]))
			if ip := a["itemprop"]; ip != "" {
				key = "itemprop:" + strings.ToLower(ip)
			}
			if key != "" && a["content"] != "" {
				if _, seen := pd.meta[key]; !seen {
					pd.meta[key] = a["content"]
				}
			}
		case "link":
			if strings.EqualFold(a["rel"], "image_src") && a["href"] != "" {
				pd.meta["link:image_src"] = a["href"]
			}
		case "title":
			if pd.title == "" {
				pd.title = textOf(n)
			}
		case "script":
			if strings.Contains(a["type"], "ld+json") {
				pd.jsonLD = append(pd.jsonLD, textOf(n))
			}
			return
		case "style", "noscript", "svg":
			return
		}
		if a["itemprop"] == "price" && pd.itemPrice == "" {
			pd.itemPrice = first(a["content"], textOf(n))
		}
		if a["itemprop"] == "name" && pd.meta["itemprop:name"] == "" && n.Data != "meta" {
			pd.meta["itemprop:name"] = textOf(n)
		}
		switch a["id"] {
		case "productTitle":
			pd.amzTitle = textOf(n)
		case "landingImage", "imgBlkFront":
			if pd.amzImage == "" {
				pd.amzImage = first(a["data-old-hires"], a["src"])
			}
		}
		if pd.amzPrice == "" && strings.Contains(a["class"], "a-offscreen") {
			if t := textOf(n); priceRe.MatchString(t) {
				pd.amzPrice = t
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, pd)
	}
}

func attrs(n *html.Node) map[string]string {
	m := make(map[string]string, len(n.Attr))
	for _, a := range n.Attr {
		m[strings.ToLower(a.Key)] = a.Val
	}
	return m
}

func textOf(n *html.Node) string {
	var sb strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return strings.Join(strings.Fields(sb.String()), " ")
}

// ---------- JSON-LD ----------

func productFromJSONLD(raw string) *Product {
	var v any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &v); err != nil {
		return nil
	}
	obj := findProduct(v, 0)
	if obj == nil {
		return nil
	}
	p := &Product{Title: str(obj["name"]), ImageURL: imageOf(obj["image"])}
	// offers can be an object, an array, or an AggregateOffer; variants via hasVariant.
	offers := obj["offers"]
	if offers == nil {
		if vs, ok := obj["hasVariant"].([]any); ok && len(vs) > 0 {
			if v0, ok := vs[0].(map[string]any); ok {
				offers = v0["offers"]
			}
		}
	}
	if o := firstObj(offers); o != nil {
		amt := first(str(o["price"]), str(o["lowPrice"]))
		cur := str(o["priceCurrency"])
		if amt == "" {
			if ps := firstObj(o["priceSpecification"]); ps != nil {
				amt, cur = str(ps["price"]), first(cur, str(ps["priceCurrency"]))
			}
		}
		p.Price = formatPrice(amt, cur)
	}
	return p
}

func findProduct(v any, depth int) map[string]any {
	if depth > 6 {
		return nil
	}
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			if p := findProduct(x, depth+1); p != nil {
				return p
			}
		}
	case map[string]any:
		if isType(t["@type"], "Product", "ProductGroup", "Book", "IndividualProduct") {
			return t
		}
		for _, k := range []string{"@graph", "mainEntity", "itemListElement", "item"} {
			if p := findProduct(t[k], depth+1); p != nil {
				return p
			}
		}
	}
	return nil
}

func isType(v any, want ...string) bool {
	check := func(s string) bool {
		for _, w := range want {
			if strings.EqualFold(s, w) || strings.HasSuffix(s, "/"+w) {
				return true
			}
		}
		return false
	}
	switch t := v.(type) {
	case string:
		return check(t)
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

func firstObj(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case []any:
		for _, x := range t {
			if m, ok := x.(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

func imageOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if s := imageOf(x); s != "" {
				return s
			}
		}
	case map[string]any:
		return first(str(t["url"]), str(t["contentUrl"]))
	}
	return ""
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	}
	return ""
}

// ---------- helpers ----------

var priceRe = regexp.MustCompile(`\d`)
var numRe = regexp.MustCompile(`\d[\d,.\s]*`)

var currencySymbols = map[string]string{
	"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "INR": "₹", "KRW": "₩",
	"CAD": "CA$", "AUD": "A$", "MXN": "MX$", "NZD": "NZ$", "BRL": "R$", "CNY": "CN¥",
}

// formatPrice turns ("24.9","USD") into "$24.90". Already-formatted strings
// like "$24.99" pass through untouched.
func formatPrice(amount, currency string) string {
	amount = strings.TrimSpace(amount)
	if amount == "" || !priceRe.MatchString(amount) {
		return ""
	}
	numPart := numRe.FindString(amount)
	if numPart != strings.TrimSpace(amount) {
		return truncate(amount, 32) // has symbols/text already: trust the site's formatting
	}
	clean := strings.ReplaceAll(strings.ReplaceAll(numPart, ",", ""), " ", "")
	f, err := strconv.ParseFloat(clean, 64)
	if err != nil || f <= 0 {
		return ""
	}
	s := strconv.FormatFloat(f, 'f', 2, 64)
	if currency == "JPY" || currency == "KRW" {
		s = strconv.FormatFloat(f, 'f', 0, 64)
	}
	s = addThousands(s)
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if sym, ok := currencySymbols[cur]; ok {
		return sym + s
	}
	if cur == "" {
		return "$" + s
	}
	return s + " " + cur
}

func addThousands(s string) string {
	intPart, frac, _ := strings.Cut(s, ".")
	if len(intPart) <= 3 {
		return s
	}
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if frac != "" {
		b.WriteString("." + frac)
	}
	return b.String()
}

func cleanTitle(t string) string {
	t = strings.Join(strings.Fields(t), " ")
	// "Amazon.com: Cozy Blanket : Home & Kitchen" -> "Cozy Blanket"
	if strings.HasPrefix(t, "Amazon.com: ") {
		t = strings.TrimPrefix(t, "Amazon.com: ")
		if i := strings.LastIndex(t, " : "); i > 0 {
			t = t[:i]
		}
	}
	return truncate(t, 200)
}

// stripSiteSuffix drops a trailing store name: "Cozy Socks - Walmart.com" -> "Cozy Socks".
func stripSiteSuffix(t, host string) string {
	labels := strings.Split(strings.TrimPrefix(strings.ToLower(host), "www."), ".")
	if len(labels) < 2 {
		return t
	}
	site := labels[len(labels)-2] // "walmart" from "www.walmart.com"
	for _, sep := range []string{" | ", " - ", " – ", " — ", " : "} {
		if i := strings.LastIndex(t, sep); i > 0 && strings.Contains(strings.ToLower(t[i:]), site) {
			return strings.TrimSpace(t[:i])
		}
	}
	return t
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func first(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func fill(dst *string, vals ...string) {
	if *dst == "" {
		*dst = first(vals...)
	}
}
