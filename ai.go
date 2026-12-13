package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// ---------- configuration ----------

const (
	settingAPIKey = "anthropic_api_key"
	settingModel  = "anthropic_model"
	defaultModel  = "claude-opus-5-5"
)

// Models offered in the admin portal.
var aiModels = []struct{ ID, Label string }{
	{"claude-opus-5-5", "Opus 5.5 · most accurate · ~1¢ each"},
	{"claude-haiku-5-5", "Haiku 5.5 · cheapest · <0.1¢ each"},
}

type AIConfig struct {
	Key    string
	Model  string
	Source string // "admin portal", "environment", or ""
	Base   string // optional API base URL override (tests)
}

func (c AIConfig) Enabled() bool { return c.Key != "" }

// MaskedKey shows just enough of the key to recognise it.
func (c AIConfig) MaskedKey() string {
	if len(c.Key) < 12 {
		return "••••"
	}
	return c.Key[:7] + "…" + c.Key[len(c.Key)-4:]
}

// aiConfig resolves credentials: a key saved in the admin portal wins over
// the ANTHROPIC_API_KEY environment variable.
func (a *App) aiConfig() AIConfig {
	c := AIConfig{Model: a.store.Setting(settingModel), Base: os.Getenv("ANTHROPIC_BASE_URL")}
	if c.Model == "" {
		c.Model = defaultModel
	}
	if k := a.store.Setting(settingAPIKey); k != "" {
		c.Key, c.Source = k, "admin portal"
	} else if k := os.Getenv("ANTHROPIC_API_KEY"); k != "" {
		c.Key, c.Source = k, "environment"
	}
	return c
}

func (c AIConfig) client() anthropic.Client {
	opts := []option.RequestOption{option.WithAPIKey(c.Key)}
	if c.Base != "" {
		opts = append(opts, option.WithBaseURL(c.Base))
	}
	return anthropic.NewClient(opts...)
}

// TestConnection checks the key and model without spending tokens.
func (c AIConfig) TestConnection(ctx context.Context) error {
	client := c.client()
	_, err := client.Models.Get(ctx, c.Model, anthropic.ModelGetParams{})
	return err
}

// ---------- screenshot reading ----------

type ScreenshotInfo struct {
	IsProduct   bool    `json:"is_product"`
	Title       string  `json:"title"`
	Price       string  `json:"price"`
	URL         string  `json:"url"`
	Store       string  `json:"store"`
	StoreDomain string  `json:"store_domain"`
	HasImageBox bool    `json:"has_image_box"`
	BoxX        float64 `json:"box_x"`
	BoxY        float64 `json:"box_y"`
	BoxWidth    float64 `json:"box_width"`
	BoxHeight   float64 `json:"box_height"`
}

var screenshotSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["is_product","title","price","url","store","store_domain","has_image_box","box_x","box_y","box_width","box_height"],
  "properties": {
    "is_product":    {"type": "boolean", "description": "True if the screenshot shows a product someone could buy."},
    "title":         {"type": "string",  "description": "The product's name as shown, without the store name. Empty if unknown."},
    "price":         {"type": "string",  "description": "The current selling price with its currency symbol, e.g. \"$24.99\". Empty if not visible."},
    "url":           {"type": "string",  "description": "The page address from the browser's address bar, exactly as visible. Empty if no address bar is visible."},
    "store":         {"type": "string",  "description": "The store or brand selling it, e.g. \"Target\". Empty if unknown."},
    "store_domain":  {"type": "string",  "description": "The store's website domain, e.g. \"target.com\". Empty if it can't be deduced."},
    "has_image_box": {"type": "boolean", "description": "True if the main product photo is visible."},
    "box_x":         {"type": "number",  "description": "Left edge of the main product photo, as a fraction (0-1) of the screenshot width."},
    "box_y":         {"type": "number",  "description": "Top edge of the main product photo, as a fraction (0-1) of the screenshot height."},
    "box_width":     {"type": "number",  "description": "Width of the main product photo, as a fraction (0-1) of the screenshot width."},
    "box_height":    {"type": "number",  "description": "Height of the main product photo, as a fraction (0-1) of the screenshot height."}
  }
}`)

const screenshotPrompt = `This is a screenshot someone took on their phone of a product they'd like as a gift, usually a store's product page.

Fill in the fields:
- title: the product's own name, as written on the page. Leave out the store name and marketing taglines.
- price: the price the item sells for right now, with its currency symbol. When a sale price and a crossed-out original price are both shown, use the sale price. Ignore shipping costs, "save $X" amounts, per-unit prices, and prices of other recommended products.
- url: copy the address shown in the browser's address bar, if there is one. Don't invent or complete a path you can't see.
- store: who sells it. Deduce it even without an address bar: logos, app or page layout, colors, fonts, button styles ("Add to Cart" vs "Add to Bag"), seller labels and shipping badges all identify stores.
- store_domain: that store's main website domain (e.g. "amazon.com", "target.com", "etsy.com"). Empty if the store can't be identified with reasonable confidence.
- image box: where the main product photo sits, so it can be cropped out. Use fractions of the full screenshot size.

If the screenshot isn't of a product, set is_product to false and leave the other fields empty.`

// ReadScreenshot sends a prepared JPEG to Claude and returns what it read.
func (c AIConfig) ReadScreenshot(ctx context.Context, jpegData []byte) (*ScreenshotInfo, error) {
	client := c.client()
	params := anthropic.BetaMessageNewParams{
		Model:     c.Model,
		MaxTokens: 16000,
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(
				anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
					Data:      base64.StdEncoding.EncodeToString(jpegData),
					MediaType: anthropic.BetaBase64ImageSourceMediaTypeImageJPEG,
				}),
				anthropic.NewBetaTextBlock(screenshotPrompt),
			),
		},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortLow, // a simple reading task
			Format: anthropic.BetaJSONOutputFormatParam{Schema: screenshotSchema},
		},
	}
	// Opus can hand a request it declines to a fallback model server-side.
	if c.Model == "claude-opus-5-5" {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	msg, err := client.Beta.Messages.New(ctx, params)
	if err != nil {
		return nil, err
	}
	if msg.StopReason == anthropic.BetaStopReasonRefusal {
		return nil, errors.New("the model declined to read this screenshot")
	}
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			var info ScreenshotInfo
			if err := json.Unmarshal([]byte(t.Text), &info); err != nil {
				return nil, fmt.Errorf("unreadable reply: %w", err)
			}
			return &info, nil
		}
	}
	return nil, errors.New("empty reply")
}

// ---------- product link lookup ----------

const findPrompt = `Find the web page where this product can be bought.

Product: %s
Store: %s
Price seen: %s

Search the web for it. Prefer the product's page on that store's own website. If that store's page can't be found, the manufacturer's or another major retailer's page for the same product is acceptable. Avoid search-results pages, category pages and review articles.

Finish with one final line, exactly:
URL: <product page address>
or, if no page for this exact product turned up:
URL: none
Only give an address that appeared in the search results.`

// FindProductURL uses web search to find where the product is sold. It only
// returns addresses that came back in the search results, so a made-up URL
// is never stored. "" means nothing reliable was found.
func (c AIConfig) FindProductURL(ctx context.Context, title, store, domain, price string) (string, error) {
	if store == "" {
		store = "unknown"
	}
	if domain != "" {
		store += " (" + domain + ")"
	}
	if price == "" {
		price = "unknown"
	}
	client := c.client()
	msgs := []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(
		anthropic.NewBetaTextBlock(fmt.Sprintf(findPrompt, title, store, price)))}
	found := map[string]bool{}
	var text strings.Builder
	// A server-side search loop can pause mid-turn; resume it a couple of times.
	for range 3 {
		msg, err := client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
			Model:     c.Model,
			MaxTokens: 4000,
			Messages:  msgs,
			Tools: []anthropic.BetaToolUnionParam{{OfWebSearchTool20260209: &anthropic.BetaWebSearchTool20260209Param{
				MaxUses:        anthropic.Int(3),
				AllowedCallers: []string{"direct"},
			}}},
			OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortLow},
		})
		if err != nil {
			return "", err
		}
		for _, block := range msg.Content {
			switch b := block.AsAny().(type) {
			case anthropic.BetaTextBlock:
				text.WriteString(b.Text)
				text.WriteString("\n")
			case anthropic.BetaWebSearchToolResultBlock:
				for _, r := range b.Content.OfBetaWebSearchResultBlockArray {
					found[normalizeFoundURL(r.URL)] = true
				}
			}
		}
		if msg.StopReason != anthropic.BetaStopReasonPauseTurn {
			break
		}
		msgs = append(msgs, msg.ToParam())
	}
	return pickFoundURL(text.String(), found), nil
}

// pickFoundURL takes the last "URL: ..." line of the reply and accepts it only
// if that address was among the search results.
func pickFoundURL(reply string, found map[string]bool) string {
	var answer string
	for _, line := range strings.Split(reply, "\n") {
		line = strings.Trim(strings.TrimSpace(line), "*`")
		if rest, ok := strings.CutPrefix(line, "URL:"); ok {
			answer = strings.Trim(strings.TrimSpace(rest), "<>*` ")
		}
	}
	if answer == "" || strings.EqualFold(answer, "none") || !found[normalizeFoundURL(answer)] {
		return ""
	}
	u, ok := validHTTPURL(answer)
	if !ok {
		return ""
	}
	return u.String()
}

func normalizeFoundURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	u.Fragment = ""
	return strings.ToLower(strings.TrimPrefix(u.Host, "www.")) + strings.TrimSuffix(u.EscapedPath(), "/") + "?" + u.RawQuery
}

// searchLink is the last resort: a Google search that should lead to the
// right store's product page.
func searchLink(title, store string) string {
	q := strings.TrimSpace(title + " " + store)
	if q == "" {
		return ""
	}
	return "https://www.google.com/search?q=" + url.QueryEscape(q)
}

// isSearchLink reports whether a gift link is a fallback search, not a product page.
func isSearchLink(raw string) bool {
	return strings.HasPrefix(raw, "https://www.google.com/search?")
}

// ---------- image helpers ----------

// decodeImage reads a JPEG, PNG, GIF or WebP.
func decodeImage(r io.Reader) (image.Image, error) {
	img, _, err := image.Decode(r)
	return img, err
}

// fitJPEG scales img down so its long edge is at most maxEdge and encodes it.
// Claude reads images best at ≤1568px on the long edge; it also keeps uploads small.
func fitJPEG(img image.Image, maxEdge int) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if long := max(w, h); long > maxEdge {
		scale := float64(maxEdge) / float64(long)
		dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
		img = dst
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes()
}

// cropProduct cuts the product photo out of the screenshot. It returns nil
// when the box looks implausible, so the caller keeps the whole screenshot.
func cropProduct(img image.Image, info *ScreenshotInfo) image.Image {
	if !info.HasImageBox || info.BoxWidth < 0.15 || info.BoxHeight < 0.05 ||
		info.BoxX < 0 || info.BoxY < 0 || info.BoxX+info.BoxWidth > 1.02 || info.BoxY+info.BoxHeight > 1.02 {
		return nil
	}
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	pad := 0.01
	r := image.Rect(
		b.Min.X+int((info.BoxX-pad)*W), b.Min.Y+int((info.BoxY-pad)*H),
		b.Min.X+int((info.BoxX+info.BoxWidth+pad)*W), b.Min.Y+int((info.BoxY+info.BoxHeight+pad)*H),
	).Intersect(b)
	if r.Dx() < 40 || r.Dy() < 40 {
		return nil
	}
	if sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return sub.SubImage(r)
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst
}

// screenshotURL accepts an address read from a screenshot only if it is a
// real product link (has a path); a bare "target.com" isn't worth keeping.
func screenshotURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, ok := validHTTPURL(raw)
	if !ok || !strings.Contains(u.Host, ".") || strings.Contains(raw, "…") || len(strings.Trim(u.Path, "/")) < 2 {
		return ""
	}
	return u.String()
}

// ---------- spoken "about me" answers ----------

// aboutSchema is built from the questionnaire: one string per question, and
// size dropdowns limited to their options (or "").
var aboutSchema = func() json.RawMessage {
	props := map[string]any{}
	var keys []string
	for _, s := range questionnaire {
		for _, q := range s.Questions {
			p := map[string]any{"type": "string", "description": q.Label}
			if q.Placeholder != "" {
				p["description"] = q.Label + ". Example of the style: " + q.Placeholder
			}
			if q.Kind == "select" {
				p["enum"] = append([]string{""}, q.Options...)
			}
			props[q.Key] = p
			keys = append(keys, q.Key)
		}
	}
	b, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": keys, "properties": props,
	})
	return b
}()

const aboutPrompt = `Someone is filling out an "about me" form so friends and family can choose gifts for them. Instead of typing, they spoke; their words were transcribed by speech recognition (so expect missing punctuation and the odd misheard word).

Fill every field of the form from what they said:
- Use their own words, tidied into a short, natural answer (e.g. "Forest green, navy"). Keep the useful detail (brands, flavors, team names); drop filler like "um" and "I guess".
- Only use what they actually said. Never guess or add ideas of your own.
- Their current answers are below. If they didn't talk about a field, return its current answer unchanged (or "" if it has none). If they did, update it: add to it when they're adding more, replace it when they correct or change it.
- Sizes: pick the matching option for dropdown fields; write other sizes the way they said them.
- Things they dislike or already own belong in "colors_avoid" or "have_plenty", not in the favorites.`

// ParseAbout turns a spoken transcript into questionnaire answers.
func (c AIConfig) ParseAbout(ctx context.Context, transcript string, current map[string]string) (map[string]string, error) {
	cur, _ := json.Marshal(current)
	client := c.client()
	params := anthropic.BetaMessageNewParams{
		Model:     c.Model,
		MaxTokens: 16000,
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(aboutPrompt +
				"\n\n<current_answers>\n" + string(cur) + "\n</current_answers>\n\n<transcript>\n" + transcript + "\n</transcript>")),
		},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortLow,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: aboutSchema},
		},
	}
	if c.Model == "claude-opus-5-5" {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	msg, err := client.Beta.Messages.New(ctx, params)
	if err != nil {
		return nil, err
	}
	if msg.StopReason == anthropic.BetaStopReasonRefusal {
		return nil, errors.New("the model declined to read this")
	}
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			out := map[string]string{}
			if err := json.Unmarshal([]byte(t.Text), &out); err != nil {
				return nil, fmt.Errorf("unreadable reply: %w", err)
			}
			return out, nil
		}
	}
	return nil, errors.New("empty reply")
}
