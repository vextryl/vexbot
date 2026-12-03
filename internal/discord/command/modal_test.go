package command

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/vextryl/vexbot/internal/session"
)

func TestStopModalWaitsForValidOwnerSubmission(t *testing.T) {
	t.Chdir(t.TempDir())
	manager := session.NewManager(nil, nil)
	active, err := session.New(3, 5, 7, 8, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	manager.Start(active)
	defer manager.Finalize(context.Background())

	sender := &modalTestREST{messages: make(chan snowflake.ID, 2)}
	client := &bot.Client{Rest: sender, Caches: modalTestCaches{}}
	modals := NewModals(context.Background(), client, manager, 1024, nil, nil)

	event := testCommandEvent(t, "stop")
	var form discord.ModalCreate
	event.Respond = func(kind discord.InteractionResponseType, data discord.InteractionResponseData, _ ...rest.RequestOpt) error {
		if kind != discord.InteractionResponseTypeModal {
			t.Fatalf("response type = %v", kind)
		}
		form = data.(discord.ModalCreate)
		return nil
	}
	handleStop(event, manager, modals, nil)
	if form.Title != "Finish Recording" {
		t.Fatalf("title = %q", form.Title)
	}

	abandoned := form.CustomID
	modals.mu.Lock()
	entry := modals.pending[abandoned]
	entry.expires = time.Now().Add(-time.Minute)
	modals.pending[abandoned] = entry
	modals.mu.Unlock()
	modals.Handle(testModalSubmission(t, abandoned, "5", "This form is unavailable. Run the command again to open a new form."))
	modals.mu.Lock()
	_, exists := modals.pending[abandoned]
	modals.mu.Unlock()
	if exists {
		t.Fatal("expired form was not cleaned up")
	}

	handleStop(event, manager, modals, nil)
	modals.Handle(testModalSubmission(t, form.CustomID, "6", "This form is unavailable. Run the command again to open a new form."))
	if current, err := manager.Stoppable(3, 5); err != nil || current != active {
		t.Fatalf("recording changed before valid submission: %v", err)
	}

	handleStop(event, manager, modals, nil)
	modals.Handle(testModalSubmission(t, form.CustomID, "5", "Stopping the recording. Check the original recording channel for the transcript."))
	modals.Handle(testModalSubmission(t, form.CustomID, "5", "This form is unavailable. Run the command again to open a new form."))
	select {
	case channel := <-sender.messages:
		if channel != 8 || manager.Status(3).State != session.RecordingStateIdle {
			t.Fatalf("stop delivered to %v with state %s", channel, manager.Status(3).State)
		}
	case <-time.After(time.Second):
		t.Fatal("valid submission did not finish recording")
	}
}

func testModalSubmission(t *testing.T, id, user, want string) *events.ModalSubmitInteractionCreate {
	t.Helper()
	var interaction discord.ModalSubmitInteraction
	payload := `{"id":"1","application_id":"2","type":5,"token":"test","guild_id":"3","channel":{"id":"4","type":0},"member":{"user":{"id":"` + user + `"}},"data":{"custom_id":"` + id + `","components":[{"type":18,"component":{"type":3,"custom_id":"output","values":["transcript"]}}]}}`
	if err := json.Unmarshal([]byte(payload), &interaction); err != nil {
		t.Fatal(err)
	}
	return &events.ModalSubmitInteractionCreate{
		ModalSubmitInteraction: interaction,
		Respond: func(kind discord.InteractionResponseType, data discord.InteractionResponseData, _ ...rest.RequestOpt) error {
			if kind != discord.InteractionResponseTypeCreateMessage || data.(discord.MessageCreate).Content != want {
				t.Fatalf("response = %v %#v, want %q", kind, data, want)
			}
			return nil
		},
	}
}

type modalTestCaches struct{ cache.Caches }

func (modalTestCaches) Channel(snowflake.ID) (discord.GuildChannel, bool) { return nil, false }

type modalTestREST struct {
	rest.Rest
	messages chan snowflake.ID
}

func (r *modalTestREST) CreateMessage(channel snowflake.ID, _ discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.messages <- channel
	return &discord.Message{}, nil
}
