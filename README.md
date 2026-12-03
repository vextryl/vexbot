# VexBot

VexBot is a fully self-hosted Discord voice-recording and transcription bot.
It records speaker-separated audio in a voice channel, transcribes completed
sessions locally, and writes a readable chronological conversation log.

## Running locally

For a fresh Linux installation, see the [release and deployment guide](docs/deployment.md).
Running directly from source requires Go 1.27.4 or newer, a C/C++ toolchain, `pkg-config`, Opus
and Opusfile development libraries, and native libdave 1.1.0. Follow
[GoDave's native library setup](https://github.com/disgoorg/godave#libdave-installation)
and ensure `pkg-config --modversion opus opusfile dave` succeeds. Local
transcription also requires ffmpeg and Whisper.cpp.

With those dependencies installed, create `.env` from `.env.example` in the
repository root, set the required values, then run:

```sh
go run .
```

VexBot registers four guild commands:

- `/ping` checks that the bot is responding.
- `/join` joins the caller's current voice channel and begins recording.
- `/stop` opens **Finish Recording** for the recording owner. Submit the form
  to stop, leave voice, and start local transcription when Whisper is configured.
  Dismissing the form leaves the recording running. Transcript Only is the default.
- `/status` reports whether VexBot is connecting or recording in the server.

## Releases and deployment

[Verify](.github/workflows/ci.yml) runs Go tests, vet, formatting, and Docker
build and startup checks for pull requests to `main` and pushes to `main`.
[Publish release image](.github/workflows/publish.yml) verifies the release
commit and publishes its versioned image to `ghcr.io/vextryl/vexbot`.

VM104 pulls an operator-selected image and applies it with Docker Compose.
See the [release and deployment guide](docs/deployment.md) for RC and stable
releases, one-time setup, verification, and rollback.

## Local transcription setup

Set these values in `.env`:

| Variable | Required | Purpose |
| --- | --- | --- |
| `DISCORD_TOKEN` | Yes | VexBot's Discord bot token. |
| `DISCORD_GUILD_ID` | Yes | Guild where VexBot registers its commands. |
| `RECORDING_RETENTION_COUNT` | No | Completed recording sessions to keep; defaults to `5`. |
| `DISCORD_TRANSCRIPT_UPLOAD_LIMIT_BYTES` | No | Explicit transcript attachment ceiling in bytes; defaults to 16 MiB. Set it to a limit supported by the bot's Discord server/account. |
| `WHISPER_CLI_PATH` | For transcription | Path to the local Whisper.cpp CLI executable. |
| `WHISPER_MODEL_PATH` | For transcription | Path to the local Whisper model file. |
| `FFMPEG_PATH` | No | Local `ffmpeg` executable; defaults to `ffmpeg`. |
| `WHISPER_LANGUAGE` | No | Transcription language; defaults to `en`. |
| `WHISPER_DTW_PRESET` | No | Whisper timestamp preset when it cannot be inferred from the model filename. |

After `/stop`, VexBot uses local `ffmpeg` to prepare each speaker turn as
16 kHz mono PCM WAV audio and invokes the configured Whisper.cpp executable.
Whisper runs locally, either directly on the host or inside its Docker
container. Audio is not sent to a remote transcription provider. The completed
transcript is uploaded to Discord; the Whisper executable and model remain local.

Temporary per-turn audio and Whisper output are removed as each turn finishes.

When delivery is enabled, VexBot checks `transcript.txt` against its configured
attachment ceiling before attempting a Discord upload. The 16 MiB default is a
conservative VexBot safety limit, not a claim about Discord's current limits;
set `DISCORD_TRANSCRIPT_UPLOAD_LIMIT_BYTES` explicitly for the server/account
where the bot runs. Oversized transcripts remain in local recording storage and
VexBot reports the delivery failure without exposing local paths in Discord.

## Optional AI session recap

Select **Transcript + Summary** to request a chronological recap in plain paragraphs.
VexBot uploads the transcript first in the channel where recording started.
It then sends the completed transcript to the configured local AI server and
adds `session-summary.md` to the same Discord message when the recap is ready.
The transcript is the authoritative record.
VexBot generates the recap attachment in memory.

| Variable | Required | Purpose |
| --- | --- | --- |
| `CORTEX_URL` | To enable recaps | Full HTTP(S) URL of the private OpenAI-compatible Chat Completions endpoint. Leave empty to disable recap generation. |
| `CORTEX_MODEL` | With `CORTEX_URL` | Model name supplied by the endpoint operator. |
| `CORTEX_API_KEY` | If required by the endpoint | Bearer token. Store it in the protected app environment. |
| `CORTEX_TIMEOUT` | No | Total HTTP request timeout as a Go duration. Defaults to `2m`. |

The summary request includes the transcript's speaker names, timestamps, and
spoken content. Use a trusted private endpoint and verify its data retention
settings. Use HTTPS when available, especially with a bearer token.
There is a 256 KiB limit for the full input transcript and a separate 256 KiB
limit for the response. VexBot processes up to two Cortex requests at once and
reports excess work as busy. Failed requests are reported without an automatic
retry. The endpoint's model may have a smaller context limit, in which case
VexBot reports a summary failure and the transcript remains available.

## Recording output

Each session is written under `recordings/` in a timestamped directory:

```text
recordings/
  20260901T231500Z-<guild-id>/
    <safe-display-name>.wav
    <another-safe-display-name>.wav
    timeline.json
    transcript.txt
```

Each participant has one compact WAV file containing their recorded audio.
`timeline.json` maps that compact audio back to shared session time. VexBot uses
the timeline to identify speaker turns, transcribe them, and write
`transcript.txt` in conversation order with display names and timestamps.
`transcript.txt` is created when local transcription is configured.

`recordings/` is ignored by Git and is intended to be persistent storage. When
VexBot is deployed in Docker, mount it as a persistent Docker named volume
so recordings and transcripts survive container replacement.

Before a new recording starts, VexBot removes the oldest completed session
directories as needed to retain the configured number of sessions. Active local
transcription directories are protected from this cleanup.

## Project layout

- `internal/app` configures runtime dependencies, logging, and shutdown.
- `internal/audio` receives decoded Discord audio and creates speaker segments.
- `internal/dave` provides local Discord DAVE session support and decrypt-failure logging.
- `internal/discord` handles Discord commands, interactions, voice connections,
  and display-name snapshots.
- `internal/recording` manages output recording filenames and retention cleanup.
- `internal/session` owns active recording sessions and transcription progress.
- `internal/speaker` normalizes and resolves readable speaker labels.
- `internal/transcript` writes the chronological combined transcript.
- `internal/turn` groups timeline data into speaker turns and transcribes them.
- `internal/wav` writes per-speaker WAV files and the shared timeline.
- `internal/whisper` invokes the local Whisper.cpp CLI and parses its output.

## Roadmap

- [x] Join a Discord voice channel.
- [x] Record speaker-separated audio.
- [x] Transcribe locally with Whisper.cpp.
- [x] Generate timestamped transcripts.
- [x] Upload completed transcripts to Discord with progress reporting.
- [x] Package the bot for Docker deployment.
- [ ] Add automated CI build and test checks.
