package delivery

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/vextryl/vexbot/internal/session"
)

type summaryFunc func(context.Context, string) (string, error)

func (f summaryFunc) Summarize(ctx context.Context, transcript string) (string, error) {
	return f(ctx, transcript)
}

func TestDeliverSummaryEditsTranscriptAndKeepsAttachment(t *testing.T) {
	const transcript = "00:01 Mira: Open the gate.\n00:02 GM: The gate swings open.\n"
	path := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(path, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	sender := &summaryTestSender{}
	uploader := &Uploader{sender: sender, uploadLimit: 1024}
	uploader.DeliverSummary(context.Background(), summaryFunc(func(_ context.Context, received string) (string, error) {
		if received != transcript {
			t.Fatalf("summary received %q, want complete transcript", received)
		}
		return "Mira opened the gate.", nil
	}), &discord.Message{
		ID: 10, ChannelID: 42,
		Content:     "<@99> - here is your final transcript - 2 line(s).\n" + summaryPendingMessage,
		Attachments: []discord.Attachment{{ID: 123}},
	}, path, nil)
	if sender.called || sender.channelID != 42 || sender.messageID != 10 || len(sender.update.Files) != 1 ||
		sender.update.Files[0].Name != "summary-recap.md" ||
		*sender.update.Content != "<@99> - here is your final transcript - 2 line(s).\nSession recap attached below." ||
		string(sender.contents) != "# Session Recap\n\nMira opened the gate.\n" {
		t.Fatalf("unexpected recap edit: %#v", sender)
	}
	if sender.update.Attachments == nil || len(*sender.update.Attachments) != 1 ||
		(*sender.update.Attachments)[0] != discord.NewAttachmentKeep(123) {
		t.Fatalf("transcript attachment was not retained: %#v", sender.update.Attachments)
	}
	mentions := sender.update.AllowedMentions
	if mentions == nil || mentions.Parse == nil || len(mentions.Parse) != 0 ||
		len(mentions.Users) != 0 || len(mentions.Roles) != 0 || mentions.RepliedUser {
		t.Fatalf("recap edit allowed mentions: %#v", mentions)
	}
}

func TestSummaryFailureFollowsSuccessfulTranscriptDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(path, []byte("Original transcript"), 0600); err != nil {
		t.Fatal(err)
	}
	status := newTestTranscriptDeliveryStatus()
	sender := &summaryTestSender{}
	uploader := &Uploader{sender: sender, uploadLimit: 1024}
	completion := make(chan session.TranscriptionResult, 1)
	completion <- session.TranscriptionResult{TranscriptPath: path, LineCount: 12}
	close(completion)
	done := make(chan struct{})
	deliverTranscript(session.TranscriptionJob{Completion: completion}, 1, 2, 3, status, uploader, nil, TranscriptCallbacks{
		Done: func() { close(done) },
		AfterTranscript: func(path string, message *discord.Message) {
			uploader.DeliverSummary(context.Background(), summaryFunc(func(context.Context, string) (string, error) {
				events := status.waitForEvents(t, 2)
				if events[1].kind != "complete" {
					t.Error("summary began before transcript upload")
				}
				const footer = "<@3> - here is your final transcript - 12 line(s).\nSession summary is being generated and will be attached to this message when processing is complete."
				if !strings.HasSuffix(events[1].content, "\n"+footer) {
					t.Errorf("unexpected transcript upload message: %q", events[1].content)
				}
				return "", errors.New("service unavailable")
			}), message, path, nil)
		},
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("delivery did not finish")
	}
	if sender.called || sender.channelID != 2 || sender.messageID != 99 || len(sender.update.Files) != 0 || sender.update.Attachments != nil ||
		sender.update.Content == nil || !strings.Contains(*sender.update.Content, "AI summary generation failed") || strings.Contains(*sender.update.Content, summaryPendingMessage) {
		t.Fatalf("missing failure edit: %#v", sender.update)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "Original transcript" {
		t.Fatalf("retained transcript = %q, %v", got, err)
	}
}

func TestTranscriptionFailureSkipsSummary(t *testing.T) {
	status := newTestTranscriptDeliveryStatus()
	completion := make(chan session.TranscriptionResult, 1)
	completion <- session.TranscriptionResult{Err: errors.New("Whisper failed")}
	close(completion)
	done := make(chan struct{})
	deliverTranscript(session.TranscriptionJob{Completion: completion}, 1, 2, 3, status, &Uploader{}, nil, TranscriptCallbacks{
		Done:            func() { close(done) },
		AfterTranscript: func(string, *discord.Message) { t.Error("summary ran after transcription failed") },
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("delivery did not finish")
	}
}

type summaryTestSender struct {
	testTranscriptMessageSender
	messageID snowflake.ID
	update    discord.MessageUpdate
}

func (s *summaryTestSender) UpdateMessage(channelID, messageID snowflake.ID, update discord.MessageUpdate) error {
	s.channelID = channelID
	s.messageID = messageID
	s.update = update
	if len(update.Files) == 1 {
		contents, err := io.ReadAll(update.Files[0].Reader)
		if err != nil {
			return err
		}
		s.contents = contents
	}
	return nil
}
