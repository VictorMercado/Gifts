package main

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Admin access, in order of precedence:
//  1. ADMIN_PASSWORD environment variable (nothing stored), or
//  2. a password set through /admin/setup, stored as a PBKDF2 hash.
// Until one exists, a one-time setup link is printed to the server log, so
// nobody who merely finds /admin can claim it.

const (
	settingAdminHash = "admin_password_hash"
	settingSecret    = "admin_session_secret"
	adminCookie      = "admin"
	adminSession     = 30 * 24 * time.Hour
)

type AdminView struct {
	LoggedIn   bool
	NeedsSetup bool
	EnvManaged bool // password comes from ADMIN_PASSWORD
	SetupToken string
	AI         AIConfig
	Models     []struct{ ID, Label string }
	Events     []EventSummary
	Notice     string
	Problem    string
}

type adminAuth struct {
	mu         sync.Mutex
	setupToken string
	failures   int
	lockedTill time.Time
}

func (a *App) initAdmin(addr string) {
	if os.Getenv("ADMIN_PASSWORD") != "" || a.store.Setting(settingAdminHash) != "" {
		return
	}
	a.admin.setupToken = randomID(16)
	host := addr
	if strings.HasPrefix(host, ":") {
		host = "localhost" + host
	}
	log.Printf("🔑 Admin setup (one-time link): http://%s/admin/setup?token=%s", host, a.admin.setupToken)
}

// ---------- passwords & sessions ----------

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	const iter = 600_000
	key, _ := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iter, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func checkPassword(stored, pw string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 {
		return false
	}
	iter, _ := strconv.Atoi(parts[1])
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || iter < 1 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

func (a *App) sessionSecret() []byte {
	s := a.store.Setting(settingSecret)
	if s == "" {
		s = randomID(32)
		a.store.SetSetting(settingSecret, s)
	}
	return []byte(s)
}

func (a *App) sign(exp int64) string {
	m := hmac.New(sha256.New, a.sessionSecret())
	fmt.Fprint(m, exp)
	return hex.EncodeToString(m.Sum(nil))
}

func (a *App) isAdmin(r *http.Request) bool {
	c, err := r.Cookie(adminCookie)
	if err != nil {
		return false
	}
	expStr, sig, ok := strings.Cut(c.Value, ".")
	exp, _ := strconv.ParseInt(expStr, 10, 64)
	return ok && time.Now().Unix() < exp && hmac.Equal([]byte(sig), []byte(a.sign(exp)))
}

func (a *App) startAdminSession(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().Add(adminSession).Unix()
	setCookie(w, r, adminCookie, fmt.Sprintf("%d.%s", exp, a.sign(exp)), int(adminSession.Seconds()))
}

// ---------- handlers ----------

func (a *App) adminPage(w http.ResponseWriter, r *http.Request, notice, problem string) {
	p := a.page(r, nil)
	p.Title = "Admin"
	v := &AdminView{
		LoggedIn:   a.isAdmin(r),
		EnvManaged: os.Getenv("ADMIN_PASSWORD") != "",
		Notice:     notice,
		Problem:    problem,
	}
	v.NeedsSetup = !v.EnvManaged && a.store.Setting(settingAdminHash) == ""
	if v.LoggedIn {
		v.AI = a.aiConfig()
		v.Models = aiModels
		var err error
		if v.Events, err = a.store.AllEvents(); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	p.Admin = v
	status := 200
	if problem != "" {
		status = 400
	}
	a.render(w, status, "admin", p)
}

func (a *App) adminHome(w http.ResponseWriter, r *http.Request) {
	notice := map[string]string{
		"saved": "Settings committed.", "ok": "Connection verified. AI modules online.",
		"welcome": "Authenticated.", "pw": "Password rotated. Other sessions terminated.",
	}[r.URL.Query().Get("m")]
	a.adminPage(w, r, notice, "")
}

func (a *App) adminSetupPage(w http.ResponseWriter, r *http.Request) {
	if a.admin.setupToken == "" || r.URL.Query().Get("token") != a.admin.setupToken {
		a.fail(w, r, 403, "Setup token invalid or consumed. Current token: see server log.")
		return
	}
	p := a.page(r, nil)
	p.Title = "Admin setup"
	p.Admin = &AdminView{NeedsSetup: true, SetupToken: a.admin.setupToken}
	a.render(w, 200, "admin", p)
}

func (a *App) adminSetup(w http.ResponseWriter, r *http.Request) {
	a.admin.mu.Lock()
	defer a.admin.mu.Unlock()
	if a.admin.setupToken == "" || subtle.ConstantTimeCompare([]byte(r.FormValue("token")), []byte(a.admin.setupToken)) != 1 {
		a.fail(w, r, 403, "Setup token invalid or consumed.")
		return
	}
	pw := r.FormValue("password")
	if len(pw) < 10 {
		a.fail(w, r, 400, "Password rejected: minimum length is 10 characters.")
		return
	}
	if err := a.store.SetSetting(settingAdminHash, hashPassword(pw)); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.admin.setupToken = ""
	a.startAdminSession(w, r)
	redirect(w, r, "/admin?m=welcome")
}

func (a *App) adminLogin(w http.ResponseWriter, r *http.Request) {
	a.admin.mu.Lock()
	if time.Now().Before(a.admin.lockedTill) {
		a.admin.mu.Unlock()
		a.adminPage(w, r, "", "Rate limit reached. Login locked for 60 seconds.")
		return
	}
	a.admin.mu.Unlock()

	pw := r.FormValue("password")
	ok := false
	if env := os.Getenv("ADMIN_PASSWORD"); env != "" {
		ok = subtle.ConstantTimeCompare([]byte(pw), []byte(env)) == 1
	} else if h := a.store.Setting(settingAdminHash); h != "" {
		ok = checkPassword(h, pw)
	}
	if !ok {
		a.admin.mu.Lock()
		a.admin.failures++
		if a.admin.failures >= 5 {
			a.admin.failures, a.admin.lockedTill = 0, time.Now().Add(time.Minute)
		}
		a.admin.mu.Unlock()
		time.Sleep(500 * time.Millisecond)
		a.adminPage(w, r, "", "Authentication failed.")
		return
	}
	a.admin.mu.Lock()
	a.admin.failures = 0
	a.admin.mu.Unlock()
	a.startAdminSession(w, r)
	redirect(w, r, "/admin?m=welcome")
}

func (a *App) adminLogout(w http.ResponseWriter, r *http.Request) {
	setCookie(w, r, adminCookie, "", -1)
	redirect(w, r, "/admin")
}

func (a *App) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !a.isAdmin(r) {
		redirect(w, r, "/admin")
		return false
	}
	return true
}

func (a *App) adminSaveAI(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if key := strings.TrimSpace(r.FormValue("api_key")); key != "" {
		if !strings.HasPrefix(key, "sk-ant-") {
			a.adminPage(w, r, "", "Invalid key format. Anthropic keys begin with sk-ant-.")
			return
		}
		a.store.SetSetting(settingAPIKey, key)
	}
	if r.FormValue("remove_key") != "" {
		a.store.SetSetting(settingAPIKey, "")
	}
	model := r.FormValue("model")
	for _, m := range aiModels {
		if m.ID == model {
			a.store.SetSetting(settingModel, model)
		}
	}
	redirect(w, r, "/admin?m=saved")
}

func (a *App) adminTestAI(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	cfg := a.aiConfig()
	if !cfg.Enabled() {
		a.adminPage(w, r, "", "No API key configured.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := cfg.TestConnection(ctx); err != nil {
		log.Printf("admin AI test: %v", err)
		a.adminPage(w, r, "", "Connection failed: "+truncate(err.Error(), 200))
		return
	}
	redirect(w, r, "/admin?m=ok")
}

func (a *App) adminChangePassword(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if os.Getenv("ADMIN_PASSWORD") != "" {
		a.adminPage(w, r, "", "Password is controlled by the ADMIN_PASSWORD environment variable.")
		return
	}
	pw := r.FormValue("password")
	if len(pw) < 10 {
		a.adminPage(w, r, "", "Password rejected: minimum length is 10 characters.")
		return
	}
	a.store.SetSetting(settingAdminHash, hashPassword(pw))
	a.store.SetSetting(settingSecret, "") // signs out every other admin session
	a.startAdminSession(w, r)
	redirect(w, r, "/admin?m=pw")
}
