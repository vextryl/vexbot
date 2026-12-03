package delivery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/vextryl/vexbot/internal/cortex"
)

// DeliverSummary edits the transcript message with the recap or its failure status.
func (u *Uploader) DeliverSummary(ctx context.Context, summarizer cortex.Summarizer, message *discord.Message, path string, logger *slog.Logger) {
	if message == nil || message.ID == 0 {
		logError(logger, "transcript upload did not return a Discord message")
		return
	}
	if logger != nil {
		logger = logger.With("channel_id", message.ChannelID, "message_id", message.ID)
	}
	content := strings.TrimSuffix(message.Content, "\n"+summaryPendingMessage)
	noMentions := &discord.AllowedMentions{Parse: []discord.AllowedMentionType{}}
	report := func(notice string) {
		failureContent := content + "\n" + notice
		if err := u.sender.UpdateMessage(message.ChannelID, message.ID, discord.MessageUpdate{
			Content: &failureContent, AllowedMentions: noMentions,
		}); err != nil {
			logError(logger, "editing Discord message with summary status", "err", err)
			return
		}
		if logger != nil {
			logger.Info("updated Discord message with summary status", "status", notice)
		}
	}
	if len(message.Attachments) == 0 {
		report("AI summary could not be attached because Discord did not return the transcript attachment.")
		return
	}

	if summarizer == nil {
		report("AI summary is unavailable because the bot has no configured summary endpoint.")
		return
	}

	transcript, err := readSummaryTranscript(path)
	if err != nil {
		logError(logger, "preparing transcript for Cortex", "err", err)
		if errors.Is(err, cortex.ErrTranscriptTooLarge) {
			report("AI summary skipped because the full transcript exceeds the 256 KiB limit.")
		} else {
			report("AI summary generation failed. Ask the bot operator to check the logs.")
		}
		return
	}

	if logger != nil {
		logger.Info("requesting session recap from Cortex", "transcript_bytes", len(transcript))
	}
	started := time.Now()
	recap, err := summarizer.Summarize(ctx, transcript)
	duration := time.Since(started)
	if err != nil {
		logError(logger, "Cortex recap request failed", "duration", duration, "err", err)
		switch {
		case errors.Is(err, cortex.ErrBusy):
			report("AI summary unavailable because the summary service is busy.")
		case errors.Is(err, context.DeadlineExceeded):
			report("AI summary generation timed out.")
		default:
			report("AI summary generation failed. Ask the bot operator to check the logs.")
		}
		return
	}
	if logger != nil {
		logger.Info("received session recap from Cortex", "duration", duration, "recap_bytes", len(recap))
	}

	markdown := "# Session Recap\n\n" + recap + "\n"
	if int64(len(markdown)) > u.uploadLimit {
		report("AI summary exceeds the Discord attachment limit.")
		return
	}
	attachments := make([]discord.AttachmentUpdate, 0, len(message.Attachments)+1)
	for _, attachment := range message.Attachments {
		attachments = append(attachments, discord.NewAttachmentKeep(attachment.ID))
	}
	completedContent := content + "\nSession recap attached below."
	err = u.sender.UpdateMessage(message.ChannelID, message.ID, discord.MessageUpdate{
		Content:         &completedContent,
		Attachments:     &attachments,
		Files:           []*discord.File{discord.NewFile("summary-recap.md", "Session recap", strings.NewReader(markdown))},
		AllowedMentions: noMentions,
	})
	if err != nil {
		logError(logger, "attaching session recap to Discord message", "attachment_bytes", len(markdown), "err", err)
		report("AI summary was generated but could not be uploaded. Ask the bot operator to check the logs.")
		return
	}
	if logger != nil {
		logger.Info("attached session recap to Discord message", "attachment_bytes", len(markdown))
	}
}

func readSummaryTranscript(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, cortex.MaxTranscriptBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > cortex.MaxTranscriptBytes {
		return "", cortex.ErrTranscriptTooLarge
	}
	return string(data), nil
}
