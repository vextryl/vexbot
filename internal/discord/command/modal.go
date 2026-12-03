package command

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
)

const maxPendingModals = 256

type modalOwner struct {
	guild, channel, user snowflake.ID
}

type pendingModal struct {
	owner   modalOwner
	expires time.Time
	session any
	timer   *time.Timer
}

// Modals routes submissions using stable handler names and single-use IDs.
type Modals struct {
	mu       sync.Mutex
	pending  map[string]pendingModal
	handlers map[string]func(*events.ModalSubmitInteractionCreate, any)
}

func (m *Modals) open(handler string, owner modalOwner, session any) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) >= maxPendingModals {
		return "", errors.New("too many open forms; please try again shortly")
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", errors.New("could not open the form")
	}
	id := handler + ":" + hex.EncodeToString(nonce[:])
	const lifetime = 5 * time.Minute
	timer := time.AfterFunc(lifetime, func() { m.remove(id) })
	m.pending[id] = pendingModal{owner: owner, expires: time.Now().Add(lifetime), session: session, timer: timer}
	return id, nil
}

func (m *Modals) remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.pending[id]; ok {
		entry.timer.Stop()
		delete(m.pending, id)
	}
}

func (m *Modals) take(id string, owner modalOwner, now time.Time) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.pending[id]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expires) {
		entry.timer.Stop()
		delete(m.pending, id)
		return nil, false
	}
	if entry.owner != owner {
		return nil, false
	}
	entry.timer.Stop()
	delete(m.pending, id)
	return entry.session, true
}

func (m *Modals) Handle(event *events.ModalSubmitInteractionCreate) {
	id := event.Data.CustomID
	kind, _, _ := strings.Cut(id, ":")
	handler := m.handlers[kind]
	guild := event.GuildID()
	if guild != nil && handler != nil {
		owner := modalOwner{*guild, event.Channel().ID(), event.User().ID}
		if value, ok := m.take(id, owner, time.Now()); ok {
			handler(event, value)
			return
		}
	}
	rejectModal(event, "This form is unavailable. Run the command again to open a new form.")
}
