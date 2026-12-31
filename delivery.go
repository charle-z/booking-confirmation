package main

import (
	"crypto/rand"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"
)

const (
	created        = "book"
	contactChanged = "contact"
	received       = "receive"
	acknowledged   = "ack"
	capacity       = 36 * 36 * 36 * 36 * 36
	recentLimit    = 50
)

var (
	errConflict  = errors.New("reservation already belongs to another guest")
	errExhausted = errors.New("code space exhausted")
	errStorage   = errors.New("booking write failed")
	errSequence  = errors.New("invalid event sequence")
)

type booking struct {
	ID    string `json:"reservationId"`
	Guest string `json:"guest"`
}

type message struct {
	ID   string `json:"reservationId"`
	Code string `json:"confirmationCode"`
}

type reservation struct {
	booking
	version  uint64
	code     string
	attempts int
	next     time.Time
}

type event struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Guest string `json:"guest,omitempty"`
	Code  string `json:"code,omitempty"`
}

// Only the event loop accesses this state, including during code allocation.
type sender struct {
	byID          map[string]*reservation
	byCode        map[string]*reservation
	pending       map[string]*reservation
	order         []*reservation
	attempts      int
	retries       int
	storageErrors int
	write         func(event) error
	send          func(string, message) bool
	draw          func() (string, error)
}

func newSender(appendEvent func(event) error, send func(string, message) bool) sender {
	return sender{
		byID: make(map[string]*reservation), byCode: make(map[string]*reservation),
		pending: make(map[string]*reservation),
		write:   appendEvent, draw: randomCode, send: send,
	}
}

func (s *sender) appendEvent(e event) error {
	err := s.write(e)
	if err != nil {
		s.storageErrors++
	}
	return err
}

func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(capacity))
	if err != nil {
		return "", err
	}
	return formatCode(n.Int64()), nil
}

func formatCode(n int64) string {
	digits := strconv.FormatInt(n, 36)
	return strings.Repeat("0", 5-len(digits)) + digits
}

func (s *sender) insert(b booking, code string) {
	r := &reservation{booking: b, version: 1, code: code}
	s.byID[b.ID], s.byCode[code], s.pending[b.ID] = r, r, r
	s.order = append(s.order, r)
	if len(s.order) > recentLimit {
		s.order = s.order[1:]
	}
}

func (s *sender) book(b booking) (bool, error) {
	if r := s.byID[b.ID]; r != nil {
		if r.booking != b {
			return false, errConflict
		}
		return false, nil
	}
	if len(s.byCode) >= capacity {
		return false, errExhausted
	}
	for i := 0; i < 16; i++ {
		code, err := s.draw()
		if err != nil {
			return false, err
		}
		if s.byCode[code] != nil {
			continue
		}
		if err := s.appendEvent(event{Kind: created, ID: b.ID, Guest: b.Guest, Code: code}); err != nil {
			return false, errStorage
		}
		s.insert(b, code)
		return true, nil
	}
	return false, errors.New("code allocation busy")
}

func (s *sender) sendDue(tick time.Time, now func() time.Time, between func() bool) {
	for _, r := range s.pending {
		if tick.Before(r.next) {
			continue
		}
		delay := time.Second << min(r.attempts, 3)
		s.attempts++
		if r.attempts > 0 {
			s.retries++
		}
		r.attempts++
		m := message{r.ID, r.code}
		if s.send(r.Guest, m) {
			s.ack(r.Guest, m)
		}
		if s.pending[r.ID] != nil {
			r.next = now().Add(delay)
		}
		if between != nil && !between() {
			return
		}
	}
}

func (s *sender) ack(guest string, m message) {
	r := s.pending[m.ID]
	if r == nil || r.attempts == 0 || r.Guest != guest || r.code != m.Code {
		return
	}
	if s.appendEvent(event{Kind: acknowledged, ID: m.ID}) == nil {
		delete(s.pending, m.ID)
	}
}

func (s *sender) restore(e event) error {
	switch e.Kind {
	case created:
		if s.byID[e.ID] != nil || s.byCode[e.Code] != nil || e.ID == "" || e.Guest == "" || len(e.Code) != 5 {
			return errSequence
		}
		s.insert(booking{e.ID, e.Guest}, e.Code)
	case acknowledged:
		if s.pending[e.ID] == nil {
			return errSequence
		}
		delete(s.pending, e.ID)
	default:
		return errSequence
	}
	return nil
}
