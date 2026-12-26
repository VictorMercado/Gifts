package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Event struct {
	ID        string
	Name      string
	Date      string // optional YYYY-MM-DD
	Theme     string // "" = automatic, by today's date
	HostKey   string
	CreatedAt time.Time
}

type Person struct {
	ID          int64
	EventID     string
	Name        string
	GiftCount   int
	AnswerCount int
}

type Gift struct {
	ID          int64
	PersonID    int64
	Title       string
	URL         string
	ImageURL    string
	Price       string
	Description string
	Priority    bool
	Status      string // "" ready, "fetching", "failed"
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Message is one line of an event's chat. Author keeps the name as it was
// when sent, so messages survive if the member is later removed.
type Message struct {
	ID        int64
	EventID   string
	PersonID  int64 // 0 if the member was removed
	Author    string
	Body      string
	CreatedAt time.Time
}

type Store struct{ db *sql.DB }

var ErrNotFound = errors.New("not found")

const schema = `
CREATE TABLE IF NOT EXISTS events (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  date TEXT NOT NULL DEFAULT '',
  theme TEXT NOT NULL DEFAULT '',
  host_key TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS people (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS people_event ON people(event_id);
CREATE TABLE IF NOT EXISTS gifts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  person_id INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  title TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL DEFAULT '',
  image_url TEXT NOT NULL DEFAULT '',
  price TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  priority INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS gifts_person ON gifts(person_id);
CREATE TABLE IF NOT EXISTS answers (
  person_id INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  question TEXT NOT NULL,
  answer TEXT NOT NULL,
  PRIMARY KEY (person_id, question)
);
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  person_id INTEGER REFERENCES people(id) ON DELETE SET NULL,
  author TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_event ON messages(event_id, id);
CREATE TABLE IF NOT EXISTS draws (
  event_id TEXT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
  n INTEGER NOT NULL,
  locked_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS draw_entries (
  event_id TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  person_id INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  number INTEGER,
  joined_at INTEGER NOT NULL,
  drawn_at INTEGER,
  PRIMARY KEY (event_id, person_id),
  UNIQUE (event_id, number)
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer; keeps things simple and safe.
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	// Anything left "fetching" by a previous crash/restart is stuck; mark it.
	db.Exec(`UPDATE gifts SET status='failed' WHERE status='fetching'`)
	return &Store{db: db}, nil
}

func randomID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// ---- events ----

func (s *Store) CreateEvent(name, date, theme string) (*Event, error) {
	e := &Event{ID: randomID(5), Name: name, Date: date, Theme: theme, HostKey: randomID(10), CreatedAt: time.Now()}
	_, err := s.db.Exec(`INSERT INTO events(id,name,date,theme,host_key,created_at) VALUES(?,?,?,?,?,?)`,
		e.ID, e.Name, e.Date, e.Theme, e.HostKey, e.CreatedAt.Unix())
	return e, err
}

func (s *Store) Event(id string) (*Event, error) {
	var e Event
	var ts int64
	err := s.db.QueryRow(`SELECT id,name,date,theme,host_key,created_at FROM events WHERE id=?`, id).
		Scan(&e.ID, &e.Name, &e.Date, &e.Theme, &e.HostKey, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	e.CreatedAt = time.Unix(ts, 0)
	return &e, err
}

func (s *Store) UpdateEvent(id, name, date, theme string) error {
	_, err := s.db.Exec(`UPDATE events SET name=?, date=?, theme=? WHERE id=?`, name, date, theme, id)
	return err
}

func (s *Store) DeleteEvent(id string) error {
	_, err := s.db.Exec(`DELETE FROM events WHERE id=?`, id)
	return err
}

// ---- people ----

func (s *Store) AddPerson(eventID, name string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO people(event_id,name,created_at) VALUES(?,?,?)`, eventID, name, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) People(eventID string) ([]Person, error) {
	rows, err := s.db.Query(`
		SELECT p.id, p.event_id, p.name, (SELECT COUNT(*) FROM gifts g WHERE g.person_id=p.id),
		  (SELECT COUNT(*) FROM answers a WHERE a.person_id=p.id)
		FROM people p WHERE p.event_id=? ORDER BY p.name COLLATE NOCASE`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.EventID, &p.Name, &p.GiftCount, &p.AnswerCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Person(eventID string, id int64) (*Person, error) {
	var p Person
	err := s.db.QueryRow(`SELECT id,event_id,name FROM people WHERE id=? AND event_id=?`, id, eventID).
		Scan(&p.ID, &p.EventID, &p.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

func (s *Store) RenamePerson(eventID string, id int64, name string) error {
	_, err := s.db.Exec(`UPDATE people SET name=? WHERE id=? AND event_id=?`, name, id, eventID)
	return err
}

func (s *Store) DeletePerson(eventID string, id int64) error {
	_, err := s.db.Exec(`DELETE FROM people WHERE id=? AND event_id=?`, id, eventID)
	return err
}

// ---- gifts ----

const giftCols = `id,person_id,title,url,image_url,price,description,priority,status,created_at,updated_at`

func scanGift(sc interface{ Scan(...any) error }) (*Gift, error) {
	var g Gift
	var c, u int64
	err := sc.Scan(&g.ID, &g.PersonID, &g.Title, &g.URL, &g.ImageURL, &g.Price, &g.Description, &g.Priority, &g.Status, &c, &u)
	g.CreatedAt, g.UpdatedAt = time.Unix(c, 0), time.Unix(u, 0)
	return &g, err
}

func (s *Store) Gifts(personID int64) ([]Gift, error) {
	rows, err := s.db.Query(`SELECT `+giftCols+` FROM gifts WHERE person_id=? ORDER BY priority DESC, created_at DESC, id DESC`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Gift
	for rows.Next() {
		g, err := scanGift(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// Gift loads a gift and verifies it belongs to the given event.
func (s *Store) Gift(eventID string, id int64) (*Gift, error) {
	g, err := scanGift(s.db.QueryRow(`SELECT `+giftCols+` FROM gifts
		WHERE id=? AND person_id IN (SELECT id FROM people WHERE event_id=?)`, id, eventID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return g, err
}

func (s *Store) giftByID(id int64) (*Gift, error) {
	g, err := scanGift(s.db.QueryRow(`SELECT `+giftCols+` FROM gifts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return g, err
}

func (s *Store) AddGift(g *Gift) error {
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO gifts(person_id,title,url,image_url,price,description,priority,status,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, g.PersonID, g.Title, g.URL, g.ImageURL, g.Price, g.Description, g.Priority, g.Status, now, now)
	if err != nil {
		return err
	}
	g.ID, err = res.LastInsertId()
	return err
}

func (s *Store) SaveGift(g *Gift) error {
	_, err := s.db.Exec(`UPDATE gifts SET title=?,url=?,image_url=?,price=?,description=?,priority=?,status=?,updated_at=? WHERE id=?`,
		g.Title, g.URL, g.ImageURL, g.Price, g.Description, g.Priority, g.Status, time.Now().Unix(), g.ID)
	return err
}

func (s *Store) DeleteGift(id int64) error {
	_, err := s.db.Exec(`DELETE FROM gifts WHERE id=?`, id)
	return err
}

// ---- settings (admin-managed key/value) ----

func (s *Store) Setting(key string) string {
	var v string
	s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	return v
}

func (s *Store) SetSetting(key, value string) error {
	if value == "" {
		_, err := s.db.Exec(`DELETE FROM settings WHERE key=?`, key)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

type EventSummary struct {
	Event
	People, Gifts int
}

func (s *Store) AllEvents() ([]EventSummary, error) {
	rows, err := s.db.Query(`
		SELECT e.id, e.name, e.date, e.theme, e.host_key, e.created_at,
		  (SELECT COUNT(*) FROM people p WHERE p.event_id=e.id),
		  (SELECT COUNT(*) FROM gifts g JOIN people p ON p.id=g.person_id WHERE p.event_id=e.id)
		FROM events e ORDER BY e.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventSummary
	for rows.Next() {
		var e EventSummary
		var ts int64
		if err := rows.Scan(&e.ID, &e.Name, &e.Date, &e.Theme, &e.HostKey, &ts, &e.People, &e.Gifts); err != nil {
			return nil, err
		}
		e.CreatedAt = time.Unix(ts, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- "about me" answers ----

func (s *Store) Answers(personID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT question, answer FROM answers WHERE person_id=?`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SaveAnswers replaces a person's answers; empty answers are removed.
func (s *Store) SaveAnswers(personID int64, answers map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM answers WHERE person_id=?`, personID); err != nil {
		return err
	}
	for k, v := range answers {
		if v == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO answers(person_id,question,answer) VALUES(?,?,?)`, personID, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- chat ----

func (s *Store) AddMessage(eventID string, personID int64, author, body string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO messages(event_id,person_id,author,body,created_at) VALUES(?,?,?,?,?)`,
		eventID, personID, author, body, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Messages returns the newest `limit` messages of an event, oldest first.
func (s *Store) Messages(eventID string, limit int) ([]Message, error) {
	rows, err := s.db.Query(`
		SELECT id, event_id, COALESCE(person_id, 0), author, body, created_at FROM (
		  SELECT * FROM messages WHERE event_id=? ORDER BY id DESC LIMIT ?
		) ORDER BY id`, eventID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var ts int64
		if err := rows.Scan(&m.ID, &m.EventID, &m.PersonID, &m.Author, &m.Body, &ts); err != nil {
			return nil, err
		}
		m.CreatedAt = time.Unix(ts, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) MessageCount(eventID string) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE event_id=?`, eventID).Scan(&n)
	return n
}
