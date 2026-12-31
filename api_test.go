package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestBookingsUnderContention(t *testing.T) {
	codes := []string{"00ab1", "00ab1", "stats"}
	receipts := make(chan string, 24)
	s := newState(func(e event) error {
		if e.Kind == acknowledged {
			receipts <- e.ID
		}
		return nil
	})
	s.draw = func() (string, error) { c := codes[0]; codes = codes[1:]; return c, nil }
	tick := make(chan time.Time)
	api, stop := newAPI(s, tick)
	defer stop()
	var group sync.WaitGroup
	results := make(chan *httptest.ResponseRecorder, 24)
	for i := 0; i < cap(results); i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			body := fmt.Sprintf(`{"reservationId":"R%d","guest":"ana@example.com"}`, i%2)
			results <- request(api, "POST", "/bookings", body)
		}()
	}
	group.Wait()
	close(results)
	counts := map[int]int{}
	for res := range results {
		counts[res.Code]++
		raw := fmt.Sprint(res.Header(), res.Body.String())
		if strings.Contains(raw, "00ab1") || strings.Contains(raw, "stats") {
			t.Fatal("code exposed by POST")
		}
	}
	if counts[201] != 2 || counts[200] != 22 {
		t.Fatal(counts)
	}
	tick <- time.Now()
	// A read can run between two deliveries, so wait for both receipts.
	for range 2 {
		select {
		case <-receipts:
		case <-time.After(2 * time.Second):
			t.Fatal("missing receipt")
		}
	}
	inbox := request(api, "GET", "/devices/ana@example.com", "")
	var view struct {
		Messages []message `json:"messages"`
	}
	if json.Unmarshal(inbox.Body.Bytes(), &view) != nil || len(view.Messages) != 2 {
		t.Fatal(inbox.Body)
	}
	found := map[string]bool{}
	for _, m := range view.Messages {
		res := request(api, "GET", "/"+m.Code, "")
		var b booking
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &b) != nil || b.ID != m.ID || b.Guest != ana.Guest {
			t.Fatal(res.Body)
		}
		found[b.ID] = true
	}
	if !found["R0"] || !found["R1"] {
		t.Fatal(found)
	}
}

func TestBookingInputAndReplays(t *testing.T) {
	s := newState(func(event) error { return nil })
	s.draw = func() (string, error) { return "0aa11", nil }
	tick := make(chan time.Time)
	api, stop := newAPI(s, tick)
	defer stop()
	body := `{"reservationId":"R123","guest":"ana@example.com"}`
	for _, data := range []string{
		"null", body + body, `{"guest":"ana@example.com"}`,
		strings.Replace(body, "R123", "../", 1),
		strings.Replace(body, "ana@", "", 1),
		strings.Repeat(" ", 2049) + body,
		strings.Replace(body, "guest", "guests", 1),
	} {
		if r := request(api, "POST", "/bookings", data); r.Code != 400 {
			t.Errorf("accepted invalid input: %d", r.Code)
		}
	}
	do := func(method, path, data string, status int) string {
		t.Helper()
		w := request(api, method, path, data)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	device := "/devices/ana@example.com"
	do("GET", "/0aa11", "", 404)
	do("PUT", device, `{"offline":true}`, 200)
	do("POST", "/bookings", body, 201)
	do("POST", "/bookings", strings.Replace(body, "ana@", "someone@", 1), 409)
	do("POST", "/bookings", strings.Replace(body, "R123", "R124", 1), 503)
	now := time.Now()
	tick <- now
	if strings.Contains(do("GET", device, "", 200), "0aa11") {
		t.Fatal("delivered offline")
	}
	do("PUT", device, `{"offline":false}`, 200)
	tick <- now.Add(10 * time.Second)
	do("POST", "/bookings", body, 200)
	tick <- now.Add(20 * time.Second)
	if !strings.Contains(do("GET", device, "", 200), "0aa11") {
		t.Fatal("missing message")
	}
	if strings.Contains(do("GET", "/devices/someone@example.com", "", 200), "0aa11") {
		t.Fatal("wrong guest")
	}
	desk := do("GET", "/desk", "", 200)
	if !strings.Contains(desk, `"confirmed":true`) || !strings.Contains(desk, `"attempts":2`) || strings.Contains(desk, "0aa11") {
		t.Fatal(desk)
	}
	stats := do("GET", "/desk/stats", "", 200)
	want := map[string]int{"bookings": 1, "pending": 0, "confirmed": 1, "attempts": 2, "retries": 1, "storageErrors": 0}
	var got map[string]int
	if json.Unmarshal([]byte(stats), &got) != nil || !maps.Equal(got, want) {
		t.Fatalf("unexpected stats: %s", stats)
	}
}

func TestOlderBookingsStayReachableAfterLeavingTheDesk(t *testing.T) {
	s := newState(func(event) error { return nil })
	for i := range recentLimit + 1 {
		if _, err := s.book(booking{fmt.Sprint(i), ana.Guest}); err != nil {
			t.Fatal(err)
		}
	}
	first := s.byID["0"]
	if len(s.order) != recentLimit || s.order[0].ID != "1" || s.pending["0"] != first {
		t.Fatal("the recent list must not evict pending bookings")
	}
	s.dispatch(time.Now())
	h, stop := newAPI(s, nil)
	defer stop()
	if w := request(h, "GET", "/bookings/0/contact", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":1`) || strings.Contains(w.Body.String(), first.code) {
		t.Fatal("cannot safely recover the oldest contact version")
	}
	if w := request(h, "GET", "/"+first.code, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"reservationId":"0"`) {
		t.Fatalf("lost the oldest booking: %s", w.Body)
	}
}

func TestStorageFailureDoesNotExposeDetails(t *testing.T) {
	api, stop := newAPI(newState(func(event) error { return fmt.Errorf("private path") }), nil)
	defer stop()
	w := request(api, "POST", "/bookings", `{"reservationId":"R123","guest":"ana@example.com"}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "restart") || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, w.Body)
	}
	if stats := request(api, "GET", "/desk/stats", ""); !strings.Contains(stats.Body.String(), `"storageErrors":1`) {
		t.Fatal(stats.Body)
	}
}

func TestExternalLinkOnlyOpensTheFrontDesk(t *testing.T) {
	h, stop := newAPI(newState(nil), nil)
	defer stop()
	for path, want := range map[string]int{"/": 200, "/desk": 403, "/devices/ana@example.com": 403} {
		req := httptest.NewRequest("GET", "http://localhost"+path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s returned %d, want %d", path, w.Code, want)
		}
	}
}
