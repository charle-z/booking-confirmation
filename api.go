package main

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"
)

var validID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func validGuest(guest string) bool {
	if len(guest) > 254 || strings.ContainsAny(guest, "/?#") {
		return false
	}
	addr, err := mail.ParseAddress(guest)
	return err == nil && addr.Address == guest
}

//go:embed web/*
var web embed.FS

type desk chan func(*state)

func newAPI(s *state, ticks <-chan time.Time) (http.Handler, func()) {
	d := make(desk)
	done := make(chan struct{})
	// Let a waiting request run between deliveries, even during a mass reconnect.
	serveWaiting := func() bool {
		select {
		case action, open := <-d:
			if !open {
				return false
			}
			action(s)
		default:
		}
		return true
	}
	go func() {
		defer close(done)
		for {
			select {
			case action, ok := <-d:
				if !ok {
					return
				}
				action(s)
			case tick := <-ticks:
				s.sendDue(tick, time.Now, serveWaiting)
			}
		}
	}()
	mux := http.NewServeMux()
	for route, file := range map[string]string{"/{$}": "index.html", "/desk.css": "desk.css", "/desk.js": "desk.js"} {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, web, "web/"+file)
		})
	}
	mux.HandleFunc("POST /bookings", d.create)
	mux.HandleFunc("GET /{code}", d.lookup)
	mux.HandleFunc("GET /desk", d.recent)
	mux.HandleFunc("GET /desk/stats", d.stats)
	mux.HandleFunc("GET /devices/{guest}", d.channel)
	mux.HandleFunc("PUT /devices/{guest}", d.channel)
	return localOnly(mux), func() { close(d); <-done }
}

func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		landing := r.Method == http.MethodGet && r.URL.Path == "/"
		if (host != "127.0.0.1" && host != "localhost") || (!landing && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
			http.Error(w, "Local requests only", 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Hand off reads and writes to one owner. Socket I/O stays on the request goroutine.
func (d desk) query(w http.ResponseWriter, r *http.Request, fn func(*state) (int, any)) {
	var status int
	var body any
	ready := make(chan struct{})
	// Limit the queue wait. Once accepted, a write must finish.
	wait := time.NewTimer(5 * time.Second)
	defer wait.Stop()
	select {
	case d <- func(s *state) { status, body = fn(s); close(ready) }:
		<-ready
	case <-wait.C:
		w.Header().Set("Retry-After", "1")
		status, body = 503, map[string]string{"error": "Front desk busy. Retry with the same reservation ID."}
	case <-r.Context().Done():
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		http.Error(w, "Expected application/json", 415)
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "Expected one JSON object up to 2 KiB", 400)
		return false
	}
	return true
}

func (d desk) create(w http.ResponseWriter, r *http.Request) {
	var b booking
	if !decode(w, r, &b) {
		return
	}
	if !validID.MatchString(b.ID) || !validGuest(b.Guest) {
		http.Error(w, "Use a reservation ID and guest email", 400)
		return
	}
	d.query(w, r, func(s *state) (int, any) {
		fresh, err := s.book(b)
		switch {
		case errors.Is(err, errConflict):
			return 409, map[string]string{"error": errConflict.Error()}
		case errors.Is(err, errStorage):
			return 503, map[string]string{"error": "Storage unavailable. Restore it and restart before retrying the same ID."}
		case errors.Is(err, errExhausted):
			return 503, map[string]string{"error": "No confirmation codes left."}
		case err != nil:
			return 503, map[string]string{"error": "Could not allocate a code. Retry with the same ID."}
		case fresh:
			return 201, map[string]string{"status": "accepted"}
		default:
			return 200, map[string]string{"status": "already booked"}
		}
	})
}

func (d desk) lookup(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	d.query(w, r, func(s *state) (int, any) {
		if found := s.byCode[code]; found != nil {
			return 200, found.booking
		}
		return 404, map[string]string{"error": "Booking not found"}
	})
}

type summary struct {
	booking
	Attempts  int  `json:"attempts"`
	Confirmed bool `json:"confirmed"`
}

func (d desk) stats(w http.ResponseWriter, r *http.Request) {
	d.query(w, r, func(s *state) (int, any) {
		return 200, map[string]int{
			"bookings":      len(s.byID),
			"pending":       len(s.pending),
			"confirmed":     len(s.byID) - len(s.pending),
			"attempts":      s.attempts,
			"retries":       s.retries,
			"storageErrors": s.storageErrors,
		}
	})
}

func (d desk) recent(w http.ResponseWriter, r *http.Request) {
	d.query(w, r, func(s *state) (int, any) {
		rows := make([]summary, 0, len(s.order))
		for i := len(s.order) - 1; i >= 0; i-- {
			b := s.order[i]
			rows = append(rows, summary{b.booking, b.attempts, s.pending[b.ID] == nil})
		}
		return 200, rows
	})
}

func (d desk) channel(w http.ResponseWriter, r *http.Request) {
	guest := r.PathValue("guest")
	if !validGuest(guest) {
		http.Error(w, "Use a guest email", 400)
		return
	}
	var change *network
	if r.Method == http.MethodPut {
		if !decode(w, r, &change) {
			return
		}
		if change == nil {
			http.Error(w, "Expected connection settings", 400)
			return
		}
	}
	d.query(w, r, func(s *state) (int, any) {
		if change != nil {
			dev := s.device(guest)
			dev.network = *change
			if dev.network == (network{}) && len(dev.inbox) == 0 {
				delete(s.devices, guest)
			}
		}
		dev := s.devices[guest]
		if dev == nil {
			dev = &device{}
		}
		messages := make([]message, 0, len(dev.inbox))
		for _, m := range dev.inbox {
			messages = append(messages, m)
		}
		return 200, struct {
			network
			Messages []message `json:"messages"`
		}{dev.network, messages}
	})
}
