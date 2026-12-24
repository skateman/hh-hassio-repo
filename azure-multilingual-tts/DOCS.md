# Azure Multilingual TTS

Speaks Assist replies through an Azure multilingual neural voice in the
language you choose. These voices often sound more natural than a language's
native voices and can say foreign names in their own language, but other
Microsoft integrations only offer each voice for its primary language:

| | Home Assistant `microsoft` | `wyoming-microsoft-tts` | this add-on |
| --- | --- | --- | --- |
| Use `en-US-EmmaMultilingualNeural` for Hungarian | no | no | yes |
| Mark the text as the reply language | — | no | yes |
| Switch language mid-sentence (`<lang>`) | breaks on `&` | breaks on `&` | yes, validated |
| Stream sentence by sentence | no | yes | yes |

Marking the language matters: left alone, a multilingual voice guesses the
language per sentence and drifts toward its own, reading Hungarian with English
sounds. The replies are wrapped in `<lang xml:lang="hu-HU">` instead.

It is a [Wyoming](https://www.home-assistant.io/integrations/wyoming/) server,
like Piper, so it sits in a voice pipeline next to Whisper (speech-to-text) and
does not depend on it.

## Setup

1. Create an [Azure AI Speech](https://portal.azure.com/#create/Microsoft.CognitiveServicesSpeechServices)
   resource. The free F0 tier covers 500 000 characters a month.
2. Enter its key and region in the add-on configuration and start it.
3. Home Assistant discovers the service: accept it under
   **Settings → Devices & services**.
4. In **Settings → Voice assistants**, choose *azure-multilingual-tts* as the
   text-to-speech engine of an assistant in the configured language.

## Options

| Option | Default | |
| --- | --- | --- |
| `azure_key` | — | Speech resource key |
| `azure_region` | `westeurope` | Speech resource region |
| `language` | `hu-HU` | language of the replies |
| `voice` | `en-US-EmmaMultilingualNeural` | any Azure voice that speaks `language` |
| `rate` | `+10%` | `0` for the voice's own pace |
| `debug_logging` | `false` | log every synthesized sentence |

At startup the add-on checks that the voice exists in the region and speaks the
configured language, and logs an error if not. A voice whose own language is
`language`, such as `hu-HU-NoemiNeural`, also works; its text is not wrapped.

## Foreign names in replies

A conversation agent can mark words to be spoken in another language, so a
Slovak name in a Hungarian reply is pronounced the Slovak way instead of being
read with Hungarian letters (*Michalovce* rather than *Micsalovce*). Add a line like
this to the agent's instructions:

```text
Szlovák tulajdonneveket tegyél <lang xml:lang="sk-SK">…</lang> közé.
```

The reply `Holnap <lang xml:lang="sk-SK">Michalovce</lang> felé indulunk.` is then
spoken with one voice that switches language for the name only.

- Only `<lang xml:lang="…">` is honoured, and only for languages the voice
  speaks; any other tag is dropped unspoken, and a tag for an unsupported
  language leaves its text in the reply language.
- Nested tags are fine: Azure ignores a `<lang>` inside another one, so they are
  flattened before synthesis.
- A tag may arrive split across streamed chunks, and a tagged section may span
  sentences.
- If Azure still rejects a request with a switch, the sentence is retried
  without it, so a reply is never lost to markup.

Home Assistant shows the reply text as written, so the tags are visible in the
Assist dialog and the conversation history. Keep the instruction to proper
names to keep that noise low.

## Latency

Audio is forwarded as Azure produces it, and when the conversation agent
streams its answer, each sentence is spoken as soon as it is complete instead
of waiting for the whole reply. The connection to Azure is kept open between
requests. Sentence splitting is tuned for Hungarian punctuation (ordinals such
as *2026. augusztus 4.* and abbreviations such as *kb.* do not end a sentence).

Speech is synthesized in the cloud, so requests need internet access and the
text of every reply is sent to Microsoft.

## Running outside Home Assistant

The server reads `/data/options.json`, and environment variables override it:

```bash
AZURE_SPEECH_KEY=… AZURE_SPEECH_REGION=westeurope \
  go run ./cmd/azure-multilingual-tts -uri tcp://127.0.0.1:10200 -config ''
```

`AZURE_SPEECH_LANGUAGE`, `AZURE_SPEECH_VOICE` and `AZURE_SPEECH_RATE` override
the remaining options. Point a Wyoming integration at the host and port to use
it.
