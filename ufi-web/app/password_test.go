package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func resetAuth(t *testing.T) {
	t.Helper()
	authMu.Lock()
	sessions = map[string]time.Time{}
	attempts = map[string]attempt{}
	authMu.Unlock()
	credMu.Lock()
	passDigest = nil
	passIterations = pbkdf2Iterations
	credGeneration = 0
	credMu.Unlock()
	credentialPath = t.TempDir() + "/pwd"
}

func apiCall(route string, c *http.Cookie, x any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(x)
	r := httptest.NewRequest("POST", "https://192.168.1.10:8443/api/"+route, strings.NewReader(string(b)))
	r.RemoteAddr = "192.168.1.21:1024"
	r.Header.Set("Origin", "https://192.168.1.10:8443")
	r.Header.Set("X-UFI", "1")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	serve(w, r)
	return w
}

func cookieFrom(w *httptest.ResponseRecorder) *http.Cookie {
	if cs := w.Result().Cookies(); len(cs) > 0 {
		return cs[0]
	}
	return nil
}

func TestPassword(t *testing.T) {
	resetAuth(t)
	old, next := random(12), random(12)
	if storePassword(old) != nil {
		t.Fatal("init")
	}
	call := func(route string, c *http.Cookie, x any, want int) *http.Cookie {
		w := apiCall(route, c, x)
		if w.Code != want {
			t.Fatalf("%s got %d expected %d", route, w.Code, want)
		}
		return cookieFrom(w)
	}
	a := call("login", nil, Login{"admin", old}, 200)
	b := call("login", nil, Login{"admin", old}, 200)
	P := PasswordChange{old, next, next}
	call("password", nil, P, 401)
	call("password", a, PasswordChange{"wrong", next, next}, 400)
	call("password", a, PasswordChange{old, next, old}, 400)
	call("password", a, PasswordChange{old, "short", "short"}, 400)
	call("password", a, PasswordChange{old, old, old}, 400)
	call("password", a, P, 200)
	call("password", b, P, 401)
	call("password", a, P, 401)
	credMu.Lock()
	passDigest = nil
	credMu.Unlock()
	if loadPassword() != nil {
		t.Fatal("reload")
	}
	call("login", nil, Login{"admin", old}, 401)
	call("login", nil, Login{"admin", next}, 200)
	st, _ := os.Stat(credentialPath)
	if st.Mode().Perm() != 0600 || st.Size() != 52 {
		t.Fatal("store")
	}
	if _, it, _ := currentCred(); it != pbkdf2Iterations {
		t.Fatal("iterations")
	}
}

func TestLegacyPasswordUpgrade(t *testing.T) {
	resetAuth(t)
	pw := random(12)
	salt := make([]byte, 16)
	rand.Read(salt)
	legacy := append(append([]byte{}, salt...), derive(pw, salt, legacyPBKDF2Iter)...)
	if err := os.WriteFile(credentialPath, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if loadPassword() != nil {
		t.Fatal("load legacy")
	}
	if _, it, _ := currentCred(); it != legacyPBKDF2Iter {
		t.Fatal("legacy iterations")
	}
	if w := apiCall("login", nil, Login{"admin", pw}); w.Code != 200 {
		t.Fatalf("legacy login code %d", w.Code)
	}
	b, err := os.ReadFile(credentialPath)
	if err != nil || len(b) != 52 || int(binary.BigEndian.Uint32(b[:4])) != pbkdf2Iterations {
		t.Fatal("legacy not upgraded")
	}
	if _, it, _ := currentCred(); it != pbkdf2Iterations {
		t.Fatal("iterations after upgrade")
	}
	if w := apiCall("login", nil, Login{"admin", pw}); w.Code != 200 {
		t.Fatalf("login after upgrade code %d", w.Code)
	}
}

func TestSessionPersists(t *testing.T) {
	resetAuth(t)
	pw := random(12)
	if storePassword(pw) != nil {
		t.Fatal("init")
	}
	w := apiCall("login", nil, Login{"admin", pw})
	if w.Code != 200 {
		t.Fatalf("login %d", w.Code)
	}
	c := cookieFrom(w)
	if c == nil || c.MaxAge != int(sessionTTL.Seconds()) {
		t.Fatalf("session cookie %+v", c)
	}
	st, err := os.Stat(sessionPath())
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("sessions file %v %v", st, err)
	}
	authMu.Lock()
	sessions = map[string]time.Time{}
	authMu.Unlock()
	loadSessions()
	if !sessionOK(t, c) {
		t.Fatal("session lost after restart")
	}
	w = apiCall("logout", c, map[string]any{})
	if w.Code != 200 {
		t.Fatalf("logout %d", w.Code)
	}
	authMu.Lock()
	sessions = map[string]time.Time{}
	authMu.Unlock()
	loadSessions()
	if sessionOK(t, c) {
		t.Fatal("logged out session restored")
	}
}

func TestMatchesOutsideAuthLock(t *testing.T) {
	resetAuth(t)
	pw := random(12)
	if storePassword(pw) != nil {
		t.Fatal("init")
	}
	authMu.Lock()
	defer authMu.Unlock()
	done := make(chan bool, 1)
	go func() { done <- matches(pw) }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("password should match")
		}
	case <-time.After(time.Second):
		t.Fatal("matches blocked on authMu")
	}
}

func sessionOK(t *testing.T, c *http.Cookie) bool {
	t.Helper()
	r := httptest.NewRequest("GET", "https://192.168.1.10:8443/api/session", nil)
	r.RemoteAddr = "192.168.1.21:1024"
	r.Header.Set("X-UFI", "1")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	serve(w, r)
	if w.Code != 200 {
		t.Fatalf("session status %d", w.Code)
	}
	var out map[string]any
	json.NewDecoder(w.Body).Decode(&out)
	ok, _ := out["ok"].(bool)
	return ok
}
