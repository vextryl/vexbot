package delivery

import (
	"fmt"
	"os"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

const transcriptProgressBarWidth = 10

// TranscriptStatusUpdate is the Discord-facing presentation state for a
// local transcription job.
type TranscriptStatusUpdate struct {
	Phase          string
	CompletedTurns int
	TotalTurns     int
	Percent        int
	RecipientID    snowflake.ID
}

// TranscriptStatus creates and updates the normal Discord message used to
// report local transcription progress.
type TranscriptStatus struct {
	sender      transcriptStatusSender
	uploadLimit int64
	stat        attachmentFileStat
}

type transcriptStatusSender interface {
	CreateTranscriptStatusMessage(snowflake.ID, discord.MessageCreate) (snowflake.ID, error)
	UpdateTranscriptStatusMessage(snowflake.ID, snowflake.ID, discord.MessageUpdate) (*discord.Message, error)
}

type channelStatusSender struct {
	channels rest.Channels
}

func (s channelStatusSender) CreateTranscriptStatusMessage(channelID snowflake.ID, message discord.MessageCreate) (snowflake.ID, error) {
	created, err := s.channels.CreateMessage(channelID, message)
	if err != nil {
		return 0, err
	}
	return created.ID, nil
}

func (s channelStatusSender) UpdateTranscriptStatusMessage(channelID, messageID snowflake.ID, update discord.MessageUpdate) (*discord.Message, error) {
	return s.channels.UpdateMessage(channelID, messageID, update)
}

// NewTranscriptStatus creates a status-message component backed by Disgo's
// channel REST API.
func NewTranscriptStatus(channels rest.Channels, uploadLimit int64) *TranscriptStatus {
	return &TranscriptStatus{
		sender:      channelStatusSender{channels: channels},
		uploadLimit: uploadLimit,
		stat:        os.Stat,
	}
}

// Create posts the initial normal Discord status message and returns its ID.
func (s *TranscriptStatus) Create(channelID snowflake.ID, update TranscriptStatusUpdate) (snowflake.ID, error) {
	messageID, err := s.sender.CreateTranscriptStatusMessage(channelID, discord.MessageCreate{
		Content: FormatTranscriptStatus(update),
	})
	if err != nil {
		return 0, fmt.Errorf("create transcription status message: %w", err)
	}
	return messageID, nil
}

// Update edits a previously created normal Discord status message.
func (s *TranscriptStatus) Update(channelID, messageID snowflake.ID, update TranscriptStatusUpdate) error {
	content := FormatTranscriptStatus(update)
	if _, err := s.sender.UpdateTranscriptStatusMessage(channelID, messageID, discord.MessageUpdate{
		Content:         &content,
		AllowedMentions: allowedRecipientMention(update.RecipientID),
	}); err != nil {
		return fmt.Errorf("update transcription status message: %w", err)
	}
	return nil
}

// Complete attaches a finished local artifact while marking the status message
// as complete.
func (s *TranscriptStatus) Complete(channelID, messageID, recipientID snowflake.ID, attachment Attachment, content string) (*discord.Message, error) {
	if err := inspectAttachment(attachment.Path, s.uploadLimit, s.stat); err != nil {
		return nil, err
	}
	file, err := os.Open(attachment.Path)
	if err != nil {
		return nil, fmt.Errorf("open attachment file: %w", err)
	}
	defer file.Close()

	message, err := s.sender.UpdateTranscriptStatusMessage(channelID, messageID, discord.MessageUpdate{
		Content: &content,
		Files: []*discord.File{
			discord.NewFile(attachment.Name, attachment.Description, file),
		},
		AllowedMentions: allowedRecipientMention(recipientID),
	})
	if err != nil {
		return nil, fmt.Errorf("attach artifact to status message: %w", err)
	}
	return message, nil
}

// FormatTranscriptStatus renders a readable, ten-cell progress bar and the
// current local-transcription phase.
func FormatTranscriptStatus(update TranscriptStatusUpdate) string {
	percent := normalizeProgressPercent(update.Percent)
	if update.Phase == "failed" {
		return fmt.Sprintf("Transcription failed.\n%s ❌\n%s", formatProgressBar(percent, true), terminalRecipientMessage(update.RecipientID, "the local recordings were kept."))
	}
	if update.Phase == "delivery_failed" {
		return fmt.Sprintf("Discord delivery failed.\n%s ❌\n%s", formatProgressBar(percent, true), terminalRecipientMessage(update.RecipientID, "the local transcript was kept."))
	}
	if update.Phase == "attachment_too_large" {
		return fmt.Sprintf("Transcript is too large to upload.\n%s ❌\n%s", formatProgressBar(percent, true), terminalRecipientMessage(update.RecipientID, "the local transcript was kept."))
	}
	indicator := "⏳"
	if update.Phase == "complete" {
		indicator = "⬆️"
	}
	return fmt.Sprintf(
		"Transcription in progress…\n%s %d%% %s\n%s",
		formatProgressBar(percent, false),
		percent,
		indicator,
		formatTranscriptStatusPhase(update),
	)
}

func terminalRecipientMessage(recipientID snowflake.ID, message string) string {
	if recipientID == 0 {
		return message
	}
	return fmt.Sprintf("<@%s> — %s", recipientID, message)
}

func allowedRecipientMention(recipientID snowflake.ID) *discord.AllowedMentions {
	if recipientID == 0 {
		return nil
	}
	return &discord.AllowedMentions{Users: []snowflake.ID{recipientID}}
}

func formatTranscriptStatusPhase(update TranscriptStatusUpdate) string {
	switch update.Phase {
	case "preparing":
		return "Preparing recordings."
	case "transcribing":
		return fmt.Sprintf("Transcribed %d of %d conversation turns.", update.CompletedTurns, update.TotalTurns)
	case "combining":
		return "Combining the final transcript."
	case "complete":
		return "Transcript complete. Uploading…"
	default:
		return "Processing local transcription."
	}
}

func formatProgressBar(percent int, failed bool) string {
	cells := make([]string, transcriptProgressBarWidth)
	if failed {
		for index := range cells {
			cells[index] = "🟥"
		}
		return "[ " + strings.Join(cells, " ") + " ]"
	}
	filled := normalizeProgressPercent(percent) / transcriptProgressBarWidth
	for index := range cells {
		if index < filled {
			cells[index] = "🟩"
			continue
		}
		cells[index] = "⬜"
	}
	return "[ " + strings.Join(cells, " ") + " ]"
}

func normalizeProgressPercent(percent int) int {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}
