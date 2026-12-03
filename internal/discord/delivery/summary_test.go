package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vextryl/vexbot/internal/session"
)

type summaryFunc func(context.Context, string) (string, error)

func (f summaryFunc) Summarize(ctx context.Context, transcript string) (string, error) {
	return f(ctx, transcript)
}

func TestDeliverSummarySendsMarkdownToOriginalChannel(t *testing.T) {
	const transcript = "00:01 Mira: Open the gate.\n00:02 GM: The gate swings open.\n"
	path := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(path, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	sender := &testTranscriptMessageSender{}
	uploader := &Uploader{sender: sender, uploadLimit: 1024}
	uploader.DeliverSummary(context.Background(), summaryFunc(func(_ context.Context, received string) (string, error) {
		if received != transcript {
			t.Fatalf("summary received %q, want complete transcript", received)
		}
		return "Mira opened the gate.", nil
	}), 42, 99, path, nil)
	if sender.channelID != 42 || len(sender.message.Files) != 1 ||
		sender.message.Files[0].Name != "session-summary.md" ||
		string(sender.contents) != "# D&D Session Recap\n\nMira opened the gate.\n" {
		t.Fatalf("unexpected recap delivery: channel %v, files %v, body %q", sender.channelID, sender.message.Files, sender.contents)
	}
}

func TestSummaryFailureFollowsSuccessfulTranscriptDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(path, []byte("Original transcript"), 0600); err != nil {
		t.Fatal(err)
	}
	status := newTestTranscriptDeliveryStatus()
	sender := &testTranscriptMessageSender{}
	uploader := &Uploader{sender: sender, uploadLimit: 1024}
	completion := make(chan session.TranscriptionResult, 1)
	completion <- session.TranscriptionResult{TranscriptPath: path}
	close(completion)
	done := make(chan struct{})
	deliverTranscript(session.TranscriptionJob{Completion: completion}, 1, 2, 3, status, uploader, nil, TranscriptCallbacks{
		Done: func() { close(done) },
		AfterTranscript: func(path string) {
			uploader.DeliverSummary(context.Background(), summaryFunc(func(context.Context, string) (string, error) {
				events := status.waitForEvents(t, 2)
				if events[1].kind != "complete" {
					t.Error("summary began before transcript upload")
				}
				return "", errors.New("service unavailable")
			}), 2, 3, path, nil)
		},
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("delivery did not finish")
	}
	if sender.channelID != 2 || len(sender.message.Files) != 0 || !strings.Contains(sender.message.Content, "AI summary generation failed") {
		t.Fatalf("missing failure report: %#v", sender.message)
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
		AfterTranscript: func(string) { t.Error("summary ran after transcription failed") },
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("delivery did not finish")
	}
}
