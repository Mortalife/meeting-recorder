# Meeting Recorder

*This is personal software provided without guarantee, and was almost entirely vibe coded to solve a specific need. Use at your own risk*

A system tray app that records your microphone **and** your computer's audio
output, then transcribes both locally with NVIDIA's
[Parakeet TDT 0.6b v3](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3)
(int8 ONNX). Runs on Linux and Windows as a single self-contained executable.

Recording and transcription are entirely local: the only network access is a
one-time model download on first launch.

Optionally, a finished transcript can be summarised by an AI model, or asked a
question, through any OpenAI-compatible endpoint. Those are the only features
that send a meeting off the machine, neither happens unless you ask, and
pointing them at a local server such as Ollama keeps everything on this
computer.

## What you get

Click **Start recording** in the tray. When you stop, you get a folder in
`~/Meetings` (`%USERPROFILE%\Meetings` on Windows):

```
2026-08-20 1430 Meeting/
├── transcript.md      readable transcript, timestamped
├── transcript.jsonl   one line per utterance, written as it is recognised
├── meeting.json       length, participants, sources, and the summary's status
├── summary.md         AI summary of the meeting (optional)
├── questions.md       questions you asked about it, and the answers (optional)
├── microphone.wav     what you said        (optional)
└── system.wav         what everyone else said (optional)
```

`transcript.md` looks like this:

```markdown
**Others** _[00:12]_
So the migration is done, but we're still seeing timeouts on the write path.

**You** _[00:24]_
Is that only under load, or all the time?
```

Your mic and the system output are captured as **separate streams**, so `You`
versus `Others` is never guessed at — it comes from which device the audio
arrived on.

Turn on **Identify speakers** and the far side is split into individuals too:

```markdown
**Speaker 1** _[00:02]_
And you worked on the original computer in this country, right?

**Speaker 2** _[00:05]_
I was very fortunate. The Navy ordered me into the first big computer in the
United States, Mark One at Harvard.
```

That runs NVIDIA's [streaming Sortformer](https://huggingface.co/nvidia/diar_streaming_sortformer_4spk-v2.1)
locally, alongside transcription. It is **off by default** because it needs a
second model, another ~490 MB. See [Speaker identification](#speaker-identification).

## Requirements

- **Linux:** PulseAudio or PipeWire (any modern desktop), plus a tray that
  supports StatusNotifierItem — GNOME needs the AppIndicator extension.
- **Windows:** Windows 10 or later. System audio uses WASAPI loopback.
- ~700 MB of disk for the speech model, downloaded once to your user cache
  directory, plus ~490 MB more if you turn on speaker identification.
- An OpenAI-compatible API endpoint, only if you want AI summaries. It can be a
  hosted service or a local server; nothing is contacted until you enable it.
- Roughly 1 CPU core while transcribing. On a modern laptop the model runs at
  about **25-35x realtime**, so it keeps up with a live meeting easily.

## Install

Download a release binary, or build it yourself:

```bash
make deps      # fetch the ONNX Runtime libraries (once)
make gui-deps  # Linux only: headers for the settings window (once)
make build     # -> build/meeting-recorder
make run
```

Building needs Go 1.24+ and a C toolchain (cgo, for the audio backend). The
settings window is built with [Fyne](https://fyne.io), which on Linux needs
OpenGL and windowing development headers at compile time — that is what
`make gui-deps` installs. The resulting binary links against libraries every
desktop already has, so users of a release build need install nothing.

For Windows cross-compilation from Linux:

```bash
sudo apt install gcc-mingw-w64-x86-64
make windows  # -> build/meeting-recorder.exe
```

Windows needs no equivalent of `gui-deps`: Fyne's Windows driver uses the
OpenGL that ships with the OS.

The Windows executable carries its own icon, application manifest and version
info. Those live in a committed resource object
(`cmd/meeting-recorder/rsrc_windows_amd64.syso`) that the Go linker picks up
automatically, so a Windows build needs nothing beyond the compiler.

## Using it

The tray menu carries everything:

| Item | What it does |
| --- | --- |
| **Start / Stop recording** | Toggles capture. The icon turns red while recording. |
| **Open recordings folder** | Reveals the last session (or `~/Meetings`). |
| **Meetings…** | Opens the meetings window: every recorded meeting with its summary, transcript, details and questions. |
| **Last meeting: …** | Appears once a meeting stops. Says whether its summary is ready or failed, and opens it. |
| **Settings…** | Opens the settings window: recording options, the AI endpoint, summaries and questions. |
| **Record microphone** | Capture what you say. |
| **Record system audio** | Capture what comes out of your speakers. |
| **Keep audio files** | Also save a WAV per source. Turn off to keep only text. |
| **Microphone / System audio device** | Pick a specific endpoint, or follow the OS default. |

Choices persist across launches. While recording, the menu shows elapsed time,
a running line count, and the most recent line recognised.

Everything except device selection is also available in the settings window,
which is where the AI endpoint, summary and question options live.

### Selecting the right system-audio device

- **Windows** lists your playback devices. Pick the one you actually hear the
  meeting through.
- **Linux** lists `.monitor` sources — the loopback of each output sink. If you
  hear the meeting through your headphones, pick that sink's monitor.

Monitor sources are hidden from the microphone list so the two can't
accidentally be pointed at the same stream.

### Headless mode

For machines without a tray, or for scripting:

```bash
meeting-recorder -headless -title "Design review"
# transcript streams to stdout; Ctrl-C stops and writes the files
```

Flags: `-mic=false` / `-system=false` to pick sources, `-out DIR` for the
output location, `-threads N` to cap CPU use, `-version` to print the build
version. Command line flags apply to that run only — they never overwrite the
choices you made in the tray menu.

There is also `meeting-recorder ask` for questions about past meetings; see
[asking a question](#asking-a-question).

### Extra tools

```bash
go run ./cmd/list-devices                # what the app can see
go run ./cmd/transcribe-file file.wav    # transcribe an existing recording
go run ./cmd/inspect-onnx model.onnx     # dump a graph's tensor signature
go run ./cmd/diarise-file -model ~/.cache/meeting-recorder/models/parakeet-tdt-0.6b-v3-int8/sortformer.onnx file.wav
```

`diarise-file` prints the speaker turns for a recording, which is the quickest
way to check diarisation against audio where you know who talks when. Its
`-chunk 200` flag feeds the audio in small pieces, exercising the same
buffering path a live recording uses.

## The AI endpoint

One endpoint serves both AI features: summarising a meeting when it ends, and
answering a question you ask about one afterwards. It is configured once, in
**Settings… → AI**.

| Field | Meaning |
| --- | --- |
| **Endpoint** | An OpenAI-compatible API root. `/chat/completions` is appended to it. |
| **Model** | The model name that endpoint expects, e.g. `gpt-4o-mini` or `llama3.1`. |
| **API key** | Sent as a bearer token, or omitted entirely if left empty. |
| **Timeout** | How long to wait, in seconds. Default 300, because a local model on CPU is slow. |

**Test connection** sends a one-line throwaway transcript to whatever is
currently typed into the form, so you can check an endpoint and key before
saving them.

Nothing is sent anywhere until you either switch summaries on or ask a
question. Both have their own system prompt on the same tab; leave either
empty to use the built-in one.

### Summaries

When a recording stops, the transcript can be sent to the model, which writes
`summary.md` next to it. This is off until you tick **Summarise each meeting
when it ends**.

While a summary is being written, the tray status line says so — *Summarising
the last meeting…* — and returns to *Ready* when the file lands. Summarising
does not block anything: the app stays ready, so you can start the next meeting
while the last one is still being written up, and the status line then shows
both.

When processing finishes, a desktop notification says so: *Meeting summary
ready* with the one-line headline, *Meeting saved, but the summary failed* with
the reason, or just *Meeting saved* when summaries are off. On Linux, clicking it
opens that meeting in the meetings window. The tray's **Last meeting** entry says
the same thing and stays there after the notification is gone. Notifications can
be switched off on the Recording tab of the settings window.

To summarise a meeting again — because the first attempt failed, or to try a
better model or prompt — open it in the meetings window and press **Summarise
this meeting**, **Try again** or **Re-summarise**, or from a terminal:

```console
$ meeting-recorder summarise                     # the most recent meeting
$ meeting-recorder summarise -meeting standup
```

This works whether or not automatic summaries are on: asking for one is the
consent. The existing `summary.md` is only replaced once the new one has been
written, so a retry that fails costs nothing.

Any server speaking the `/chat/completions` shape works. Some endpoints:

| Provider | Endpoint |
| --- | --- |
| OpenAI | `https://api.openai.com/v1` |
| Ollama | `http://localhost:11434/v1` |
| llama.cpp / LM Studio | `http://localhost:8080/v1` |
| OpenRouter | `https://openrouter.ai/api/v1` |

The default prompt asks for a summary, key points, decisions and action items,
and tells the model the transcript is machine-made so it forgives mis-heard
words rather than quoting them as fact. Speaker labels are passed through as
they appear in `transcript.md`, so a diarised recording lets the model
attribute action items to `Speaker 2`.

A second, much shorter request then asks for a one-line description of the
meeting, which is stored in `summary.md`'s front matter:

```markdown
---
summary: "Pricing agreed for the Q4 launch"
---
```

That line is what the meeting list shows against each time, so a folder full of
`2026-08-25 1430 Meeting` is still readable. Meetings with no summary — or
summarised before this existed — fall back to their folder title, and editing
the line by hand changes what the list shows.

### The meetings window

**Meetings…** in the tray opens a window with every recorded meeting down the
left, newest first and grouped by day, named by its one-line headline and
flagged where a summary failed or never ran. A search box narrows it by
headline, title or date. The selected meeting is headed by its headline, when
it ran, and who spoke, and has four tabs:

- **Summary**: the rendered summary and which model wrote it, with copy and
  **Re-summarise**. A summary in progress, a failed attempt (with the error and
  **Try again**) or one that was interrupted shows as a notice above it.
- **Transcript**: the transcript as a conversation, each speaker in their own
  colour beside the time they spoke, with a copy button.
- **Ask**: questions about the meeting, described below.
- **Details**: date, start and end time, length, participants, utterance
  count, which audio was captured, whether speakers were identified, and the
  folder. Meetings recorded before `meeting.json` existed get what can be read
  from their transcript log, marked as estimates.

The window re-reads the recordings folder every few seconds, so a summary the
tray finishes while the window is open appears without reopening it.

### Asking a question

Pick a meeting in the meetings window, open **Ask**, type a question and press
Enter. The transcript and the question go to the same endpoint. The answer appears in the window and is appended to `questions.md` in
that meeting's folder, along with which model produced it.

Everything already asked about the selected meeting is shown below the answer,
so a question someone has already paid for is read rather than asked again.
Picking a different meeting swaps that list for its own.

The same thing from a terminal:

```console
$ meeting-recorder ask "what did we decide about pricing?"
$ meeting-recorder ask -meeting standup "who is sending the contract?"
$ meeting-recorder ask -list
```

`-meeting` takes a folder name or any part of one — a date, a title, or both.
With no `-meeting`, the most recent is used. A fragment matching more than one
meeting is an error naming them rather than a guess: an answer never says which
meeting it came from, so answering about the wrong one is worse than not
answering.

The question prompt differs from the summary one in the ways that matter for a
question: no imposed section structure, and an instruction to say plainly when
the transcript does not contain the answer.

Neither the window nor the command loads the speech model or opens an audio
device, so both start instantly and work while a meeting is being recorded.

### Where the key is stored

In the settings file, which is written `0600` (owner-only):

- Linux: `~/.config/meeting-recorder/settings.json`
- Windows: `%APPDATA%\meeting-recorder\settings.json`

That is a plain file, not a system keychain. If you would rather it never
touched disk, leave the field empty and set `MEETING_RECORDER_API_KEY` in the
environment instead — it overrides whatever is stored.

### Failure behaviour

Summarisation runs in the background, after the transcript is already written.
If the endpoint is unreachable, the key is wrong or the model errors, the
failure is recorded in `meeting.json`, reported by notification, and shown in
the meetings window with the option to try again. The recording itself is never
at risk. In headless mode it runs synchronously instead, since that process is
about to exit. A transcript longer than ~200k characters (a very long meeting) is
sent with its middle elided and the ends kept, since decisions tend to land at
the close of a meeting.

## How it works

```
mic ──────────┐                    ┌─ segmenter ─┐
              ├─ miniaudio ──────► │  (VAD)      │ ──► Parakeet TDT ──► transcript
loopback ─────┘   16 kHz mono f32  └─ segmenter ─┘      (int8 ONNX)
                        │                                    ▲
                        └────────► Sortformer ───────────────┘
                                   (optional)   speaker turns
```

1. **Capture** — [miniaudio](https://miniaud.io) opens both devices and
   resamples to 16 kHz mono float32. On Windows, system audio uses the WASAPI
   loopback device type; on Linux it's the PulseAudio/PipeWire monitor source.
2. **Segmentation** — an energy VAD (`internal/vad`) cuts the stream into
   utterances at pauses, with 300 ms of pre-roll so no word gets clipped. The
   noise floor is the quietest frame in a rolling 3-second window rather than a
   running average, because an average gets dragged upward by speech and goes
   deaf if you start recording mid-conversation.
3. **Transcription** — three ONNX graphs run in sequence: a mel preprocessor,
   a Conformer encoder, and an RNN-T decoder/joint driven by a greedy TDT
   search. The TDT joint emits a *duration* alongside each token, letting the
   decoder skip up to 4 encoder frames at a time.
4. **Speaker identification** (optional) — the system-audio stream is also fed
   to Sortformer, which reports who was talking when. Utterances are held back
   until it has caught up with them, then cut at speaker changes before being
   transcribed. See below.
5. **Output** — each line is appended to `transcript.jsonl` immediately, so a
   crash mid-meeting still leaves every utterance on disk. The readable
   `transcript.md` is rendered at the end, sorted by time, and the JSONL is
   rewritten once with the speaker names.

### Layout

| Package | Responsibility |
| --- | --- |
| `internal/audio` | Device enumeration, capture, WAV read/write |
| `internal/vad` | Energy-based utterance segmentation |
| `internal/mel` | Log-mel frontend for the diariser |
| `internal/diar` | Streaming Sortformer session, speaker cache, turn timeline |
| `internal/asr` | The three ONNX sessions and the TDT greedy decoder |
| `internal/recorder` | Session lifecycle, pipeline wiring, transcript output |
| `internal/app` | State machine shared by the tray and headless modes |
| `internal/trayui` | Tray icon and menu |
| `internal/settingsui` | Fyne settings window, run as its own process |
| `internal/meetingsui` | Fyne meetings window, run as its own process |
| `internal/meetings` | Finds recorded meetings on disk, reads them back, keeps `meeting.json` |
| `internal/summary` | Writes a meeting's summary and records how the attempt went |
| `internal/notify` | Desktop notifications from the tray (D-Bus, Windows toast, osascript) |
| `internal/ask` | Answers a question about one meeting and logs the exchange |
| `internal/llm` | OpenAI-compatible chat completions client |
| `internal/appicon` | The window icon shared by both Fyne windows |
| `internal/modelstore` | First-run model download |
| `internal/ortlib` | Embeds the ONNX Runtime and extracts it at startup |

The ONNX Runtime shared library is embedded in the executable and unpacked to a
content-addressed path in your cache directory on first run — which is why the
binary is ~36 MB and needs nothing installed alongside it.

## Icons

The tray icons, the Fyne windows' icon and the executable's icon are all
drawn in code by `scripts/genicons` — a microphone rendered on a 64-unit grid,
in grey when idle and red while recording. The window and the `.exe` share the
red one, so the taskbar entry, the title bar and the file all read as the same
application.

```bash
make icons    # redraw the icons
make winres   # redraw them and rebuild the Windows resource object
```

Two details are load-bearing and easy to get wrong if you edit the generator:

- **Every size is rendered natively**, not downscaled from one master. The
  glyph also sheds detail as it shrinks: below 32px the stand goes, below 20px
  the cradle goes too, because at 16px all three elements merge into a blob.
- **ICO entries are stored as device-independent bitmaps, not PNG.** PNG
  entries are valid since Vista and the shell reads them, but the Win32
  `LoadImage` call cannot decode them — and that is exactly how the systray
  library loads the tray icon, so a PNG-based ICO shows up as nothing at all in
  the notification area. Only the 256x256 entry stays PNG.

`image.RGBA` is alpha-premultiplied, which matters in both directions: the
downsampler has to store premultiplied colour, and the DIB encoder has to undo
it again.

## Speaker identification

Turning on **Identify speakers** in the tray menu (or passing `-diarise`) runs
NVIDIA's [Streaming Sortformer 4spk v2.1](https://huggingface.co/nvidia/diar_streaming_sortformer_4spk-v2.1)
over the system-audio stream, labelling the far side as `Speaker 1`, `Speaker 2`
and so on instead of a single `Others`.

Sortformer is end-to-end: one graph does voice activity detection, speaker
change detection, overlap and attribution together. There is no separate
embedding model and no clustering step, which is why this costs one extra ONNX
file rather than a pipeline.

Only system audio is diarised. Your microphone is one person, and that person
is you.

### What it costs

Measured on a Ryzen 7 7700X, per 9.92-second chunk:

| Threads | Per chunk | Realtime factor |
| --- | --- | --- |
| 1 | 969 ms | 10x |
| 2 | 517 ms | 19x |
| 4 | 303 ms | 32x |
| 8 | 207 ms | 48x |

So it is idle roughly 97% of the time and comfortably shares a machine with
the recogniser. The model file is ~490 MB, downloaded the first time you turn
the feature on.

### Reconciling speakers with utterances

The interesting problem is not diarisation itself but making it agree with the
segmenter. The VAD cuts on silence, and in real conversation the pause between
two people is usually *shorter* than that threshold — so one detected utterance
routinely contains a handover. Transcribing it whole and labelling it with
whoever spoke most silently loses the other speaker. Before this was handled,
a two-person interview came out as one block attributed to one speaker.

So utterances from the diarised stream are **held back** until Sortformer has
processed past their end, then split wherever the speaker changes, and each
piece is transcribed separately. Runs shorter than 500 ms are absorbed into
their neighbour, so a murmured "mhm" over somebody else does not chop their
sentence into three fragments.

The cost is latency: Sortformer works in ~10-second chunks, so system-audio
lines appear in the live tray about ten seconds behind the microphone's. The
finished files are unaffected — everything is sorted by timestamp at the end.

### Streaming state

The ONNX graph holds no state between calls. What makes speaker identities
stable across an hour-long meeting is the **arrival-order speaker cache**, kept
in `internal/diar` outside the graph: a fixed 188-frame summary of everyone
heard so far. When it overflows, frames are not dropped oldest-first — that
would forget somebody who spoke early and returns later. Every cached frame is
scored for how cleanly it identifies a single speaker, and the cache is rebuilt
from the best ones with a quota per speaker, so a talkative participant cannot
evict a quiet one.

### Two frontends, on purpose

`internal/mel` recomputes the log-mel spectrogram that `nemo128.onnx` already
produces for Parakeet. That duplication is deliberate: Parakeet's preprocessor
is configured `normalize='per_feature'`, so its output is standardised to zero
mean and unit variance per bin — measured at mean `+0.0000`, std `0.9995`.
Sortformer's is configured `normalize='NA'` and wants the raw log-mel. Feeding
one model the other's features fails *silently*: the graph runs happily and
returns confident nonsense.

### The Fyne windows are separate processes

`meeting-recorder -settings` and `meeting-recorder -meetings` open the
settings and meetings windows, and the tray launches exactly those when you
click **Settings…** or **Meetings…** (`-meetings -meeting <folder>` opens on one
meeting, which is what a notification click does). Neither is a window inside the tray process
because systray and Fyne each expect to own the main thread and its event
loop, and on Windows they want different ones. Rather than restructure the
tray's event loop around a dialog, the two processes share the settings file:
the window writes it, and the tray re-reads it when the window exits, then
brings its own checkboxes back into line.

Two useful consequences: the OpenGL context only exists while a window is
open, and both windows work on a machine with no working tray at all. The tray
refuses to open a second copy of either while one is up, so two of them can
never race to write the same file. The question window needs nothing but the
settings file and a transcript — no audio device, no ONNX runtime, no speech
model — which is why it opens instantly even mid-recording.

## Tuning

Segmentation defaults live in `internal/vad`. The ones worth knowing:

| Setting | Default | Effect |
| --- | --- | --- |
| `Silence` | 700 ms | Pause length that ends an utterance. Lower it for snappier lines, raise it if sentences get chopped mid-thought. |
| `MaxSegment` | 20 s | Hard cap for someone who never pauses. |
| `MinSegment` | 250 ms | Speech shorter than this is discarded, which drops coughs and keyboard clicks. |
| `PreRoll` | 300 ms | Audio kept before speech onset. |

Diarisation post-processing lives in `internal/diar`. `CallhomeConfig` is the
default (NVIDIA's tuning for conversational telephone speech); `DIHARD3Config`
keeps much shorter turns and is worth trying for far-field or meeting-room
audio. `cmd/diarise-file -preset dihard3` compares them without rebuilding.

## Limitations

- **Diarisation caps at four speakers.** Sortformer attributes speech to at
  most four voices and degrades beyond that, so a large call will merge some
  participants. It also names nobody: speakers are `Speaker 1`, `Speaker 2`, in
  order of first appearance, and matching those to real names is manual.
- **Speakers are per-recording.** Nothing is remembered between meetings, so
  the same colleague may be `Speaker 2` today and `Speaker 1` tomorrow.
- **Diarisation is off by default**, since it costs a second ~490 MB model.
- **The VAD is energy-based**, not a neural VAD. It handles a normal room well
  but will pass through loud sustained non-speech such as music.
- **x64 only.** ARM would need the matching ONNX Runtime builds added to
  `scripts/fetch-onnxruntime.sh`.
- Parakeet v3 is multilingual (25 European languages) and auto-detects; it does
  not take a language hint through this app.

## Releases

`.github/workflows/release.yml` builds both executables and attaches them to
the GitHub release. Publishing a release tagged `v1.2.3` runs it, and it:

1. installs mingw-w64 and the OpenGL/windowing headers Fyne needs
2. runs `make deps` — the ONNX Runtime libraries are gitignored, so they must
   be fetched before anything is built
3. runs the tests, before spending time on two compiles
4. builds `meeting-recorder-1.2.3-linux-amd64` and
   `meeting-recorder-1.2.3-windows-amd64.exe`, stamping the tag as the version
5. checks each binary is really for the platform it claims
6. uploads both plus `SHA256SUMS` as workflow artifacts, and attaches the same
   files to the release

Both targets are cross-compiled from a single Ubuntu runner rather than split
across a matrix with a native Windows one. `scripts/fetch-onnxruntime.sh` is a
bash script that downloads the Linux `.so` and the Windows `.dll` together, and
both get embedded into the executables at build time; splitting the build would
mean running it twice — once on a runner with no bash — to fetch libraries each
job would then mostly discard.

To exercise the build without cutting a release, run it from the Actions tab
(**Release → Run workflow**). That path uploads the artifacts but publishes
nothing to a release.

The version is whatever `VERSION` is set to, which the workflow passes from the
tag. Locally that means:

```bash
make build VERSION=1.2.3-rc1
```

## Licensing

This code is yours to license as you like. Note the pieces it builds on:
the Parakeet model is CC-BY-4.0, ONNX Runtime and miniaudio are MIT.

The diariser is NVIDIA's `diar_streaming_sortformer_4spk-v2.1`, under the
[NVIDIA Open Model License](https://www.nvidia.com/en-us/agreements/enterprise-software/nvidia-open-model-license/),
which permits commercial use with attribution. NVIDIA publishes only a `.nemo`
checkpoint, which needs PyTorch to read, so the ONNX conversion is fetched from
a community mirror — and that is exactly why `internal/modelstore` pins its
SHA-256 and rejects the download if it does not match.

Note that the older `diar_sortformer_4spk-v1` is CC-BY-**NC**-4.0. This app
does not use it.
