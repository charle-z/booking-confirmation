package main

import (
	"errors"
	"testing"
	"time"
)

var ana = booking{"R123", "ana@example.com"}

func (s *sender) dispatch(at time.Time) {
	s.sendDue(at, func() time.Time { return at }, nil)
}

func TestInterruptedBatchKeepsRemainingDeliveries(t *testing.T) {
	s := newState(func(event) error { return nil })
	for _, id := range []string{"R1", "R2", "R3"} {
		if _, err := s.book(booking{id, ana.Guest}); err != nil {
			t.Fatal(err)
		}
	}
	s.sendDue(time.Now(), time.Now, func() bool { return false })
	if len(s.pending) != 2 || len(s.device(ana.Guest).inbox) != 1 {
		t.Fatal("expected a pause after the first delivery")
	}
	s.dispatch(time.Now())
	if len(s.pending) != 0 || len(s.device(ana.Guest).inbox) != 3 {
		t.Fatal("lost a delivery after the pause")
	}
}

func TestSlowAttemptKeepsFullRetryDelay(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(2 * time.Second)
	s := newState(func(event) error { return nil })
	if _, err := s.book(ana); err != nil {
		t.Fatal(err)
	}
	s.device(ana.Guest).DropNextACK = true
	s.sendDue(start, func() time.Time { return end }, nil)
	s.dispatch(end.Add(time.Second - time.Nanosecond))
	if s.byID[ana.ID].attempts != 1 {
		t.Fatal("the slow write consumed the retry delay")
	}
	s.dispatch(end.Add(time.Second))
	if len(s.pending) != 0 {
		t.Fatal("missed the retry deadline")
	}
}

func TestLostReceipt(t *testing.T) {
	s := newState(func(event) error { return nil })
	if _, err := s.book(ana); err != nil {
		t.Fatal(err)
	}
	d := s.device(ana.Guest)
	d.DropNextACK = true
	now := time.Unix(100, 0)
	s.dispatch(now)
	msg, ok := d.inbox[ana.ID]
	if !ok || msg.Code != s.byID[ana.ID].code || len(s.pending) != 1 {
		t.Fatal("first delivery must be visible but pending")
	}
	s.dispatch(now.Add(time.Millisecond))
	if s.byID[ana.ID].attempts != 1 {
		t.Fatal("retried before deadline")
	}
	for _, sec := range []int{2, 12, 300} {
		s.dispatch(now.Add(time.Duration(sec) * time.Second))
	}
	if len(s.pending) != 0 || len(d.inbox) != 1 || d.inbox[ana.ID] != msg || s.byID[ana.ID].attempts != 2 {
		t.Fatal("expected two attempts and one acknowledged message")
	}
}

func TestOfflineGuestDoesNotBlockAnother(t *testing.T) {
	s := newState(func(event) error { return nil })
	b := booking{"R124", "bea@example.com"}
	s.device(ana.Guest).Offline = true
	for _, entry := range []booking{ana, b} {
		if _, err := s.book(entry); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(100, 0)
	for i := 0; i < 12; i++ {
		s.dispatch(now)
		now = now.Add(time.Minute)
	}
	if len(s.pending) != 1 || s.pending[ana.ID] == nil || len(s.device(b.Guest).inbox) != 1 || len(s.device(ana.Guest).inbox) != 0 {
		t.Fatal("offline guest blocked progress or received data")
	}
	s.device(ana.Guest).Offline = false
	s.dispatch(now)
	if len(s.pending) != 0 || s.device(ana.Guest).inbox[ana.ID].Code != s.byID[ana.ID].code {
		t.Fatal("did not recover with original code")
	}
}

func TestCommitBoundaries(t *testing.T) {
	for _, fail := range []string{created, received, acknowledged} {
		t.Run(fail, func(t *testing.T) {
			var writes []string
			failed := true
			s := newState(func(e event) error {
				if failed && e.Kind == fail {
					return errors.New("disk unavailable")
				}
				writes = append(writes, e.Kind)
				return nil
			})
			_, err := s.book(ana)
			now := time.Unix(100, 0)
			s.dispatch(now)
			if fail == created {
				if err == nil || len(s.byID)+len(s.byCode)+len(s.pending)+len(writes) != 0 {
					t.Fatal("published a failed booking")
				}
				return
			}
			d := s.device(ana.Guest)
			if err != nil || len(s.pending) != 1 || (len(d.inbox) == 1) != (fail == acknowledged) {
				t.Fatal("incorrect commit order")
			}
			failed = false
			s.dispatch(now.Add(time.Minute))
			if len(writes) != 3 || len(d.inbox) != 1 || len(s.pending) != 0 {
				t.Fatalf("writes %v", writes)
			}
		})
	}
}

func TestCodeBoundaries(t *testing.T) {
	for n, want := range map[int64]string{0: "00000", 35: "0000z", 36: "00010", capacity - 1: "zzzzz"} {
		if got := formatCode(n); got != want {
			t.Errorf("formatCode(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestSenderNeedsOnlyAReceipt(t *testing.T) {
	var writes []event
	attempts := 0
	s := newSender(func(e event) error {
		writes = append(writes, e)
		return nil
	}, func(guest string, m message) bool {
		if guest != ana.Guest || m != (message{ana.ID, writes[0].Code}) {
			t.Fatal("unexpected destination or payload")
		}
		attempts++
		return attempts == 2
	})
	if _, err := s.book(ana); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.dispatch(now)
	s.dispatch(now.Add(time.Second))
	restarted := newSender(nil, nil)
	for _, e := range writes {
		if err := restarted.restore(e); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.pending) != 0 || len(restarted.pending) != 0 || len(writes) != 2 || writes[1].Kind != acknowledged {
		t.Fatal("sender relied on the local inbox")
	}
}

func TestStaleReceiptsAndDuplicateMessages(t *testing.T) {
	var entries int
	s := newState(func(e event) error {
		if e.Kind == received {
			entries++
		}
		return nil
	})
	if _, err := s.book(ana); err != nil {
		t.Fatal(err)
	}
	m := message{ana.ID, s.byID[ana.ID].code}
	s.ack(ana.Guest, m)
	dev := s.device(ana.Guest)
	dev.DropNextACK = true
	s.dispatch(time.Now())
	s.ack("someone@example.com", m)
	s.ack(ana.Guest, message{m.ID, "wrong"})
	if len(s.pending) != 1 {
		t.Fatal("accepted a receipt for the wrong delivery")
	}
	s.ack(ana.Guest, m)
	s.ack(ana.Guest, m)
	if !s.receive(ana.Guest, m) {
		t.Fatal("a delayed copy must get a receipt")
	}
	s.dispatch(time.Now().Add(time.Hour))
	if entries != 1 || s.byID[ana.ID].attempts != 1 || len(s.pending) != 0 {
		t.Fatal("terminal state regressed")
	}
}
