package main

import (
	"fmt"
	"html/template"
	"time"
)

type Theme struct {
	Key       string
	Name      string
	Emoji     string
	Greeting  string
	Hue, Hue2 int    // accent hues; CSS derives light & dark palettes from them
	Particle  string // falling decoration ("" = none)
	Holiday   bool   // false = a season
}

func (t Theme) Vars() template.CSS {
	return template.CSS(fmt.Sprintf("--h:%d;--h2:%d", t.Hue, t.Hue2))
}

// Particles renders N decorations with pseudo-random (but stable) positions;
// the animation itself is pure CSS.
type particle struct {
	Char  string
	Style template.CSS
}

func (t Theme) Particles() []particle {
	if t.Particle == "" {
		return nil
	}
	chars := []rune(t.Particle)
	out := make([]particle, 12)
	for i := range out {
		x := (i*37 + 11) % 100
		dur := 11 + (i*7)%9
		delay := -((i * 53) % 20)
		size := 0.8 + float64((i*13)%7)/10
		out[i] = particle{
			Char:  string(chars[i%len(chars)]),
			Style: template.CSS(fmt.Sprintf("--x:%d%%;--d:%ds;--delay:%ds;--s:%.1frem", x, dur, delay, size)),
		}
	}
	return out
}

var themes = []Theme{
	{Key: "christmas", Name: "Christmas", Emoji: "🎄", Greeting: "Christmas protocol active", Hue: 355, Hue2: 145, Particle: "❄❅❆", Holiday: true},
	{Key: "newyear", Name: "New Year's", Emoji: "🎆", Greeting: "New Year rollover detected", Hue: 45, Hue2: 280, Particle: "✨✦", Holiday: true},
	{Key: "valentines", Name: "Valentine's Day", Emoji: "💝", Greeting: "Valentine's protocol active", Hue: 345, Hue2: 320, Particle: "♥❤", Holiday: true},
	{Key: "stpatricks", Name: "St. Patrick's Day", Emoji: "☘️", Greeting: "St. Patrick's protocol active", Hue: 140, Hue2: 50, Particle: "☘", Holiday: true},
	{Key: "easter", Name: "Easter", Emoji: "🐣", Greeting: "Easter protocol active", Hue: 285, Hue2: 95, Particle: "🌸", Holiday: true},
	{Key: "mothersday", Name: "Mother's Day", Emoji: "💐", Greeting: "Mother's Day protocol active", Hue: 330, Hue2: 140, Particle: "🌸", Holiday: true},
	{Key: "fathersday", Name: "Father's Day", Emoji: "👔", Greeting: "Father's Day protocol active", Hue: 210, Hue2: 30, Holiday: true},
	{Key: "july4", Name: "Independence Day", Emoji: "🎆", Greeting: "Independence Day protocol active", Hue: 222, Hue2: 355, Particle: "★✦", Holiday: true},
	{Key: "halloween", Name: "Halloween", Emoji: "🎃", Greeting: "Halloween protocol active", Hue: 28, Hue2: 275, Particle: "🦇", Holiday: true},
	{Key: "thanksgiving", Name: "Thanksgiving", Emoji: "🦃", Greeting: "Thanksgiving protocol active", Hue: 22, Hue2: 42, Particle: "🍂🍁", Holiday: true},
	{Key: "birthday", Name: "Birthday", Emoji: "🎂", Greeting: "Birthday protocol active", Hue: 300, Hue2: 190, Particle: "🎉✦", Holiday: true},
	{Key: "winter", Name: "Winter", Emoji: "❄️", Greeting: "Season: winter", Hue: 205, Hue2: 190, Particle: "❄❅"},
	{Key: "spring", Name: "Spring", Emoji: "🌷", Greeting: "Season: spring", Hue: 150, Hue2: 330, Particle: "🌸"},
	{Key: "summer", Name: "Summer", Emoji: "☀️", Greeting: "Season: summer", Hue: 190, Hue2: 40},
	{Key: "fall", Name: "Fall", Emoji: "🍂", Greeting: "Season: fall", Hue: 25, Hue2: 45, Particle: "🍂🍁"},
}

var themeByKey = func() map[string]Theme {
	m := map[string]Theme{}
	for _, t := range themes {
		m[t.Key] = t
	}
	return m
}()

// ThemeFor resolves a theme: an explicit key wins, otherwise today's holiday,
// otherwise the current (northern-hemisphere) season.
func ThemeFor(key string, now time.Time) Theme {
	if t, ok := themeByKey[key]; ok {
		return t
	}
	return themeByKey[autoThemeKey(now)]
}

func autoThemeKey(now time.Time) string {
	y, m, d := now.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	md := int(m)*100 + d
	in := func(from, to time.Time) bool { return !day.Before(from) && !day.After(to) }

	switch {
	case md >= 1227 || md <= 102:
		return "newyear"
	case md >= 1201 && md <= 1226:
		return "christmas"
	case md >= 207 && md <= 214:
		return "valentines"
	case md >= 313 && md <= 317:
		return "stpatricks"
	case in(easter(y).AddDate(0, 0, -6), easter(y).AddDate(0, 0, 1)):
		return "easter"
	case in(nthWeekday(y, time.May, time.Sunday, 2).AddDate(0, 0, -6), nthWeekday(y, time.May, time.Sunday, 2)):
		return "mothersday"
	case in(nthWeekday(y, time.June, time.Sunday, 3).AddDate(0, 0, -6), nthWeekday(y, time.June, time.Sunday, 3)):
		return "fathersday"
	case md >= 629 && md <= 704:
		return "july4"
	case md >= 1018 && md <= 1031:
		return "halloween"
	case in(nthWeekday(y, time.November, time.Thursday, 4).AddDate(0, 0, -7), nthWeekday(y, time.November, time.Thursday, 4).AddDate(0, 0, 1)):
		return "thanksgiving"
	}
	switch {
	case md >= 1221 || md < 320:
		return "winter"
	case md < 621:
		return "spring"
	case md < 922:
		return "summer"
	default:
		return "fall"
	}
}

func nthWeekday(y int, m time.Month, wd time.Weekday, n int) time.Time {
	t := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	for t.Weekday() != wd {
		t = t.AddDate(0, 0, 1)
	}
	return t.AddDate(0, 0, 7*(n-1))
}

// easter returns Western Easter Sunday (anonymous Gregorian algorithm).
func easter(y int) time.Time {
	a := y % 19
	b, c := y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return time.Date(y, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}
