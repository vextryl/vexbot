package delivery

import (
	"fmt"
	"log/slog"

	"github.com/disgoorg/disgo/discord"

	"github.com/disgoorg/snowflake/v2"
	"github.com/vextryl/vexbot/internal/session"
)

type transcriptUploader interface {
	Upload(snowflake.ID, snowflake.ID, Attachment, string) (*discord.Message, error)
	Notify(snowflake.ID, snowflake.ID, string) error
}

const (
	transcriptAttachmentName = "transcript.txt"
	summaryPendingMessage    = "Session summary is being generated and will be attached to this message when processing is complete."
	transcriptUploadFailure  = "Could not upload the transcript. Ask the bot operator to check the attachment limit and channel permissions."
)

// TranscriptCallbacks run after a successful transcript upload and when all delivery work ends.
type TranscriptCallbacks struct {
	AfterTranscript func(path string, message *discord.Message)
	Done            func()
}

// StartTranscriptDelivery presents progress for one local transcription and
// delivers its completed transcript to Discord.
func StartTranscriptDelivery(
	job session.TranscriptionJob,
	guildID, channelID, recipientID snowflake.ID,
	status *TranscriptStatus,
	uploader *Uploader,
	logger *slog.Logger,
	callbacks TranscriptCallbacks,
) {
	deliverTranscript(job, guildID, channelID, recipientID, status, uploader, logger, callbacks)
}

// deliverTranscript uses a normal status message for transcription progress
// and final attachment delivery. If that message cannot be created, it falls
// back to the standalone transcript upload used before progress reporting.
func deliverTranscript(
	job session.TranscriptionJob,
	guildID, channelID, recipientID snowflake.ID,
	status transcriptDeliveryStatus,
	uploader transcriptUploader,
	logger *slog.Logger,
	callbacks TranscriptCallbacks,
) {
	activeStatus, created := createTranscriptProgressStatus(guildID, channelID, status, logger)
	if !created {
		uploadCompletedTranscript(job.Completion, guildID, channelID, recipientID, uploader, logger, callbacks)
		return
	}
	activeStatus.recipientID = recipientID

	go func() {
		if callbacks.Done != nil {
			defer callbacks.Done()
		}
		result, receivedResult := waitForTranscriptionResult(job, activeStatus)
		if !receivedResult {
			logError(logger, "transcription completed without a result",
				slog.String("guild_id", guildID.String()),
				slog.String("channel_id", channelID.String()),
			)
			return
		}
		if result.Err != nil {
			if !activeStatus.terminal {
				activeStatus.update(TranscriptStatusUpdate{Phase: string(session.TranscriptionPhaseFailed), RecipientID: recipientID})
			}
			logError(logger, "local transcription failed",
				"err", result.Err,
				slog.String("guild_id", guildID.String()),
				slog.String("channel_id", channelID.String()),
			)
			return
		}

		if !activeStatus.terminal {
			activeStatus.applyProgress(session.TranscriptionProgress{
				Phase:   session.TranscriptionPhaseComplete,
				Percent: 100,
			})
		}
		content := transcriptCompletionMessage(recipientID, result.LineCount)
		if callbacks.AfterTranscript != nil {
			content = transcriptCompletionStatus(transcriptWithSummaryMessage(recipientID, result.LineCount))
		}
		attachment := transcriptAttachment(result.TranscriptPath)
		message, err := status.Complete(channelID, activeStatus.messageID, recipientID, attachment, content)
		if err != nil {
			phase := "delivery_failed"
			if _, tooLarge := isAttachmentTooLarge(err); tooLarge {
				phase = "attachment_too_large"
			}
			logTranscriptDeliveryFailure(logger, err, guildID, channelID, attachment.Path)
			if !activeStatus.update(TranscriptStatusUpdate{Phase: phase, Percent: 100, RecipientID: recipientID}) {
				reportTranscriptProblem(uploader, channelID, recipientID, transcriptUploadFailure, logger)
			}
			return
		}

		if logger != nil {
			logger.Info("uploaded transcript to Discord",
				slog.String("guild_id", guildID.String()),
				slog.String("channel_id", channelID.String()),
				slog.String("transcript_path", result.TranscriptPath),
				slog.Int("line_count", result.LineCount),
			)
		}
		if callbacks.AfterTranscript != nil {
			callbacks.AfterTranscript(result.TranscriptPath, message)
		}
	}()
}

func waitForTranscriptionResult(job session.TranscriptionJob, status *activeTranscriptStatus) (session.TranscriptionResult, bool) {
	progress := job.Progress
	completion := job.Completion
	var result session.TranscriptionResult
	receivedResult := false

	for progress != nil || completion != nil {
		select {
		case update, ok := <-progress:
			if !ok {
				progress = nil
				continue
			}
			status.applyProgress(update)
		case value, ok := <-completion:
			if !ok {
				completion = nil
				continue
			}
			result = value
			receivedResult = true
			completion = nil
		}
	}
	return result, receivedResult
}

func uploadCompletedTranscript(
	completion <-chan session.TranscriptionResult,
	guildID, channelID, recipientID snowflake.ID,
	uploader transcriptUploader,
	logger *slog.Logger,
	callbacks TranscriptCallbacks,
) {
	go func() {
		if callbacks.Done != nil {
			defer callbacks.Done()
		}
		result, ok := <-completion
		if !ok {
			logError(logger, "transcription completed without a result",
				slog.String("guild_id", guildID.String()),
				slog.String("channel_id", channelID.String()),
			)
			return
		}
		if result.Err != nil {
			reportTranscriptProblem(uploader, channelID, recipientID, "Local transcription failed. Ask the bot operator to check the logs.", logger)
			logError(logger, "local transcription failed",
				"err", result.Err,
				slog.String("guild_id", guildID.String()),
				slog.String("channel_id", channelID.String()),
			)
			return
		}

		content := transcriptReadyMessage(recipientID, result.LineCount)
		if callbacks.AfterTranscript != nil {
			content = transcriptWithSummaryMessage(recipientID, result.LineCount)
		}
		attachment := transcriptAttachment(result.TranscriptPath)
		message, err := uploader.Upload(channelID, recipientID, attachment, content)
		if err != nil {
			logTranscriptDeliveryFailure(logger, err, guildID, channelID, attachment.Path)
			reportTranscriptProblem(uploader, channelID, recipientID, transcriptUploadFailure, logger)
			return
		}

		if logger != nil {
			logger.Info("uploaded transcript to Discord",
				slog.String("guild_id", guildID.String()),
				slog.String("channel_id", channelID.String()),
				slog.String("transcript_path", result.TranscriptPath),
				slog.Int("line_count", result.LineCount),
			)
		}
		if callbacks.AfterTranscript != nil {
			callbacks.AfterTranscript(result.TranscriptPath, message)
		}
	}()
}

func transcriptAttachment(path string) Attachment {
	return Attachment{Path: path, Name: transcriptAttachmentName, Description: "VexBot transcript"}
}

func transcriptReadyMessage(recipientID snowflake.ID, lineCount int) string {
	return fmt.Sprintf("Transcript ready. %d line(s).\n%s", lineCount, terminalRecipientMessage(recipientID, "here is your final transcript."))
}

func transcriptCompletionMessage(recipientID snowflake.ID, lineCount int) string {
	return transcriptCompletionStatus(terminalRecipientMessage(recipientID, fmt.Sprintf("here is your final transcript — %d line(s).", lineCount)))
}

func transcriptCompletionStatus(content string) string {
	return fmt.Sprintf("Transcription complete.\n%s 100%% ✅\n%s", formatProgressBar(100, false), content)
}

func transcriptWithSummaryMessage(recipientID snowflake.ID, lineCount int) string {
	return fmt.Sprintf("<@%s> - here is your final transcript - %d line(s).\n%s", recipientID, lineCount, summaryPendingMessage)
}

func logTranscriptDeliveryFailure(logger *slog.Logger, err error, guildID, channelID snowflake.ID, transcriptPath string) {
	attributes := []any{
		"err", err,
		slog.String("guild_id", guildID.String()),
		slog.String("channel_id", channelID.String()),
		slog.String("transcript_path", transcriptPath),
	}
	if tooLarge, ok := isAttachmentTooLarge(err); ok {
		attributes = append(attributes,
			slog.Int64("transcript_size_bytes", tooLarge.SizeBytes),
			slog.Int64("upload_limit_bytes", tooLarge.LimitBytes),
		)
	}
	logError(logger, "uploading transcript to Discord", attributes...)
}

func logError(logger *slog.Logger, message string, args ...any) {
	if logger != nil {
		logger.Error(message, args...)
	}
}

func reportTranscriptProblem(uploader transcriptUploader, channelID, recipientID snowflake.ID, content string, logger *slog.Logger) {
	if err := uploader.Notify(channelID, recipientID, content); err != nil {
		logError(logger, "reporting transcript status to Discord", "channel_id", channelID, "err", err)
	}
}
