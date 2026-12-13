package main

import (
	"context"
	"image"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// readScreenshotUpload decodes the optional "screenshot" file of an add-gift
// form. It returns (nil, "") when no screenshot was attached.
func (a *App) readScreenshotUpload(r *http.Request) (image.Image, string) {
	file, hdr, err := r.FormFile("screenshot")
	if err != nil || hdr.Size == 0 {
		return nil, ""
	}
	defer file.Close()
	if !a.aiConfig().Enabled() {
		return nil, "Screenshot parsing offline. An admin must configure an Anthropic API key."
	}
	img, err := decodeImage(file)
	if err != nil {
		return nil, "Image decode failed. Supported formats: PNG, JPG, WebP, GIF."
	}
	return img, ""
}

func (a *App) saveJPEG(data []byte) (string, error) {
	name := randomID(12) + ".jpg"
	if err := os.WriteFile(filepath.Join(a.uploadDir, name), data, 0o644); err != nil {
		return "", err
	}
	return "/uploads/" + name, nil
}

// readScreenshot runs in the background: it asks Claude to read the
// screenshot, crops the product photo out of it, fills whatever the person
// left blank, and pushes the result to everyone over SSE.
func (a *App) readScreenshot(eventID string, giftID int64, img image.Image, sent []byte, screenshotPath string) {
	cfg := a.aiConfig()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	info, err := cfg.ReadScreenshot(ctx, sent)
	if err != nil {
		log.Printf("screenshot gift %d: %v", giftID, err)
	}

	g, gerr := a.store.giftByID(giftID)
	if gerr != nil {
		return // deleted meanwhile
	}
	if info != nil && info.IsProduct {
		fill(&g.Title, truncate(info.Title, 200))
		fill(&g.Price, truncate(info.Price, 32))
		fill(&g.URL, screenshotURL(info.URL))
		// Swap the full screenshot for a crop of just the product, unless the
		// person has changed the photo in the meantime.
		if g.ImageURL == screenshotPath {
			if crop := cropProduct(img, info); crop != nil {
				if p, err := a.saveJPEG(fitJPEG(crop, 900)); err == nil {
					g.ImageURL = p
					os.Remove(filepath.Join(a.uploadDir, filepath.Base(screenshotPath)))
				}
			}
		}
	}
	// No address bar: deduce the store and search the web for the product page.
	if g.URL == "" && info != nil && info.IsProduct && g.Title != "" {
		fctx, fcancel := context.WithTimeout(context.Background(), 75*time.Second)
		u, err := cfg.FindProductURL(fctx, g.Title, info.Store, info.StoreDomain, g.Price)
		fcancel()
		if err != nil {
			log.Printf("screenshot gift %d: link search: %v", giftID, err)
		}
		g.URL = u
	}
	// A product link may let the scraper fill any gaps.
	if g.URL != "" && (g.Title == "" || g.Price == "") {
		sctx, scancel := context.WithTimeout(context.Background(), 15*time.Second)
		if p, err := Scrape(sctx, g.URL); err == nil {
			fill(&g.Title, p.Title)
			fill(&g.Price, p.Price)
		}
		scancel()
	}
	// Last resort: a Google search that should lead to the right store.
	if g.URL == "" && info != nil && info.IsProduct && g.Title != "" {
		g.URL = searchLink(g.Title, info.Store)
	}
	if g.Title == "" {
		switch {
		case info != nil && info.Store != "":
			g.Title = "Item · " + truncate(info.Store, 60)
		case g.URL != "":
			g.Title = "Item · " + hostOf(g.URL)
		default:
			g.Title = "Item · from screenshot"
		}
	}
	g.Status = ""
	if info == nil || !info.IsProduct || g.Price == "" {
		g.Status = "failed"
	}
	if err := a.store.SaveGift(g); err != nil {
		log.Printf("screenshot save: %v", err)
		return
	}
	a.broker.Publish(eventID, "people", "gifts-"+itoa(g.PersonID))
}

// prepareScreenshot saves the screenshot (downscaled) and returns both the
// stored path and the JPEG bytes to send to the model.
func (a *App) prepareScreenshot(img image.Image) (path string, sent []byte, err error) {
	sent = fitJPEG(img, 1568)
	path, err = a.saveJPEG(sent)
	return path, sent, err
}
