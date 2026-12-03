package delivery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/vextryl/vexbot/internal/cortex"
)

// DeliverSummary edits the transcript message with the recap or its failure status.
func (u *Uploader) DeliverSummary(ctx context.Context, summarizer cortex.Summarizer, message *discord.Message, path string, logger *slog.Logger) {
	if message == nil || message.ID == 0 {
		logError(logger, "transcript upload did not return a Discord message")
		return
	}
	content := strings.TrimSuffix(message.Content, "\n"+summaryPendingMessage)
	noMentions := &discord.AllowedMentions{Parse: []discord.AllowedMentionType{}}
	report := func(notice string) {
		failureContent := content + "\n" + notice
		if err := u.sender.UpdateMessage(message.ChannelID, message.ID, discord.MessageUpdate{
			Content: &failureContent, AllowedMentions: noMentions,
		}); err != nil {
			logError(logger, "reporting summary status to Discord", "channel_id", message.ChannelID, "message_id", message.ID, "err", err)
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

	recap, err := summarizeFile(ctx, summarizer, path)
	if err != nil {
		logError(logger, "generating AI summary", "channel_id", message.ChannelID, "err", err)
		switch {
		case errors.Is(err, cortex.ErrTranscriptTooLarge):
			report("AI summary skipped because the full transcript exceeds the 256 KiB limit.")
		case errors.Is(err, cortex.ErrBusy):
			report("AI summary unavailable because the summary service is busy.")
		case errors.Is(err, context.DeadlineExceeded):
			report("AI summary generation timed out.")
		default:
			report("AI summary generation failed. Ask the bot operator to check the logs.")
		}
		return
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
	err = u.sender.UpdateMessage(message.ChannelID, message.ID, discord.MessageUpdate{
		Content:         &content,
		Attachments:     &attachments,
		Files:           []*discord.File{discord.NewFile("session-summary.md", "Session recap", strings.NewReader(markdown))},
		AllowedMentions: noMentions,
	})
	if err != nil {
		logError(logger, "uploading AI summary to Discord", "channel_id", message.ChannelID, "err", err)
		report("AI summary was generated but could not be uploaded. Ask the bot operator to check the logs.")
	}
}

func summarizeFile(ctx context.Context, summarizer cortex.Summarizer, path string) (string, error) {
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
	return summarizer.Summarize(ctx, string(data))
}
