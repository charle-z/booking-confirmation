package main

import (
	"errors"
	"testing"
	"time"
)

func TestEveryShortSchedule(t *testing.T) {
	actions := [...]string{"online", "offline", "lost receipt", "inbox error", "receipt error", "restart", "repeat POST", "change contact"}
	const depth = 5
	count := 1
	for range depth {
		count *= len(actions)
	}
	for n := range count {
		var steps [depth + 2]string
		index := n
		for i := range depth {
			steps[i] = actions[index%len(actions)]
			index /= len(actions)
		}
		// The first healthy attempt must finish delivery. The next must do nothing.
		steps[depth], steps[depth+1] = "online", "online"
		checkSchedule(t, steps[:])
	}
	t.Logf("%d schedules", count)
}

func checkSchedule(t *testing.T, steps []string) {
	var journal []event
	var fail string
	write := func(e event) error {
		if e.Kind == fail {
			return errors.New("write failed")
		}
		journal = append(journal, e)
		return nil
	}
	s := newState(write)
	s.draw = func() (string, error) { return "00xy1", nil }
	if fresh, err := s.book(ana); !fresh || err != nil {
		t.Fatal(err)
	}

	visible, confirmed := false, false
	want, other := ana, sms
	version := uint64(1)
	for i, action := range steps {
		fail = ""
		switch action {
		case "change contact":
			err := s.changeContact(s.byID[ana.ID], other, version)
			if visible {
				if err != errConflict {
					t.Fatalf("%v: moved a delivered code", steps[:i+1])
				}
			} else {
				if err != nil {
					t.Fatalf("%v: %v", steps[:i+1], err)
				}
				want.Guest, other = other, want.Guest
				version++
			}
		case "restart":
			s = newState(write)
			for _, e := range journal {
				if err := s.restore(e); err != nil {
					t.Fatalf("%v: %v", steps[:i+1], err)
				}
			}
		case "repeat POST":
			if fresh, err := s.book(want); fresh || err != nil {
				t.Fatalf("%v: repeat changed the booking", steps[:i+1])
			}
		default:
			if action == "inbox error" {
				fail = received
			} else if action == "receipt error" {
				fail = acknowledged
			}
			s.device(want.Guest).network = network{Offline: action == "offline", DropNextACK: action == "lost receipt"}
			s.dispatch(time.Unix(int64(i)*10, 0))

			// A failed inbox write cannot undo a message already saved.
			visible = visible || (action != "offline" && action != "inbox error")
			confirmed = confirmed || action == "online" || (visible && action == "inbox error")
		}
		m, seen := s.device(want.Guest).inbox[ana.ID]
		r := s.byCode["00xy1"]
		if r == nil || r.booking != want || r.version != version || len(s.device(other).inbox) != 0 ||
			seen != visible || (s.pending[ana.ID] == nil) != confirmed ||
			(seen && m != (message{ana.ID, r.code})) {
			t.Fatalf("%v: expected visible=%v confirmed=%v, got %v", steps[:i+1], visible, confirmed, journal)
		}
	}
	if len(journal) != int(version)+2 || journal[0].Kind != created || journal[version].Kind != received || journal[version+1].Kind != acknowledged {
		t.Fatalf("%v: expected one booking, message and receipt, got %v", steps, journal)
	}
}
