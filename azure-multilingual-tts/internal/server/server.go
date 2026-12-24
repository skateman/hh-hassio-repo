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
	Voice   string // default voice, used when Home Assistant asks for none
	Content string // language of the replies, e.g. "hu-HU"
	Rate    string
	Version string
	Log     *slog.Logger

	// voices offered to Home Assistant, once Azure has listed them; until
	// then only the default voice is offered and any well-formed inline
	// language is tried.
	voices atomic.Pointer[catalog]
}

// Voice is one voice the server can speak with.
type Voice struct {
	Name        string
	Description string
	Locales     []string // languages the voice speaks
	// Hidden voices are not offered to Home Assistant, but still speak
	// requests that name them or ask for no voice.
	Hidden bool
}

type catalog struct {
	list   []Voice
	byName map[string]Voice
}

// SetVoices sets the voices offered to Home Assistant. Their locales decide
// which inline <lang> tags are honoured; tags for anything else are ignored
// instead of failing the request.
func (s *Server) SetVoices(voices []Voice) {
	c := &catalog{list: voices, byName: make(map[string]Voice, len(voices))}
	for _, v := range voices {
		c.byName[v.Name] = v
	}
	s.voices.Store(c)
}

func (s *Server) resolver(voice string) ssml.Resolver {
	var known []string
	if c := s.voices.Load(); c != nil {
		known = c.byName[voice].Locales
	}
	return func(lang string) (string, bool) {
		if strings.EqualFold(lang, s.Content) {
			return "", true
		}
		if known == nil {
			return lang, true
		}
		for _, l := range known {
			if strings.EqualFold(l, lang) {
				return l, true
			}
		}
		return "", false
	}
}

// pickVoice returns the requested voice if it is on offer, else the default.
func (s *Server) pickVoice(requested string) string {
	if requested == "" || requested == s.Voice {
		return s.Voice
	}
	if c := s.voices.Load(); c != nil {
		if _, ok := c.byName[requested]; ok {
			return requested
		}
	}
	s.Log.Warn("unknown voice requested, using the default", "requested", requested, "default", s.Voice)
	return s.Voice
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
	segs := ssml.Parse(ssml.Clean(text), s.resolver(voice))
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

func (s *session) info() map[string]any {
	attribution := map[string]any{
		"name": "Microsoft Azure AI Speech",
		"url":  "https://learn.microsoft.com/azure/ai-services/speech-service/",
	}
	var offered []Voice
	if c := s.voices.Load(); c != nil {
		for _, v := range c.list {
			if !v.Hidden {
				offered = append(offered, v)
			}
		}
	}
	if len(offered) == 0 {
		offered = []Voice{{Name: s.Voice, Description: s.Voice}}
	}
	languages := []string{languageCode(s.Content)}
	voices := make([]any, 0, len(offered))
	for _, v := range offered {
		voices = append(voices, map[string]any{
			"name":        v.Name,
			"attribution": attribution,
			"installed":   true,
			"description": v.Description,
			"version":     nil,
			"languages":   languages,
			"speakers":    nil,
		})
	}
	program := map[string]any{
		"name":                          "azure-multilingual-tts",
		"attribution":                   attribution,
		"installed":                     true,
		"description":                   "Azure multilingual voices in any supported language",
		"version":                       s.Version,
		"voices":                        voices,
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
