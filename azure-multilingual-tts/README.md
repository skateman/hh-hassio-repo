# Azure Multilingual TTS

A Home Assistant add-on that speaks Assist replies through Azure's multilingual
neural voices in a language that is not the voice's own, such as Hungarian from
`en-US-EmmaMultilingualNeural`. It is a Wyoming text-to-speech server, so it sits
in a voice pipeline next to Whisper just like Piper does, and streams each
sentence as soon as the conversation agent finishes it.
Inline `<lang>` tags from the agent switch language mid-sentence, so foreign
names keep their own pronunciation.

See [DOCS.md](DOCS.md) for setup and configuration.
