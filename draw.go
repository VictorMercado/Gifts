package main

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"
	"net/http"
	"time"
)

// Number draw: members enter a room; once everyone is in (or someone in the
// room locks it early) each participant draws a number from 1..N, where N is
// the head count at lock time. Numbers never repeat: each draw picks at random
// from the numbers still free, inside one transaction, and the table carries a
// UNIQUE(event_id, number) constraint as a backstop.

var (
	errDrawLocked    = errors.New("Room locked. Drawing in progress.")
	errDrawNotLocked = errors.New("Room not locked. Draw starts once the room is locked.")
	errDrawTooFew    = errors.New("Minimum 2 participants required to lock the room.")
	errDrawNotIn     = errors.New("Not in the room. Locked rooms accept no new participants.")
)

// DrawEntry is one participant in the room.
type DrawEntry struct {
	Who    Person
	Number int // 0 = not drawn yet
	Mine   bool
}

// DrawRoom is the event's current draw, prepared for display.
type DrawRoom struct {
	Locked   bool
	N        int         // range upper bound, fixed at lock time
	Entries  []DrawEntry // join order (lobby/drawing), number order when complete
	Waiting  []Person    // members not in the room (lobby only)
	Members  int
	MeIn     bool
	Mine     int // this browser's number, 0 if none
	Drawn    int
	Complete bool
	CanReset bool
}

func (s *Store) drawLock(q interface {
	QueryRow(string, ...any) *sql.Row
}, eventID string) (n int, locked bool, err error) {
	err = q.QueryRow(`SELECT n FROM draws WHERE event_id=?`, eventID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return n, err == nil, err
}

// DrawState returns lock state and participants in join order.
func (s *Store) DrawState(eventID string) (n int, locked bool, entries []DrawEntry, err error) {
	if n, locked, err = s.drawLock(s.db, eventID); err != nil {
		return
	}
	rows, err := s.db.Query(`
		SELECT p.id, p.name, COALESCE(d.number, 0) FROM draw_entries d
		JOIN people p ON p.id = d.person_id
		WHERE d.event_id=? ORDER BY d.joined_at, p.id`, eventID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var e DrawEntry
		e.Who.EventID = eventID
		if err = rows.Scan(&e.Who.ID, &e.Who.Name, &e.Number); err != nil {
			return
		}
		entries = append(entries, e)
	}
	err = rows.Err()
	return
}

// JoinDraw puts a member in the room. It returns the head count after joining.
func (s *Store) JoinDraw(eventID string, personID int64) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, locked, err := s.drawLock(tx, eventID); err != nil || locked {
		if locked {
			return 0, errDrawLocked
		}
		return 0, err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO draw_entries(event_id, person_id, joined_at) VALUES(?,?,?)`,
		eventID, personID, time.Now().UnixNano()); err != nil {
		return 0, err
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM draw_entries WHERE event_id=?`, eventID).Scan(&count); err != nil {
		return 0, err
	}
	return count, tx.Commit()
}

func (s *Store) LeaveDraw(eventID string, personID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, locked, err := s.drawLock(tx, eventID); err != nil || locked {
		if locked {
			return errDrawLocked
		}
		return err
	}
	if _, err := tx.Exec(`DELETE FROM draw_entries WHERE event_id=? AND person_id=?`, eventID, personID); err != nil {
		return err
	}
	return tx.Commit()
}

// LockDraw closes the room; N becomes the head count. Locking twice is a no-op.
func (s *Store) LockDraw(eventID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, locked, err := s.drawLock(tx, eventID); err != nil || locked {
		return err
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM draw_entries WHERE event_id=?`, eventID).Scan(&count); err != nil {
		return err
	}
	if count < 2 {
		return errDrawTooFew
	}
	if _, err := tx.Exec(`INSERT INTO draws(event_id, n, locked_at) VALUES(?,?,?)`, eventID, count, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// DrawNumber assigns the participant a random number nobody else holds.
// Drawing again returns the number already held.
func (s *Store) DrawNumber(eventID string, personID int64) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n, locked, err := s.drawLock(tx, eventID)
	if err != nil {
		return 0, err
	}
	if !locked {
		return 0, errDrawNotLocked
	}
	var held sql.NullInt64
	err = tx.QueryRow(`SELECT number FROM draw_entries WHERE event_id=? AND person_id=?`, eventID, personID).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errDrawNotIn
	} else if err != nil {
		return 0, err
	}
	if held.Valid {
		return int(held.Int64), nil
	}
	taken := map[int]bool{}
	rows, err := tx.Query(`SELECT number FROM draw_entries WHERE event_id=? AND number IS NOT NULL`, eventID)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var v int
		rows.Scan(&v)
		taken[v] = true
	}
	rows.Close()
	var free []int
	for i := 1; i <= n; i++ {
		if !taken[i] {
			free = append(free, i)
		}
	}
	if len(free) == 0 { // only if a member was removed and re-added mid-draw
		return 0, errDrawLocked
	}
	k, err := rand.Int(rand.Reader, big.NewInt(int64(len(free))))
	if err != nil {
		return 0, err
	}
	num := free[k.Int64()]
	if _, err := tx.Exec(`UPDATE draw_entries SET number=?, drawn_at=? WHERE event_id=? AND person_id=?`,
		num, time.Now().Unix(), eventID, personID); err != nil {
		return 0, err
	}
	return num, tx.Commit()
}

// ResetDraw empties the room and unlocks it for a new round.
func (s *Store) ResetDraw(eventID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	tx.Exec(`DELETE FROM draw_entries WHERE event_id=?`, eventID)
	tx.Exec(`DELETE FROM draws WHERE event_id=?`, eventID)
	return tx.Commit()
}

// drawRoom builds the display state for this browser.
func (a *App) drawRoom(ev *Event, people []Person, me *Person, isHost bool) (*DrawRoom, error) {
	n, locked, entries, err := a.store.DrawState(ev.ID)
	if err != nil {
		return nil, err
	}
	d := &DrawRoom{Locked: locked, N: n, Members: len(people)}
	in := map[int64]bool{}
	for i := range entries {
		e := &entries[i]
		in[e.Who.ID] = true
		if me != nil && e.Who.ID == me.ID {
			e.Mine, d.MeIn, d.Mine = true, true, e.Number
		}
		if e.Number > 0 {
			d.Drawn++
		}
	}
	d.Complete = locked && len(entries) > 0 && d.Drawn == len(entries)
	if d.Complete { // final board reads 1..N
		for i := 1; i < len(entries); i++ {
			for j := i; j > 0 && entries[j].Number < entries[j-1].Number; j-- {
				entries[j], entries[j-1] = entries[j-1], entries[j]
			}
		}
	}
	if !locked {
		for _, p := range people {
			if !in[p.ID] {
				d.Waiting = append(d.Waiting, p)
			}
		}
	}
	d.Entries = entries
	d.CanReset = (locked || len(entries) > 0) && (isHost || (d.Complete && d.MeIn))
	return d, nil
}

func (a *App) drawData(w http.ResponseWriter, r *http.Request) (*Page, bool) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return nil, false
	}
	people, err := a.store.People(ev.ID)
	if err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	p := a.page(r, ev)
	p.People, p.Me = people, a.me(r, ev)
	if p.Draw, err = a.drawRoom(ev, people, p.Me, p.IsHost); err != nil {
		a.serverError(w, r, err)
		return nil, false
	}
	return p, true
}

func (a *App) drawPage(w http.ResponseWriter, r *http.Request) {
	p, ok := a.drawData(w, r)
	if !ok {
		return
	}
	p.Title = "Number draw · " + p.Event.Name
	rememberEvent(w, r, p.Event.ID)
	a.render(w, 200, "draw", p)
}

func (a *App) drawFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := a.drawData(w, r)
	if !ok {
		return
	}
	a.renderBlock(w, 200, "draw", "draw-room", p)
}

// drawAction handles join, leave, lock, pick and reset.
func (a *App) drawAction(w http.ResponseWriter, r *http.Request) {
	ev, ok := a.loadEvent(w, r)
	if !ok {
		return
	}
	me := a.me(r, ev)
	action := r.PathValue("action")
	if me == nil && !(action == "reset" && hostCookie(r, ev)) {
		a.fail(w, r, 403, "Identity required. Select your name in this event before entering the draw room.")
		return
	}
	var err error
	switch action {
	case "join":
		var count int
		if count, err = a.store.JoinDraw(ev.ID, me.ID); err == nil {
			// Everyone is in: lock automatically so drawing can start.
			if people, perr := a.store.People(ev.ID); perr == nil && count == len(people) && count >= 2 {
				err = a.store.LockDraw(ev.ID)
			}
		}
	case "leave":
		err = a.store.LeaveDraw(ev.ID, me.ID)
	case "lock":
		err = a.store.LockDraw(ev.ID)
	case "pick":
		_, err = a.store.DrawNumber(ev.ID, me.ID)
	case "reset":
		people, _ := a.store.People(ev.ID)
		d, derr := a.drawRoom(ev, people, me, hostCookie(r, ev))
		if derr != nil {
			err = derr
		} else if !d.CanReset {
			a.fail(w, r, 403, "Reset permitted for the host, or for participants once every number is drawn.")
			return
		} else {
			err = a.store.ResetDraw(ev.ID)
		}
	default:
		http.NotFound(w, r)
		return
	}
	switch {
	case errors.Is(err, errDrawLocked), errors.Is(err, errDrawNotLocked), errors.Is(err, errDrawTooFew), errors.Is(err, errDrawNotIn):
		if !isHTMX(r) {
			a.fail(w, r, 409, err.Error())
			return
		}
		// htmx: the room re-renders showing the current state.
	case err != nil:
		a.serverError(w, r, err)
		return
	default:
		a.broker.Publish(ev.ID, "draw")
	}
	if isHTMX(r) {
		a.drawFragment(w, r)
		return
	}
	redirect(w, r, "/e/"+ev.ID+"/draw")
}
