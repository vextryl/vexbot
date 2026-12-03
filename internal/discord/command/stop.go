package command

import (
	"context"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/vextryl/vexbot/internal/cortex"
	"github.com/vextryl/vexbot/internal/dave"
	"github.com/vextryl/vexbot/internal/discord/delivery"
	"github.com/vextryl/vexbot/internal/discord/member"
	"github.com/vextryl/vexbot/internal/recording"
	"github.com/vextryl/vexbot/internal/session"
)

const (
	stopModal      = "finish-recording"
	stopChoice     = "output"
	transcriptOnly = "transcript"
	withSummary    = "summary"
)

// NewModals registers the recording modal handlers for this bot instance.
func NewModals(ctx context.Context, client *bot.Client, sessions *session.Manager, uploadLimit int64, summarizer cortex.Summarizer, failures *dave.DecryptFailureCounter, logger *slog.Logger) *Modals {
	return &Modals{
		pending: make(map[string]pendingModal),
		handlers: map[string]func(*events.ModalSubmitInteractionCreate, any){
			stopModal: func(event *events.ModalSubmitInteractionCreate, state any) {
				handleStopSubmit(ctx, event, state.(*session.Session), client, sessions, uploadLimit, summarizer, failures, logger)
			},
		},
	}
}

func handleStop(event *events.ApplicationCommandInteractionCreate, sessions *session.Manager, modals *Modals, logger *slog.Logger) {
	respond := func(content string) {
		if err := event.CreateMessage(discord.MessageCreate{Content: content, Flags: discord.MessageFlagEphemeral}); err != nil {
			logError(logger, "responding to stop command", "interaction_id", event.ID())
		}
	}
	guildID := event.GuildID()
	if guildID == nil {
		respond("This command can only be used in a server.")
		return
	}
	userID := event.User().ID
	active, err := sessions.Stoppable(*guildID, userID)
	if err != nil {
		respond("Unable to stop recording: " + err.Error())
		return
	}
	id, err := modals.open(stopModal, modalOwner{*guildID, event.Channel().ID(), userID}, active)
	if err != nil {
		respond(err.Error())
		return
	}
	if err := event.Modal(finishRecordingModal(id)); err != nil {
		modals.remove(id)
		logError(logger, "opening finish recording modal", "interaction_id", event.ID())
	}
}

func finishRecordingModal(id string) discord.ModalCreate {
	return discord.ModalCreate{
		CustomID: id,
		Title:    "Finish Recording",
		Components: []discord.LayoutComponent{
			discord.LabelComponent{
				Label: "Recording output",
				Component: discord.RadioGroupComponent{
					CustomID: stopChoice, Required: true,
					Options: []discord.RadioGroupOption{
						{Value: transcriptOnly, Label: "Transcript Only", Default: true},
						{Value: withSummary, Label: "Transcript + Summary"},
					},
				},
			},
		},
	}
}

func stopSelection(data discord.ModalSubmitInteractionData) (summary, valid bool) {
	var selected *string
	for component := range data.AllComponents() {
		input, ok := component.(discord.InteractiveComponent)
		if !ok || input.GetCustomID() != stopChoice {
			continue
		}
		group, ok := input.(discord.RadioGroupComponent)
		if !ok || group.Value == nil || selected != nil {
			return false, false
		}
		selected = group.Value
	}
	if selected == nil {
		return false, false
	}
	return *selected == withSummary, *selected == transcriptOnly || *selected == withSummary
}

func rejectModal(event *events.ModalSubmitInteractionCreate, content string) {
	_ = event.CreateMessage(discord.MessageCreate{Content: content, Flags: discord.MessageFlagEphemeral})
}

func handleStopSubmit(ctx context.Context, event *events.ModalSubmitInteractionCreate, active *session.Session, client *bot.Client, sessions *session.Manager, uploadLimit int64, summarizer cortex.Summarizer, failures *dave.DecryptFailureCounter, logger *slog.Logger) {
	summary, valid := stopSelection(event.Data)
	if !valid {
		rejectModal(event, "Choose a recording output by running /stop again.")
		return
	}
	guildID, userID := *event.GuildID(), event.User().ID
	finish, err := sessions.ClaimStop(guildID, userID, active)
	if err != nil {
		rejectModal(event, "Unable to stop recording: "+err.Error())
		return
	}
	release := sessions.ProtectDirectory(active.RecorderDirectory())
	go processStop(ctx, finish, release, guildID, userID, event.Channel().ID(), client, sessions, uploadLimit, summary, summarizer, failures, logger)
	// Acknowledge the submission and clear Discord's temporary loading response.
	if err := event.DeferCreateMessage(true); err != nil {
		logError(logger, "acknowledging finish recording modal", "interaction_id", event.ID())
		return
	}
	if err := client.Rest.DeleteInteractionResponse(event.ApplicationID(), event.Token()); err != nil {
		logError(logger, "clearing finish recording acknowledgement", "interaction_id", event.ID())
	}
}

func processStop(ctx context.Context, finish func(context.Context) (session.StoppedRecording, error), release func(), guildID, userID, commandChannelID snowflake.ID, client *bot.Client, sessions *session.Manager, uploadLimit int64, summarize bool, summarizer cortex.Summarizer, failures *dave.DecryptFailureCounter, logger *slog.Logger) {
	sendStatus := func(channelID snowflake.ID, message string) {
		if _, err := client.Rest.CreateMessage(channelID, discord.MessageCreate{Content: message}); err != nil {
			logError(logger, "reporting recording status", "channel_id", channelID, "err", err)
		}
	}
	stopContext, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	stoppedRecording, err := finish(stopContext)
	cancel()
	if err != nil {
		release()
		logError(logger, "stopping recording", "guild_id", guildID, "err", err)
		sendStatus(commandChannelID, "Unable to finalize the recording. Check the bot logs.")
		return
	}
	displayNames, lookupFailures := member.ResolveDisplayNames(ctx, client.Caches, func(ctx context.Context, guildID, userID snowflake.ID) (*discord.Member, error) {
		return client.Rest.GetMember(guildID, userID, rest.WithCtx(ctx))
	}, guildID, stoppedRecording.Files)
	stoppedRecording.DisplayNames = displayNames
	for _, failure := range lookupFailures {
		if logger != nil {
			logger.Warn("resolving recording participant",
				"err", failure.Err,
				slog.String("guild_id", guildID.String()),
				slog.String("user_id", failure.UserID.String()),
			)
		}
	}
	if channel, ok := client.Caches.Channel(stoppedRecording.VoiceChannelID); ok {
		stoppedRecording.TranscriptMetadata.VoiceChannel = channel.Name()
	}
	stoppedRecording.TranscriptMetadata.Participants = member.TranscriptParticipantNames(stoppedRecording.Files, stoppedRecording.DisplayNames)
	if renamedFiles, err := recording.RenameFiles(stoppedRecording.Files, stoppedRecording.DisplayNames); err != nil {
		logError(logger, "renaming recording files",
			"err", err,
			slog.String("guild_id", guildID.String()),
			slog.String("directory", stoppedRecording.Directory),
		)
	} else {
		stoppedRecording.Files = renamedFiles
	}

	if logger != nil {
		logger.Info("recording stopped",
			slog.String("guild_id", guildID.String()),
			slog.String("user_id", userID.String()),
			slog.String("directory", stoppedRecording.Directory),
		)
	}
	dave.LogRecordingSummary(logger, failures, guildID, stoppedRecording.Directory)
	if job, started := sessions.StartTranscription(stoppedRecording); started {
		uploader := delivery.NewUploader(client.Rest, uploadLimit)
		var recap func(string, *discord.Message)
		if summarize {
			recap = func(path string, message *discord.Message) {
				uploader.DeliverSummary(ctx, summarizer, message, path, logger)
			}
		}
		delivery.StartTranscriptDelivery(
			job, guildID, stoppedRecording.TranscriptChannelID, userID,
			delivery.NewTranscriptStatus(client.Rest, uploadLimit), uploader, logger, delivery.TranscriptCallbacks{AfterTranscript: recap, Done: release},
		)
		return
	}
	release()
	sendStatus(stoppedRecording.TranscriptChannelID, "Recording stopped. Local transcription is unavailable or no audio was captured.")
}
