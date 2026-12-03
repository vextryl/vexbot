# VexBot releases and VM104 deployment

GitHub Actions verifies and publishes Linux amd64 images to
`ghcr.io/vextryl/vexbot`. An operator on VM104 selects and pulls an image over
HTTPS, then updates the existing Compose service. GitHub-hosted runners have no
VexHub credentials or deployment access. The repository contains the workflows
and this runbook. GitHub settings and the live Compose migration are operator
steps.

## GitHub setup and releases

- Keep direct fast-forward pushes to `main` available to authorized
  maintainers. Verify runs on those pushes and on any pull request to
  `main`. Wait for the push run to pass before publishing a release. Disable
  force-pushes to `main` and restrict creation, updates, and deletion of
  release tags to authorized maintainers through repository rules. Keep
  repository workflow permissions read-only by default.
- Remove the obsolete VexHub deployment secrets from GitHub Actions before
  publishing a release. Publish new releases from reviewed commits on `main`
  that include the GHCR workflow. Historical tags retain their original
  workflow files.
- The publish job uses its repository `GITHUB_TOKEN` with `packages: write`
  and `contents: read`. For an existing package, grant this repository write
  access under the package's **Manage Actions access** settings. The image
  source label links it to the repository. The package can initially be
  private. Review its contents and set its visibility to public if approved
  so VM104 can pull anonymously. If it stays private, use an authorized
  GitHub account and a classic PAT with `read:packages` on VM104. Use
  `docker login ghcr.io --username YOUR_GITHUB_USER --password-stdin` with the
  token supplied from an approved secret store. Keep registry credentials in
  the operator's Docker credential store, separate from the application
  `.env`. See [GHCR authentication and visibility](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry).
- A maintainer publishes a GitHub prerelease such as `v1.0.1-rc1`, or a
  stable GitHub release such as `v1.0.1`. The release type must match the tag
  format, and the tag must point at the event commit on `main`. The publisher
  verifies that commit before pushing the identically named GHCR tag. A
  draft, plain tag push, or manual dispatch has no publishing path.
- Use a new numbered RC when changing the candidate. Once verified on VM104,
  publish the stable release from the same tested commit. The stable build is
  published separately and receives its own digest. Verify that digest and
  source revision when promoting it on VM104.
- Copy the digest reference and source commit from the workflow summary.
  The workflow serializes runs per tag and refuses replacement when the tag
  already exists. GHCR tags can still be repointed or deleted by other
  authorized writers. Restrict write access, retain rollback versions, and
  deploy by digest. If a rerun finds a published tag, inspect the existing
  image and its revision before using its digest. If publication fails
  before pushing, resolve the error and rerun.

CI runs tests, vet, formatting checks, module verification, a runtime image
build, and a credential-free startup check. The Docker build stage supplies the
Go 1.27.4 toolchain, Opus and Opusfile, and checksum-verified libdave 1.1.0.
The workflow checks that the Docker toolchain matches `go.mod`.

## One-time VM104 setup

Run these steps as an operator already authorized to use the VM's Docker
daemon and read and update the Compose project. Docker daemon access is
root-equivalent. Use the existing account and privilege policy.

1. Work in `/srv/compose/vexbot` with the existing project name. Record the
   current service's image and image ID. Confirm that the local
   `vexbot:1.0.0` tag resolves to the running image ID and keep it for the
   first rollback.

   ```sh
   cd /srv/compose/vexbot
   container=$(docker compose ps -q vexbot)
   docker inspect --format '{{.Config.Image}} {{.Image}}' "$container"
   docker image inspect --format '{{.Id}}' vexbot:1.0.0
   ```

2. After confirming the image IDs match, initialize the separate selection
   file before editing Compose.

   ```sh
   printf '%s\n' 'vexbot:1.0.0' > image.ref
   ```

3. In `compose.yaml`, change only the image value under `services.vexbot`.

   ```yaml
   image: "${VEXBOT_IMAGE:?set VEXBOT_IMAGE from image.ref}"
   ```

   Keep the existing `.env` handling, mounts, and Compose project identity.
   The recordings mount must still use `vexbot_recordings` at
   `/app/recordings`, and `/srv/compose/vexbot/whisper` must still mount at
   `/opt/whisper` read-only. Keep the VM's existing DNS configuration
   through Atlas. VexBot requires outbound Discord connectivity and uses no
   published inbound ports.

4. Validate the one-time edit before any recreation. Always supply the
   selection explicitly when running Compose commands. Use quiet validation
   to keep the resolved service environment out of terminal output.

   ```sh
   VEXBOT_IMAGE="$(cat image.ref)" docker compose config --quiet
   ```

For a fresh Discord configuration, create a bot in the [Discord Developer
Portal](https://discord.com/developers/applications) and invite it with the
`bot` and `applications.commands` scopes. It needs View Channel, Send
Messages, Attach Files, and Connect in the channels it uses. Set its token and
guild ID in the app environment file. For Whisper, build a CPU-only
`whisper-cli` with `-DBUILD_SHARED_LIBS=OFF -DWHISPER_CURL=OFF` and keep the
executable and model under the VM's Whisper directory. The app sees them at
`/opt/whisper`. Follow the [Whisper.cpp build guide](https://github.com/ggml-org/whisper.cpp)
and the [VexBot environment reference](../README.md#local-transcription-setup).
The container runs as UID/GID 10001 and needs write access to the existing
named volume and read access to the Whisper files.

## Optional private AI endpoint

For a recap-enabled deployment, set `CORTEX_URL` to the full internal endpoint
URL in the existing protected application `.env`, and ensure Compose passes
`CORTEX_URL`, `CORTEX_MODEL`, and any optional settings into the container.
Confirm the port, route, model, and authentication with the Cortex operator.
The address must be reachable from inside the VexBot container. Keep the
endpoint private and restrict access to transcript content and any bearer token.

The VexBot client supports an OpenAI-compatible, non-streaming Chat Completions
POST with `model` and `messages`. It expects
`choices[0].message.content` and `choices[0].finish_reason` equal to `stop`.
The VexBot repository has no verified VM105 Cortex API contract. Leave
`CORTEX_URL` empty until the endpoint and transcript handling are confirmed.

Automated tests use mocked Discord interactions and a local HTTP server. In an
authorized test guild, open and dismiss `/stop` and confirm `/status` still
shows a recording. Submit a transcript-only recording and verify the attachment
appears in the original text channel. Then use a consented test recording to
verify that Cortex receives the full transcript and that the recap is added
to the Discord message that already holds the transcript. Repeat with an
unavailable endpoint and confirm the same message keeps the transcript and
shows the recap failure.

## Deploy a selected image

1. Choose either a published RC or a stable release and copy its exact
   `ghcr.io/vextryl/vexbot@sha256:…` reference from the successful workflow
   summary. For a public package, anonymous pulls work. Inspect the selected
   image before changing the service.

   ```bash
   set -eu
   cd /srv/compose/vexbot
   read -r -p 'Published GHCR digest reference: ' selected
   [[ "$selected" =~ ^ghcr\.io/vextryl/vexbot@sha256:[a-f0-9]{64}$ ]]
   docker pull "$selected"
   docker image inspect --format '{{.Os}}/{{.Architecture}} {{index .Config.Labels "org.opencontainers.image.version"}} {{index .Config.Labels "org.opencontainers.image.revision"}} {{json .RepoDigests}}' "$selected"
   VEXBOT_IMAGE="$selected" docker compose config --quiet
   ```

   Confirm `linux/amd64`, the version and revision from the workflow
   summary, and the selected digest in `RepoDigests` before continuing.

2. Save the last verified reference for rollback. Use Discord `/stop` and wait for
   transcript delivery if a recording is active. An RC replaces the stable
   instance in this same Compose service so only one instance uses the bot
   token.

   ```bash
   cp image.ref image.previous.ref
   export VEXBOT_IMAGE="$selected"
   docker compose up -d --no-deps --no-build --pull never vexbot
   docker compose ps --all vexbot
   docker compose logs --tail 100 vexbot
   ```

3. Check for startup and gateway errors, including repeated guild decode
   failures or reconnects. In Discord, confirm `/ping` answers, then test
   `/join`, `/status`, and `/stop` in a test voice channel and verify
   recording and transcript delivery. A running container only confirms
   process state. Record the selection only after these checks pass. Retain
   the previous verified image reference and image, including the stable
   reference if testing multiple RCs.

   ```sh
   printf '%s\n' "$selected" > image.ref
   ```

## Roll back

Select the prior verified digest from `image.previous.ref` or your rollout
record. For the first migration, use the previously verified local
`vexbot:1.0.0` image. The same Compose service and mounts apply to rollbacks.

```bash
set -eu
cd /srv/compose/vexbot
previous=$(cat image.previous.ref)
if [[ "$previous" =~ ^ghcr\.io/vextryl/vexbot@sha256:[a-f0-9]{64}$ ]]; then
  docker image inspect "$previous" >/dev/null 2>&1 || docker pull "$previous"
else
  [[ "$previous" == vexbot:1.0.0 ]]
  docker image inspect "$previous" >/dev/null
fi
export VEXBOT_IMAGE="$previous"
docker compose config --quiet
docker compose up -d --no-deps --no-build --pull never vexbot
docker compose ps --all vexbot
docker compose logs --tail 100 vexbot
```

Repeat the Discord and transcription checks, then record the verified selection.
Keep the named volume, Whisper files, and application credentials in place
throughout the rollout and rollback.

```sh
printf '%s\n' "$previous" > image.ref
```
