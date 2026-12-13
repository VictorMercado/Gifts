package main

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"io/fs"
	"net/url"
	"strings"
	"time"
	"unicode"
)

var funcs = template.FuncMap{
	"host":      hostOf,
	"isSearch":  isSearchLink,
	"initials":  initials,
	"hue":       func(id int64) int64 { return (id*67 + 20) % 360 },
	"nextMode":  nextMode,
	"modeLabel": modeLabel,
	"fmtDate":   fmtDate,
	"countdown": countdown,
	"answered":  sectionAnswered,
	"asset":     assetURL,
	"plural":    plural,
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

func initials(name string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		for _, r := range w {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				out = append(out, unicode.ToUpper(r))
				break
			}
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return string(out)
}

// Mode cycle for the header toggle: auto → dark → light → auto.
func nextMode(m string) string {
	switch m {
	case "":
		return "dark"
	case "dark":
		return "light"
	}
	return "auto"
}

func modeLabel(m string) string {
	switch m {
	case "dark":
		return "Dark"
	case "light":
		return "Light"
	}
	return "Auto"
}

func fmtDate(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return ""
	}
	if t.Year() == time.Now().Year() {
		return t.Format("Monday, Jan 2")
	}
	return t.Format("Monday, Jan 2, 2006")
}

func countdown(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return ""
	}
	y, m, day := time.Now().Date()
	today := time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
	days := int(t.Sub(today).Hours() / 24)
	switch {
	case days > 1:
		return "T-minus " + itoa(int64(days)) + " days"
	case days == 1:
		return "T-minus 1 day"
	case days == 0:
		return "Event day"
	}
	return ""
}

// assetURL returns a static file's URL with a hash of its contents, so
// browsers fetch a new copy whenever the file changes (they cache it otherwise).
var assetHashes = map[string]string{}

func assetURL(name string) string {
	return "/static/" + name + "?v=" + assetHashes[name]
}

func init() {
	// Every embedded static file (subfolders too) gets a content hash, so
	// URLs change whenever the file does and can be cached for a year.
	fs.WalkDir(staticFS, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if data, err := staticFS.ReadFile(path); err == nil {
			sum := sha256.Sum256(data)
			assetHashes[strings.TrimPrefix(path, "static/")] = hex.EncodeToString(sum[:5])
		}
		return nil
	})
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
