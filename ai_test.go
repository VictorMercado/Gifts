package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeAnthropic answers /v1/messages like the real API and records the request.
func fakeAnthropic(t *testing.T, reply ScreenshotInfo, got *map[string]any) *httptest.Server {
	return fakeAnthropicSearch(t, reply, got, nil, "")
}

// fakeAnthropicSearch also answers web-search requests (those with tools):
// it returns the given search results and a final "URL: answer" line.
func fakeAnthropicSearch(t *testing.T, reply ScreenshotInfo, got *map[string]any, results []string, answer string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		json.Unmarshal(body, &req)
		var content []any
		if tools, ok := req["tools"]; ok {
			(*got)["_search"] = req
			(*got)["_tools"] = tools
			var rs []any
			for _, u := range results {
				rs = append(rs, map[string]any{"type": "web_search_result", "url": u, "title": "Result", "encrypted_content": "x", "page_age": ""})
			}
			content = []any{
				map[string]any{"type": "server_tool_use", "id": "srvtoolu_1", "name": "web_search", "input": map[string]any{"query": "q"}},
				map[string]any{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": rs},
				map[string]any{"type": "text", "text": "Found it.\n\nURL: " + answer},
			}
		} else {
			for k, v := range req {
				(*got)[k] = v
			}
			(*got)["_beta"] = r.Header.Get("anthropic-beta")
			(*got)["_key"] = r.Header.Get("Authorization")
			text, _ := json.Marshal(reply)
			content = []any{map[string]any{"type": "text", "text": string(text)}}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content": content, "stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 1500, "output_tokens": 80},
		})
	}))
}

func testApp(t *testing.T) *App {
	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "uploads"), 0o755)
	app := &App{store: store, broker: NewBroker(), uploadDir: filepath.Join(dir, "uploads"), now: time.Now}
	app.pages = mustParseTemplates()
	return app
}

func TestScreenshotToGift(t *testing.T) {
	req := map[string]any{}
	api := fakeAnthropic(t, ScreenshotInfo{
		IsProduct: true, Title: "Ember Mug 2", Price: "$129.95", URL: "ember.com/products/ember-mug-2",
		Store: "Ember", HasImageBox: true, BoxX: 0.1, BoxY: 0.2, BoxWidth: 0.8, BoxHeight: 0.3,
	}, &req)
	defer api.Close()
	t.Setenv("ANTHROPIC_BASE_URL", api.URL)
	t.Setenv("ANTHROPIC_API_KEY", "")

	app := testApp(t)
	app.store.SetSetting(settingAPIKey, "sk-ant-test-key-123456")
	ev, _ := app.store.CreateEvent("Test", "", "")
	pid, _ := app.store.AddPerson(ev.ID, "Alice")
	srv := httptest.NewServer(app.routes())
	defer srv.Close()

	// A 600x1300 "screenshot" with a red product photo where the box says.
	img := image.NewRGBA(image.Rect(0, 0, 600, 1300))
	for y := 260; y < 650; y++ {
		for x := 60; x < 540; x++ {
			img.Set(x, y, color.RGBA{200, 30, 30, 255})
		}
	}
	var pngBuf, body bytes.Buffer
	png.Encode(&pngBuf, img)
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("screenshot", "shot.png")
	fw.Write(pngBuf.Bytes())
	mw.Close()

	hreq, _ := http.NewRequest("POST", srv.URL+"/e/"+ev.ID+"/p/"+itoa(pid)+"/gifts", &body)
	hreq.Header.Set("Content-Type", mw.FormDataContentType())
	hreq.AddCookie(&http.Cookie{Name: "me_" + ev.ID, Value: itoa(pid)})
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil || resp.StatusCode >= 400 {
		t.Fatalf("upload failed: %v %v", err, resp.Status)
	}

	var g Gift
	for i := 0; i < 50; i++ {
		gifts, _ := app.store.Gifts(pid)
		if len(gifts) == 1 && gifts[0].Status != "fetching" {
			g = gifts[0]
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if g.Title != "Ember Mug 2" || g.Price != "$129.95" || g.URL != "https://ember.com/products/ember-mug-2" || g.Status != "" {
		t.Fatalf("gift not filled from screenshot: %+v", g)
	}

	// The product photo was cropped out: mostly red, landscape-ish.
	f, err := os.Open(filepath.Join(app.uploadDir, filepath.Base(g.ImageURL)))
	if err != nil {
		t.Fatalf("cropped image missing: %v", err)
	}
	crop, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if b := crop.Bounds(); b.Dx() <= b.Dy() {
		t.Errorf("expected a crop of the product, got %v", b)
	}
	if entries, _ := os.ReadDir(app.uploadDir); len(entries) != 1 {
		t.Errorf("expected the full screenshot to be replaced by the crop, have %d files", len(entries))
	}

	// What we sent to the API.
	if req["model"] != "claude-opus-5-5" || req["_key"] != "Bearer sk-ant-test-key-123456" {
		t.Errorf("model/key: %v %v", req["model"], req["_key"])
	}
	oc, _ := req["output_config"].(map[string]any)
	if oc["effort"] != "low" || oc["format"] == nil {
		t.Errorf("output_config: %v", oc)
	}
	if req["fallbacks"] != "default" || !strings.Contains(req["_beta"].(string), "server-side-fallback") {
		t.Errorf("fallbacks: %v beta=%v", req["fallbacks"], req["_beta"])
	}
	msgs, _ := req["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].([]any)
	if content[0].(map[string]any)["type"] != "image" {
		t.Errorf("first block should be the image: %v", content[0])
	}
}

func TestScreenshotWithoutKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	app := testApp(t)
	if app.aiConfig().Enabled() {
		t.Fatal("AI should be off without a key")
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-env")
	if c := app.aiConfig(); c.Source != "environment" {
		t.Fatalf("env key not used: %+v", c)
	}
	app.store.SetSetting(settingAPIKey, "sk-ant-portal")
	if c := app.aiConfig(); c.Key != "sk-ant-portal" || c.Source != "admin portal" {
		t.Fatalf("portal key should win: %+v", c)
	}
}

func TestScreenshotURL(t *testing.T) {
	cases := map[string]string{
		"target.com/p/cozy-socks/-/A-123": "https://target.com/p/cozy-socks/-/A-123",
		"target.com":                      "",
		"amazon.com/Kindle-Paperwhite…":   "",
		"":                                "",
	}
	for in, want := range cases {
		if got := screenshotURL(in); got != want {
			t.Errorf("screenshotURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPasswordHash(t *testing.T) {
	h := hashPassword("correct horse battery")
	if !checkPassword(h, "correct horse battery") || checkPassword(h, "wrong") {
		t.Fatal("password check broken")
	}
}

func TestVoiceFillsAboutForm(t *testing.T) {
	var got map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &got)
		reply := map[string]string{}
		for k := range questionKeys {
			reply[k] = ""
		}
		reply["colors"] = "Forest green, navy" // updated
		reply["candy"] = "Reese’s"             // unchanged from current
		reply["size_shirt"] = "L"              // new
		reply["size_sweater"] = "Enormous"     // invalid → dropped
		reply["hobbies"] = "Hiking, sourdough" // new
		text, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_v", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content":     []any{map[string]any{"type": "text", "text": string(text)}},
			"stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	defer api.Close()
	t.Setenv("ANTHROPIC_BASE_URL", api.URL)
	app := testApp(t)
	app.store.SetSetting(settingAPIKey, "sk-ant-test")
	ev, _ := app.store.CreateEvent("T", "", "")
	pid, _ := app.store.AddPerson(ev.ID, "Ann")
	srv := httptest.NewServer(app.routes())
	defer srv.Close()

	form := "transcript=" + "I+like+forest+green+and+navy%2C+large+shirt%2C+I+hike+and+bake+sourdough" +
		"&colors=green&candy=Reese%E2%80%99s"
	req, _ := http.NewRequest("POST", srv.URL+"/e/"+ev.ID+"/p/"+itoa(pid)+"/about/voice", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "me_" + ev.ID, Value: itoa(pid)})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	html, _ := io.ReadAll(resp.Body)
	page := string(html)

	if !strings.Contains(page, `id="about-fields"`) || strings.Contains(page, "<html") {
		t.Fatalf("expected just the fields fragment, got %.200s", page)
	}
	for _, want := range []string{`value="Forest green, navy"`, `<option selected>L</option>`, "Hiking, sourdough", "3 fields updated"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(page, "Enormous") {
		t.Error("invalid dropdown value leaked through")
	}
	if n := strings.Count(page, "✨ updated"); n != 3 {
		t.Errorf("expected 3 highlighted answers, got %d", n)
	}
	if saved, _ := app.store.Answers(pid); len(saved) != 0 {
		t.Errorf("voice fill-in must not save by itself; saved %v", saved)
	}
	// The model saw the unsaved form values and the transcript.
	msgs := got["messages"].([]any)
	prompt := msgs[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(prompt, `"colors":"green"`) || !strings.Contains(prompt, "sourdough") {
		t.Errorf("prompt missing current answers or transcript")
	}
}
