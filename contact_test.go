package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const sms = "+12025550123"

func TestChangeContactAcrossLostReceiptAndRestart(t *testing.T) {
	var events []event
	appendEvent := func(e event) error { events = append(events, e); return nil }
	tick := make(chan time.Time)
	start := func() (func(string, string, string, int) string, func()) {
		s := newState(appendEvent)
		for _, e := range events {
			if err := s.restore(e); err != nil {
				t.Fatal(err)
			}
		}
		s.draw = func() (string, error) { return "abc12", nil }
		h, stop := newAPI(s, tick)
		return func(method, path, body string, want int) string {
			t.Helper()
			w := request(h, method, path, body)
			if w.Code != want {
				t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body)
			}
			return w.Body.String()
		}, stop
	}
	const change = "/bookings/R123/contact"
	const book = `{"reservationId":"R123","guest":"ana@example.com"}`
	const update = `{"guest":"+12025550123","version":1}`
	const old = "/devices/ana@example.com"
	const current = "/devices/%2B12025550123"
	now := time.Now()
	do, stop := start()
	do("PUT", change, update, 404)
	do("PUT", old, `{"offline":true}`, 200)
	do("POST", "/bookings", book, 201)
	tick <- now
	for _, input := range []string{`{"guest":"bad","version":1}`, `{"guest":"+12025550123"}`, `{"guest":"+12025550123","version":0}`} {
		do("PUT", change, input, 400)
	}
	if got := do("PUT", change, update, 200); strings.Contains(got, "abc12") || !strings.Contains(got, `"version":2`) {
		t.Fatal(got)
	}
	do("PUT", change, update, 200)
	do("POST", "/bookings", book, 409)
	stop()

	do, stop = start()
	do("PUT", current, `{"dropNextAck":true}`, 200)
	tick <- now
	if got := do("GET", current, "", 200); strings.Count(got, "abc12") != 1 {
		t.Fatal(got)
	}
	if got := do("GET", "/desk", "", 200); !strings.Contains(got, `"confirmed":false`) || !strings.Contains(got, `"received":true`) {
		t.Fatal(got)
	}
	stop()

	do, stop = start()
	defer stop()
	back := `{"guest":"ana@example.com","version":2}`
	do("PUT", change, back, 409)
	tick <- now.Add(time.Minute)
	do("PUT", change, back, 409)
	if got := do("GET", "/abc12", "", 200); !strings.Contains(got, sms) {
		t.Fatal(got)
	}
	if got := do("GET", old, "", 200); strings.Contains(got, "abc12") {
		t.Fatal(got)
	}
	if got := do("GET", current, "", 200); strings.Count(got, "abc12") != 1 {
		t.Fatal(got)
	}
	if got := do("GET", "/desk", "", 200); !strings.Contains(got, `"confirmed":true`) {
		t.Fatal(got)
	}
	if len(events) != 4 {
		t.Fatal(events)
	}
}

func TestContactInput(t *testing.T) {
	s := newState(func(event) error { return nil })
	h, stop := newAPI(s, nil)
	defer stop()
	for i, tc := range []struct {
		guest  string
		status int
	}{
		{sms, 201}, {"+tag@example.com", 201}, {"+0123456789", 400}, {"+12", 400},
		{"+1202555012345678", 400}, {"2025550123", 400}, {"+12-34567", 400},
	} {
		body := fmt.Sprintf(`{"reservationId":"R%d","guest":%q}`, i, tc.guest)
		w := request(h, "POST", "/bookings", body)
		if w.Code != tc.status {
			t.Errorf("%q: got %d, want %d", tc.guest, w.Code, tc.status)
		}
	}
}

func TestContactWriteFailureAndStaleEdit(t *testing.T) {
	fail := false
	s := newState(func(e event) error {
		if fail {
			return errors.New("disk full")
		}
		return nil
	})
	h, stop := newAPI(s, nil)
	defer stop()
	if w := request(h, "POST", "/bookings", `{"reservationId":"R123","guest":"+12025550123"}`); w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	change := func(guest string, version int, want int) {
		t.Helper()
		w := request(h, "PUT", "/bookings/R123/contact", fmt.Sprintf(`{"guest":%q,"version":%d}`, guest, version))
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
	}
	fail = true
	change(ana.Guest, 1, 503)
	if got := request(h, "GET", "/bookings/R123/contact", "").Body.String(); !strings.Contains(got, sms) || !strings.Contains(got, `"version":1`) {
		t.Fatal("failed edit changed the booking", got)
	}
	fail = false
	change("bea@example.com", 1, 200)
	change(ana.Guest, 2, 200)
	change(sms, 3, 200)
	change("bea@example.com", 1, 409)
	if !strings.Contains(request(h, "GET", "/desk", "").Body.String(), sms) {
		t.Fatal("stale edit changed the destination")
	}
}
