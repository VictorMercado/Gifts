package main

import (
	"bytes"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// uploadScreenshot posts a blank screenshot and waits for the background job.
func uploadScreenshot(t *testing.T, app *App) Gift {
	t.Helper()
	ev, _ := app.store.CreateEvent("Test", "", "")
	pid, _ := app.store.AddPerson(ev.ID, "Alice")
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	var pngBuf, body bytes.Buffer
	png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 300, 600)))
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("screenshot", "shot.png")
	fw.Write(pngBuf.Bytes())
	mw.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/e/"+ev.ID+"/p/"+itoa(pid)+"/gifts", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(&http.Cookie{Name: "me_" + ev.ID, Value: itoa(pid)})
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode >= 400 {
		t.Fatalf("upload failed: %v", err)
	}
	for range 50 {
		if gifts, _ := app.store.Gifts(pid); len(gifts) == 1 && gifts[0].Status != "fetching" {
			return gifts[0]
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("screenshot job did not finish")
	return Gift{}
}

func TestScreenshotFindsStoreLink(t *testing.T) {
	// No address bar in the screenshot: the store is deduced and searched.
	info := ScreenshotInfo{IsProduct: true, Title: "Stanley Quencher 40oz", Price: "$45.00", Store: "Target", StoreDomain: "target.com"}
	product := "https://www.target.com/p/stanley-40oz-quencher/-/A-88888888"

	cases := []struct {
		name, answer string
		results      []string
		want         string
	}{
		{"found in results", product, []string{"https://www.target.com/s?searchTerm=stanley", product}, product},
		{"invented address rejected", "https://www.target.com/p/made-up/-/A-1", []string{product}, "https://www.google.com/search?q=Stanley+Quencher+40oz+Target"},
		{"nothing found", "none", nil, "https://www.google.com/search?q=Stanley+Quencher+40oz+Target"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := map[string]any{}
			api := fakeAnthropicSearch(t, info, &got, tc.results, tc.answer)
			defer api.Close()
			t.Setenv("ANTHROPIC_BASE_URL", api.URL)
			t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
			app := testApp(t)

			g := uploadScreenshot(t, app)
			if g.URL != tc.want {
				t.Fatalf("URL = %q, want %q", g.URL, tc.want)
			}
			if g.Title != info.Title || g.Price != info.Price {
				t.Errorf("gift: %+v", g)
			}
			search, _ := got["_search"].(map[string]any)
			tools, _ := got["_tools"].([]any)
			if search == nil || len(tools) != 1 || tools[0].(map[string]any)["type"] != "web_search_20260209" {
				t.Fatalf("expected a web search request, tools=%v", got["_tools"])
			}
			prompt := search["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			if !strings.Contains(prompt, "Stanley Quencher 40oz") || !strings.Contains(prompt, "target.com") {
				t.Errorf("search prompt missing product/store: %s", prompt)
			}
		})
	}
}

func TestScreenshotAddressBarSkipsSearch(t *testing.T) {
	got := map[string]any{}
	api := fakeAnthropicSearch(t, ScreenshotInfo{IsProduct: true, Title: "Mug", Price: "$10", URL: "shop.example.com/products/mug"}, &got, nil, "none")
	defer api.Close()
	t.Setenv("ANTHROPIC_BASE_URL", api.URL)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	g := uploadScreenshot(t, testApp(t))
	if g.URL != "https://shop.example.com/products/mug" || got["_search"] != nil {
		t.Fatalf("address bar URL should be used without a search: %q search=%v", g.URL, got["_search"] != nil)
	}
}

func TestPickFoundURL(t *testing.T) {
	found := map[string]bool{normalizeFoundURL("https://www.etsy.com/listing/123/mug?ref=x"): true}
	for reply, want := range map[string]string{
		"blah\nURL: https://etsy.com/listing/123/mug/?ref=x":    "https://etsy.com/listing/123/mug/?ref=x",
		"**URL: <https://www.etsy.com/listing/123/mug?ref=x>**": "https://www.etsy.com/listing/123/mug?ref=x",
		"URL: https://www.etsy.com/listing/999/other":           "",
		"URL: none":      "",
		"no answer line": "",
	} {
		if got := pickFoundURL(reply, found); got != want {
			t.Errorf("pickFoundURL(%q) = %q, want %q", reply, got, want)
		}
	}
	if !isSearchLink(searchLink("Mug", "Etsy")) || isSearchLink("https://etsy.com/x") {
		t.Error("isSearchLink")
	}
}
