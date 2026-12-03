package delivery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/vextryl/vexbot/internal/cortex"
)

// DeliverSummary runs after transcript delivery and sends a separate attachment.
func (u *Uploader) DeliverSummary(ctx context.Context, summarizer cortex.Summarizer, channelID, recipientID snowflake.ID, path string, logger *slog.Logger) {
	report := func(content string) {
		if err := u.Notify(channelID, recipientID, content); err != nil {
			logError(logger, "reporting summary status to Discord", "channel_id", channelID, "err", err)
		}
	}
	if summarizer == nil {
		report("AI summary is unavailable because the bot has no configured summary endpoint.")
		return
	}

	recap, err := summarizeFile(ctx, summarizer, path)
	if err != nil {
		logError(logger, "generating AI summary", "channel_id", channelID, "err", err)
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

	markdown := "# D&D Session Recap\n\n" + recap + "\n"
	if int64(len(markdown)) > u.uploadLimit {
		report("AI summary exceeds the Discord attachment limit.")
		return
	}
	err = u.sender.CreateMessage(channelID, discord.MessageCreate{
		Content:         terminalRecipientMessage(recipientID, "here is your AI-generated session recap."),
		Files:           []*discord.File{discord.NewFile("session-summary.md", "AI-generated D&D session recap", strings.NewReader(markdown))},
		AllowedMentions: allowedRecipientMention(recipientID),
	})
	if err != nil {
		logError(logger, "uploading AI summary to Discord", "channel_id", channelID, "err", err)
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
