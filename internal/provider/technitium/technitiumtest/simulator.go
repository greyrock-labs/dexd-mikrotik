// Package technitiumtest provides an in-process fake of the Technitium DNS
// Server HTTP API for tests. It does not import the package under test.
package technitiumtest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Zone is the only zone the simulator serves.
const Zone = "example.com"

const (
	user       = "dexd"
	pass       = "secret"
	apiToken   = "static-api-token"
	version    = "14.0"
	defaultTTL = 3600

	PathLogin  = "/api/user/login"
	PathList   = "/api/zones/records/get"
	PathAdd    = "/api/zones/records/add"
	PathUpdate = "/api/zones/records/update"
	PathDelete = "/api/zones/records/delete"
)

// Record is a record held by the simulator. Value is the address, CNAME
// target or TXT text, depending on Type.
type Record struct {
	Name, Type, Value, Comments string
	TTL                         int
	Disabled                    bool
}

// Request is a recorded HTTP request.
type Request struct {
	Method string
	Path   string
	Query  string // raw URL query; the client should never send one
	Form   url.Values
	Auth   string // raw Authorization header
}

// Sim is a fake Technitium server.
type Sim struct {
	URL string
	// Delay is applied before every response.
	Delay time.Duration

	srv      *httptest.Server
	mu       sync.Mutex
	records  []Record
	requests []Request
	sessions map[string]bool
	failNext map[string]string
}

// New starts a TLS simulator that stops with the test.
func New(t testing.TB) *Sim {
	t.Helper()
	s := &Sim{sessions: map[string]bool{}, failNext: map[string]string{}}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.handle))
	s.URL = s.srv.URL
	t.Cleanup(s.srv.Close)
	return s
}

// Username returns the accepted username.
func (s *Sim) Username() string { return user }

// Password returns the accepted password.
func (s *Sim) Password() string { return pass }

// APIToken returns a non-expiring token that is always accepted.
func (s *Sim) APIToken() string { return apiToken }

// Seed adds records as they would be stored. Names are used verbatim.
func (s *Sim) Seed(rs ...Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, rs...)
}

// Records returns a copy of the stored records.
func (s *Sim) Records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.records...)
}

// Requests returns a copy of the recorded requests.
func (s *Sim) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// ExpireSessions invalidates every session token issued by login.
func (s *Sim) ExpireSessions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = map[string]bool{}
}

// FailNext makes the next call to path answer HTTP 200 with
// {"status":"error","errorMessage":message}.
func (s *Sim) FailNext(path, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext[path] = message
}

func (s *Sim) handle(w http.ResponseWriter, r *http.Request) {
	if s.Delay > 0 {
		time.Sleep(s.Delay)
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	form := r.PostForm

	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		Form: form, Auth: r.Header.Get("Authorization"),
	})

	if msg, ok := s.failNext[r.URL.Path]; ok {
		delete(s.failNext, r.URL.Path)
		writeErr(w, msg)
		return
	}

	if r.URL.Path == PathLogin {
		if form.Get("user") != user || form.Get("pass") != pass {
			writeErr(w, "Invalid username or password: "+form.Get("user"))
			return
		}
		tok := newToken()
		s.sessions[tok] = true
		writeJSON(w, map[string]any{
			"status": "ok", "username": user, "token": tok,
			"info": map[string]any{"version": version, "defaultRecordTtl": defaultTTL},
		})
		return
	}

	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok != apiToken && !s.sessions[tok] {
		writeJSON(w, map[string]any{"status": "invalid-token", "errorMessage": "Invalid token or session expired."})
		return
	}

	switch r.URL.Path {
	case PathList:
		s.list(w, form)
	case PathAdd:
		s.add(w, form)
	case PathUpdate:
		s.update(w, form)
	case PathDelete:
		s.delete(w, form)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Sim) list(w http.ResponseWriter, form url.Values) {
	if form.Get("zone") != Zone || form.Get("domain") != Zone || form.Get("listZone") != "true" {
		writeErr(w, "No such zone was found: "+form.Get("zone"))
		return
	}
	recs := make([]map[string]any, 0, len(s.records))
	for _, rec := range s.records {
		recs = append(recs, map[string]any{
			"disabled": rec.Disabled, "name": rec.Name, "type": rec.Type,
			"ttl": rec.TTL, "comments": rec.Comments, "rData": rdata(rec),
		})
	}
	writeJSON(w, map[string]any{
		"status": "ok",
		"response": map[string]any{
			"zone":    map[string]any{"name": Zone, "type": "Forwarder", "disabled": false},
			"records": recs,
		},
	})
}

func (s *Sim) add(w http.ResponseWriter, form url.Values) {
	if form.Get("overwrite") == "true" {
		writeErr(w, "overwrite not allowed in tests")
		return
	}
	rec := Record{
		Name: form.Get("domain"), Type: form.Get("type"),
		Comments: form.Get("comments"), TTL: defaultTTL,
	}
	if v := form.Get("ttl"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, "invalid ttl")
			return
		}
		rec.TTL = n
	}
	v, ok := valueField(rec.Type, form, false)
	if !ok {
		writeErr(w, "missing value for "+rec.Type)
		return
	}
	rec.Value = v
	for _, e := range s.records {
		if e.Name == rec.Name && e.Type == rec.Type && (e.Value == rec.Value || rec.Type == "CNAME") {
			writeErr(w, "Cannot add record: record already exists.")
			return
		}
	}
	s.records = append(s.records, rec)
	writeJSON(w, map[string]any{"status": "ok", "response": map[string]any{}})
}

func (s *Sim) update(w http.ResponseWriter, form url.Values) {
	i := s.find(form)
	if i < 0 {
		writeErr(w, "Cannot update record: record does not exist.")
		return
	}
	rec := &s.records[i]
	if v, ok := valueField(rec.Type, form, true); ok {
		rec.Value = v
	}
	rec.TTL = defaultTTL // Technitium resets a missing ttl to its default
	if v := form.Get("ttl"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, "invalid ttl")
			return
		}
		rec.TTL = n
	}
	rec.Disabled = form.Get("disable") == "true"
	rec.Comments = form.Get("comments")
	writeJSON(w, map[string]any{"status": "ok", "response": map[string]any{}})
}

func (s *Sim) delete(w http.ResponseWriter, form url.Values) {
	i := s.find(form)
	if i < 0 {
		writeErr(w, "Cannot delete record: record does not exist.")
		return
	}
	s.records = append(s.records[:i], s.records[i+1:]...)
	writeJSON(w, map[string]any{"status": "ok", "response": map[string]any{}})
}

// find matches name, type and the exact current value (any value for CNAME).
func (s *Sim) find(form url.Values) int {
	name, typ := form.Get("domain"), form.Get("type")
	cur, _ := valueField(typ, form, false)
	for i, e := range s.records {
		if e.Name != name || e.Type != typ {
			continue
		}
		if typ == "CNAME" || e.Value == cur {
			return i
		}
	}
	return -1
}

// valueField reads the current (newValue=false) or new value for a type.
func valueField(typ string, form url.Values, newValue bool) (string, bool) {
	var key string
	switch typ {
	case "A":
		key = "ipAddress"
		if newValue {
			key = "newIpAddress"
		}
	case "CNAME":
		key = "cname"
	case "TXT":
		key = "text"
		if newValue {
			key = "newText"
		}
	default:
		return "", false
	}
	if !form.Has(key) {
		return "", false
	}
	return form.Get(key), true
}

func rdata(rec Record) map[string]any {
	switch rec.Type {
	case "A":
		return map[string]any{"ipAddress": rec.Value}
	case "CNAME":
		return map[string]any{"cname": rec.Value}
	case "TXT":
		return map[string]any{"text": rec.Value, "splitText": false}
	case "MX":
		return map[string]any{"preference": 10, "exchange": rec.Value}
	default:
		return map[string]any{"value": rec.Value}
	}
}

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, msg string) {
	writeJSON(w, map[string]any{"status": "error", "errorMessage": msg})
}
