package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRestartAcrossLostACKAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events")
	start := func() (*state, *os.File) {
		s, f, err := openJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		return s, f
	}
	s, f := start()
	if _, other, err := openJournal(path); err == nil {
		other.Close()
		f.Close()
		t.Fatal("two writers opened the same journal")
	}
	if _, err := s.book(ana); err != nil {
		t.Fatal(err)
	}
	s.device(ana.Guest).DropNextACK = true
	s.dispatch(time.Now())
	first := s.device(ana.Guest).inbox[ana.ID]
	if first.Code == "" {
		t.Fatal("missing first delivery")
	}
	if _, err := f.WriteString("4b3a6"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s, f = start()
	if len(s.pending) != 1 || s.device(ana.Guest).inbox[ana.ID] != first {
		t.Fatal("lost the guest or sender state")
	}
	s.dispatch(time.Now())
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s, f = start()
	defer f.Close()
	s.dispatch(time.Now())
	if len(s.pending) != 0 || s.byCode[first.Code].booking != ana || len(s.device(ana.Guest).inbox) != 1 || s.byID[ana.ID].attempts != 0 {
		t.Fatal("replayed a completed delivery")
	}
}

func TestCorruptJournalFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events")
	for _, contents := range []string{"00000000 {}\n", "unrelated file"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if _, f, err := openJournal(path); err == nil {
			f.Close()
			t.Fatal("accepted a corrupt record")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != contents {
			t.Fatal("modified an unrecognized file")
		}
	}
}

func TestReplayRequiresAnInboxBeforeACK(t *testing.T) {
	s := newState(nil)
	book := event{Kind: created, ID: ana.ID, Guest: ana.Guest, Code: "00aa1"}
	ack := event{Kind: acknowledged, ID: ana.ID}
	deliver := event{Kind: received, ID: ana.ID}
	for _, step := range []struct {
		record event
		want   error
	}{
		{book, nil}, {ack, errSequence},
		{deliver, nil}, {deliver, errSequence},
		{ack, nil}, {ack, errSequence},
	} {
		if got := s.restore(step.record); got != step.want {
			t.Fatalf("%s: got %v, want %v", step.record.Kind, got, step.want)
		}
	}
}
