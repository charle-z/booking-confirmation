package main

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func BenchmarkBookingToReceipt(b *testing.B) {
	s, file, err := openJournal(filepath.Join(b.TempDir(), "bookings.log"))
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	b.ResetTimer()
	for i := range b.N {
		if fresh, err := s.book(booking{strconv.Itoa(i), ana.Guest}); err != nil || !fresh {
			b.Fatalf("booking %d: %v", i, err)
		}
		s.dispatch(time.Now())
		if len(s.pending) != 0 {
			b.Fatal("missing receipt")
		}
	}
}

func BenchmarkLostReceipt(b *testing.B) {
	s := newState(func(event) error { return nil })
	if _, err := s.book(ana); err != nil {
		b.Fatal(err)
	}
	d := s.device(ana.Guest)
	d.DropNextACK = true
	now := time.Unix(0, 0)
	s.dispatch(now)
	b.ResetTimer()
	for range b.N {
		d.DropNextACK = true
		now = now.Add(8 * time.Second)
		s.dispatch(now)
	}
	if len(d.inbox) != 1 || s.retries != b.N || len(s.pending) != 1 {
		b.Fatal("retry lost or duplicated a delivery")
	}
}
