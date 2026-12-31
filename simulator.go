package main

import "time"

type network struct {
	Offline     bool `json:"offline"`
	DropNextACK bool `json:"dropNextAck"`
}

type device struct {
	network
	inbox map[string]message
}

// The two ends run locally. Only a receipt from send completes an attempt.
type state struct {
	sender
	devices map[string]*device
}

func newState(appendEvent func(event) error) *state {
	s := &state{devices: make(map[string]*device)}
	s.sender = newSender(appendEvent, s.receive)
	return s
}

func (s *state) device(guest string) *device {
	if s.devices[guest] == nil {
		s.devices[guest] = &device{inbox: make(map[string]message)}
	}
	return s.devices[guest]
}

// The device accepts the code and issues its receipt in one step. Only the return trip can be lost.
func (s *state) accepted(r *reservation) bool {
	d := s.devices[r.Guest]
	if d == nil {
		return false
	}
	_, ok := d.inbox[r.ID]
	return ok
}

func (s *state) changeContact(r *reservation, guest string, version uint64) error {
	if r.Guest == guest {
		return nil
	}
	if version != r.version || s.pending[r.ID] == nil || s.accepted(r) {
		return errConflict
	}
	e := event{Kind: contactChanged, ID: r.ID, Guest: guest}
	if s.appendEvent(e) != nil {
		return errStorage
	}
	r.routeTo(guest)
	return nil
}

func (r *reservation) routeTo(guest string) {
	r.Guest = guest
	r.version++
	r.next = time.Time{}
}

// A duplicate is already in the inbox but still needs a fresh receipt.
func (s *state) receive(guest string, m message) bool {
	d := s.device(guest)
	if d.Offline {
		return false
	}
	if old, ok := d.inbox[m.ID]; ok {
		if old != m {
			return false
		}
	} else {
		r := s.byID[m.ID]
		if r == nil || r.Guest != guest || r.code != m.Code {
			return false
		}
		if s.appendEvent(event{Kind: received, ID: m.ID}) != nil {
			return false
		}
		d.inbox[m.ID] = m
	}
	if d.DropNextACK {
		d.DropNextACK = false
		return false
	}
	return true
}

func (s *state) restore(e event) error {
	if e.Kind == contactChanged {
		r := s.pending[e.ID]
		if r == nil || s.accepted(r) || r.Guest == e.Guest || !validGuest(e.Guest) || e.Code != "" {
			return errSequence
		}
		r.routeTo(e.Guest)
		return nil
	}
	if e.Kind == received || e.Kind == acknowledged {
		r := s.byID[e.ID]
		if r == nil {
			return errSequence
		}
		inbox := s.device(r.Guest).inbox
		m, exists := inbox[e.ID]
		if e.Kind == received {
			if exists {
				return errSequence
			}
			inbox[e.ID] = message{e.ID, r.code}
			return nil
		}
		if !exists || m.Code != r.code {
			return errSequence
		}
	}
	return s.sender.restore(e)
}
