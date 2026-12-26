package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func TestNumberDraw(t *testing.T) {
	app := testApp(t)
	ev, _ := app.store.CreateEvent("Swap", "", "")
	const n = 12
	var ids []int64
	for i := 0; i < n; i++ {
		id, _ := app.store.AddPerson(ev.ID, "P"+itoa(int64(i)))
		ids = append(ids, id)
	}
	h := app.routes()
	post := func(pid int64, action string, host bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/e/"+ev.ID+"/draw/"+action, strings.NewReader(url.Values{}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if pid != 0 {
			req.AddCookie(&http.Cookie{Name: "me_" + ev.ID, Value: itoa(pid)})
		}
		if host {
			req.AddCookie(&http.Cookie{Name: "host_" + ev.ID, Value: ev.HostKey})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := post(0, "join", false); rec.Code != 403 {
		t.Fatalf("anonymous join: %d", rec.Code)
	}
	if rec := post(ids[0], "join", false); rec.Code != 303 {
		t.Fatalf("join: %d", rec.Code)
	}
	if rec := post(ids[0], "lock", false); rec.Code != 409 {
		t.Fatalf("lock with 1 participant should be refused: %d", rec.Code)
	}
	if rec := post(ids[0], "pick", false); rec.Code != 409 {
		t.Fatalf("pick before lock should be refused: %d", rec.Code)
	}

	// Everyone else joins; the last one in locks the room automatically.
	ch := app.broker.subscribe(ev.ID)
	defer app.broker.unsubscribe(ev.ID, ch)
	for _, id := range ids[1:] {
		post(id, "join", false)
	}
	if got := <-ch; got != "draw" {
		t.Fatalf("published %q", got)
	}
	nn, locked, _, _ := app.store.DrawState(ev.ID)
	if !locked || nn != n {
		t.Fatalf("auto-lock: locked=%v n=%d", locked, nn)
	}

	// Members cannot reset mid-draw.
	if rec := post(ids[0], "reset", false); rec.Code != 403 {
		t.Fatalf("member reset mid-draw: %d", rec.Code)
	}

	// Everyone draws at once: numbers must be exactly 1..n, no repeats.
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id int64) { defer wg.Done(); post(id, "pick", false) }(id)
	}
	wg.Wait()
	_, _, entries, _ := app.store.DrawState(ev.ID)
	seen := map[int]bool{}
	for _, e := range entries {
		if e.Number < 1 || e.Number > n || seen[e.Number] {
			t.Fatalf("bad or repeated number %d in %+v", e.Number, entries)
		}
		seen[e.Number] = true
	}
	if len(seen) != n {
		t.Fatalf("drew %d numbers, want %d", len(seen), n)
	}

	// Drawing twice keeps the same number.
	first := entries[0].Number
	post(entries[0].Who.ID, "pick", false)
	_, _, again, _ := app.store.DrawState(ev.ID)
	if again[0].Number != first {
		t.Fatal("second draw changed the number")
	}

	// Page shows the complete board and the viewer's own number.
	req := httptest.NewRequest("GET", "/e/"+ev.ID+"/draw", nil)
	req.AddCookie(&http.Cookie{Name: "me_" + ev.ID, Value: itoa(entries[0].Who.ID)})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	page := rec.Body.String()
	if !strings.Contains(page, "Complete") || !strings.Contains(page, `data-mine="`+itoa(int64(first))+`"`) || !strings.Contains(page, "New round") {
		t.Fatalf("complete page missing state:\n%s", page)
	}

	// Once complete, a participant may start a new round.
	if rec := post(ids[0], "reset", false); rec.Code != 303 {
		t.Fatalf("reset after complete: %d", rec.Code)
	}
	if _, locked, entries, _ := app.store.DrawState(ev.ID); locked || len(entries) != 0 {
		t.Fatal("reset should empty and unlock the room")
	}

	// Locked rooms refuse newcomers; host can reset any time.
	post(ids[0], "join", false)
	post(ids[1], "join", false)
	post(ids[0], "lock", false)
	if rec := post(ids[2], "join", false); rec.Code != 409 {
		t.Fatalf("join after lock: %d", rec.Code)
	}
	if rec := post(0, "reset", true); rec.Code != 303 {
		t.Fatalf("host reset: %d", rec.Code)
	}
}
