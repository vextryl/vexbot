package delivery

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

func TestUploaderUploadsLocalAttachment(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "completed-transcript.txt")
	if err := os.WriteFile(path, []byte("[00:00] Alex: Hello.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	sender := &testTranscriptMessageSender{}
	uploader := &Uploader{sender: sender, uploadLimit: 1024}
	if _, err := uploader.Upload(42, 99, transcriptAttachment(path), transcriptReadyMessage(99, 3)); err != nil {
		t.Fatalf("Upload() error = %v", err)
	}

	if sender.channelID != 42 {
		t.Fatalf("channel ID = %v, want 42", sender.channelID)
	}
	if sender.message.Content != "Transcript ready. 3 line(s).\n<@99> — here is your final transcript." {
		t.Fatalf("message content = %q", sender.message.Content)
	}
	if sender.message.AllowedMentions == nil || len(sender.message.AllowedMentions.Users) != 1 || sender.message.AllowedMentions.Users[0] != 99 {
		t.Fatalf("allowed mentions = %#v", sender.message.AllowedMentions)
	}
	if len(sender.message.Files) != 1 {
		t.Fatalf("attachment count = %d, want 1", len(sender.message.Files))
	}
	attachment := sender.message.Files[0]
	if attachment.Name != transcriptAttachmentName || attachment.Description != "VexBot transcript" {
		t.Fatalf("attachment = %#v", attachment)
	}
	if string(sender.contents) != "[00:00] Alex: Hello.\n" {
		t.Fatalf("attachment contents = %q", sender.contents)
	}
}

func TestUploaderPreservesArbitraryAttachmentMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	if err := os.WriteFile(path, []byte(`{"session":"demo"}`), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	sender := &testTranscriptMessageSender{}
	attachment := Attachment{Path: path, Name: "session.json", Description: "VexBot session metadata"}
	if _, err := (&Uploader{sender: sender, uploadLimit: 1024}).Upload(42, 99, attachment, "Session export ready."); err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	if sender.message.Content != "Session export ready." {
		t.Fatalf("message content = %q", sender.message.Content)
	}
	if len(sender.message.Files) != 1 || sender.message.Files[0].Name != attachment.Name || sender.message.Files[0].Description != attachment.Description {
		t.Fatalf("attachment = %#v, want %#v", sender.message.Files, attachment)
	}
}

func TestUploaderAllowsAttachmentAtConfiguredLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), transcriptAttachmentName)
	contents := []byte("1234")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	sender := &testTranscriptMessageSender{}
	_, err := (&Uploader{sender: sender, uploadLimit: int64(len(contents))}).Upload(42, 99, transcriptAttachment(path), transcriptReadyMessage(99, 1))
	if err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	if !sender.called {
		t.Fatal("sender was not called for an exactly-at-limit transcript")
	}
}

func TestUploaderRejectsOversizedAttachmentWithoutSending(t *testing.T) {
	path := filepath.Join(t.TempDir(), transcriptAttachmentName)
	if err := os.WriteFile(path, []byte("12345"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	sender := &testTranscriptMessageSender{}
	_, err := (&Uploader{sender: sender, uploadLimit: 4}).Upload(42, 99, transcriptAttachment(path), transcriptReadyMessage(99, 1))
	tooLarge, ok := isAttachmentTooLarge(err)
	if !ok || tooLarge.SizeBytes != 5 || tooLarge.LimitBytes != 4 {
		t.Fatalf("Upload() error = %v, want a 5-byte/4-byte limit error", err)
	}
	if sender.called {
		t.Fatal("sender was called for an oversized transcript")
	}
}

func TestUploaderReportsFileStatFailure(t *testing.T) {
	want := errors.New("disk unavailable")
	sender := &testTranscriptMessageSender{}
	_, err := (&Uploader{
		sender: sender,
		stat: func(string) (os.FileInfo, error) {
			return nil, want
		},
	}).Upload(42, 99, transcriptAttachment("recordings/session/transcript.txt"), transcriptReadyMessage(99, 1))
	if !errors.Is(err, want) {
		t.Fatalf("Upload() error = %v, want wrapped %v", err, want)
	}
	if sender.called {
		t.Fatal("sender was called after a file stat failure")
	}
}

func TestUploaderRejectsMissingFile(t *testing.T) {
	sender := &testTranscriptMessageSender{}
	_, err := (&Uploader{sender: sender}).Upload(42, 99, transcriptAttachment(filepath.Join(t.TempDir(), "missing.txt")), transcriptReadyMessage(99, 0))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Upload() error = %v, want missing-file error", err)
	}
	if sender.called {
		t.Fatal("sender was called for missing transcript")
	}
}

func TestUploaderReportsDiscordDeliveryFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), transcriptAttachmentName)
	if err := os.WriteFile(path, []byte("transcript"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	want := errors.New("missing Attach Files permission")
	sender := &testTranscriptMessageSender{err: want}
	_, err := (&Uploader{sender: sender}).Upload(42, 99, transcriptAttachment(path), transcriptReadyMessage(99, 1))
	if !errors.Is(err, want) {
		t.Fatalf("Upload() error = %v, want wrapped %v", err, want)
	}
}

type testTranscriptMessageSender struct {
	channelID snowflake.ID
	message   discord.MessageCreate
	contents  []byte
	err       error
	called    bool
}

func (s *testTranscriptMessageSender) CreateMessage(channelID snowflake.ID, message discord.MessageCreate) (*discord.Message, error) {
	s.called = true
	s.channelID = channelID
	s.message = message
	if len(message.Files) == 1 {
		contents, err := io.ReadAll(message.Files[0].Reader)
		if err != nil {
			return nil, err
		}
		s.contents = contents
	}
	return &discord.Message{ID: 99, ChannelID: channelID, Content: message.Content}, s.err
}

func (*testTranscriptMessageSender) UpdateMessage(snowflake.ID, snowflake.ID, discord.MessageUpdate) error {
	return errors.New("unexpected message edit")
}
