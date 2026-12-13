package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	chatShown   = 150  // messages rendered (newest)
	chatMaxBody = 1000 // characters per message
)

// ChatLine is a message prepared for display.
type ChatLine struct {
	Message
	Who   Person // for the avatar
	Mine  bool   // sent by this browser's identity
	First bool   // first of a run by the same author: show name + avatar
	Ago   string
}

func (a *App) chatLines(ev *Event, me *Person) ([]ChatLine, error) {
	msgs, err := a.store.Messages(ev.ID, chatShown)
	if err != nil {
		return nil, err
	}
	now := a.now()
	lines := make([]ChatLine, len(msgs))
	for i, m := range msgs {
		l := ChatLine{Message: m, Who: Person{ID: m.PersonID, Name: m.Author}, Ago: ago(now, m.CreatedAt)}
		l.Mine = me != nil && m.PersonID == me.ID
		prev := i > 0 && msgs[i-1].Author == m.Author && msgs[i-1].PersonID == m.PersonID &&
			m.CreatedAt.Sub(msgs[i-1].CreatedAt) < 5*time.Minute
		l.First = !prev
		lines[i] = l
	}
	return lines, nil
}

// ago renders a compact relative time ("now", "5m", "3h", "2d", "Dec 12").
func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return t.Format("Jan 2")
}

func (a *App) chatPageData(w http.ResponseWriter, r *http.Request) (*Page, bool) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return nil, false
	}
	p := a.page(r, ev)
	p.Me = a.me(r, ev)
	lines, err := a.chatLines(ev, p.Me)
	if err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	p.Chat = lines
	return p, true
}

func (a *App) chatPage(w http.ResponseWriter, r *http.Request) {
	p, ok := a.chatPageData(w, r)
	if !ok {
		return
	}
	people, err := a.store.People(p.Event.ID)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	p.People = people
	p.Title = "Chat · " + p.Event.Name
	rememberEvent(w, r, p.Event.ID)
	a.render(w, 200, "chat", p)
}

func (a *App) chatFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := a.chatPageData(w, r)
	if !ok {
		return
	}
	a.renderBlock(w, 200, "chat", "chat-log", p)
}

func (a *App) postMessage(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	me := a.me(r, ev)
	if me == nil {
		a.fail(w, r, 403, "Identity required. Select your name in this event before transmitting messages.")
		return
	}
	body := strings.TrimSpace(strings.ReplaceAll(r.FormValue("body"), "\r\n", "\n"))
	if utf8.RuneCountInString(body) > chatMaxBody {
		body = string([]rune(body)[:chatMaxBody])
	}
	if body != "" {
		if _, err := a.store.AddMessage(ev.ID, me.ID, me.Name, body); err != nil {
			a.serverError(w, r, err)
			return
		}
		a.broker.Publish(ev.ID, "chat")
	}
	if isHTMX(r) {
		a.chatFragment(w, r)
		return
	}
	redirect(w, r, "/e/"+ev.ID+"/chat#chat-end")
}
