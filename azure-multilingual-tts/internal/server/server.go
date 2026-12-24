// Package server answers Wyoming TTS requests from Home Assistant.
package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/azure"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/sentences"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/ssml"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/wyoming"
)

// Synthesizer turns SSML into 16-bit mono PCM at azure.SampleRate, passing it
// to emit as it arrives.
type Synthesizer interface {
	Synthesize(ctx context.Context, ssml string, emit func([]byte) error) error
}

type Server struct {
	Synth   Synthesizer
	Voice   string
	Content string // language of the replies, e.g. "hu-HU"
	Rate    string
	Version string
	Log     *slog.Logger

	// languages the voice can speak, once Azure has told us; until then any
	// well-formed inline language is tried.
	languages atomic.Pointer[[]string]
}

// SetVoiceLanguages records the locales the voice can speak, so inline <lang>
// tags for anything else are ignored instead of failing the request.
func (s *Server) SetVoiceLanguages(locales []string) {
	s.languages.Store(&locales)
}

func (s *Server) resolve(lang string) (string, bool) {
	if strings.EqualFold(lang, s.Content) {
		return "", true
	}
	known := s.languages.Load()
	if known == nil {
		return lang, true
	}
	for _, l := range *known {
		if strings.EqualFold(l, lang) {
			return l, true
		}
	}
	return "", false
}

// Serve accepts connections until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Handle(ctx, conn)
		}()
	}
}

// Handle serves one client connection until it closes or a request fails.
func (s *Server) Handle(ctx context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()

	sess := &session{Server: s, w: conn}
	r := bufio.NewReader(conn)
	for {
		ev, err := wyoming.Read(r)
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				s.Log.Debug("connection closed", "error", err)
			}
			return
		}
		if err := sess.handle(ctx, ev); err != nil {
			s.Log.Error("request failed", "event", ev.Type, "error", err)
			_ = wyoming.Write(conn, wyoming.Event{
				Type: "error",
				Data: map[string]any{"text": err.Error(), "code": "synthesis-failed"},
			})
			return
		}
	}
}

type session struct {
	*Server
	w         io.Writer
	streaming bool
	voice     string
	splitter  sentences.Splitter
}

func (s *session) handle(ctx context.Context, ev *wyoming.Event) error {
	switch ev.Type {
	case "describe":
		return wyoming.Write(s.w, wyoming.Event{Type: "info", Data: s.info()})

	case "synthesize":
		if s.streaming {
			// Sent alongside a stream only for older servers; the stream carries the text.
			return nil
		}
		return s.speak(ctx, ev.String("text"), s.pickVoice(ev.VoiceName()), true)

	case "synthesize-start":
		s.streaming = true
		s.voice = s.pickVoice(ev.VoiceName())
		s.splitter = sentences.Splitter{}
		return nil

	case "synthesize-chunk":
		if !s.streaming {
			return nil
		}
		for _, sentence := range s.splitter.Add(ev.String("text")) {
			if err := s.speak(ctx, sentence, s.voice, false); err != nil {
				return err
			}
		}
		return nil

	case "synthesize-stop":
		if !s.streaming {
			return nil
		}
		s.streaming = false
		if rest := s.splitter.Finish(); rest != "" {
			if err := s.speak(ctx, rest, s.voice, false); err != nil {
				return err
			}
		}
		return wyoming.Write(s.w, wyoming.Event{Type: "synthesize-stopped"})
	}
	return nil
}

// speak sends one audio-start … audio-stop stream for text. Text without
// anything to say is skipped unless always is set, as a one-shot request must
// still be answered with an (empty) audio stream.
func (s *session) speak(ctx context.Context, text, voice string, always bool) error {
	segs := ssml.Parse(ssml.Clean(text), s.resolve)
	if strings.TrimSpace(ssml.Plain(segs)) == "" {
		if !always {
			return nil
		}
		segs = nil
	}

	format := map[string]any{"rate": azure.SampleRate, "width": azure.SampleWidth, "channels": azure.Channels}
	if err := wyoming.Write(s.w, wyoming.Event{Type: "audio-start", Data: format}); err != nil {
		return err
	}
	if len(segs) > 0 {
		if err := s.synthesize(ctx, segs, voice, format); err != nil {
			return fmt.Errorf("synthesize: %w", err)
		}
	}
	return wyoming.Write(s.w, wyoming.Event{Type: "audio-stop"})
}

func (s *session) synthesize(ctx context.Context, segs []ssml.Segment, voice string, format map[string]any) error {
	v := ssml.Voice{Name: voice, Content: s.Content}
	doc, err := ssml.Build(segs, v, s.Rate)
	if err != nil {
		return err
	}
	s.Log.Debug("synthesizing", "ssml", doc)

	emitted := false
	emit := func(pcm []byte) error {
		emitted = true
		return wyoming.Write(s.w, wyoming.Event{Type: "audio-chunk", Data: format, Payload: pcm})
	}
	err = s.Synth.Synthesize(ctx, doc, emit)

	// A rejected language switch should cost the name's pronunciation, not
	// the whole reply: retry once in the reply's own language.
	var herr *azure.HTTPError
	if errors.As(err, &herr) && herr.Status == http.StatusBadRequest && !emitted && ssml.Foreign(segs) {
		s.Log.Warn("Azure rejected inline language switches; speaking without them", "error", err)
		plain := []ssml.Segment{{Text: ssml.Plain(segs)}}
		if doc, err = ssml.Build(plain, v, s.Rate); err != nil {
			return err
		}
		err = s.Synth.Synthesize(ctx, doc, emit)
	}
	return err
}

func (s *session) pickVoice(requested string) string {
	if requested != "" && requested != s.Voice {
		s.Log.Debug("unknown voice requested, using default", "requested", requested)
	}
	return s.Voice
}

func (s *session) info() map[string]any {
	attribution := map[string]any{
		"name": "Microsoft Azure AI Speech",
		"url":  "https://learn.microsoft.com/azure/ai-services/speech-service/",
	}
	voice := map[string]any{
		"name":        s.Voice,
		"attribution": attribution,
		"installed":   true,
		"description": "Azure neural voice speaking " + s.Content,
		"version":     nil,
		"languages":   []string{languageCode(s.Content)},
		"speakers":    nil,
	}
	program := map[string]any{
		"name":                          "azure-multilingual-tts",
		"attribution":                   attribution,
		"installed":                     true,
		"description":                   "Azure multilingual voices in any supported language",
		"version":                       s.Version,
		"voices":                        []any{voice},
		"supports_synthesize_streaming": true,
	}
	empty := []any{}
	return map[string]any{
		"asr": empty, "tts": []any{program}, "handle": empty, "intent": empty,
		"wake": empty, "mic": empty, "snd": empty,
	}
}

// languageCode converts "hu-HU" to the "hu_HU" form Wyoming voices advertise.
func languageCode(locale string) string {
	b := []byte(locale)
	for i, c := range b {
		if c == '-' {
			b[i] = '_'
		}
	}
	return string(b)
}
