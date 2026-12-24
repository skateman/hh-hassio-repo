package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/azure"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/wyoming"
)

type fakeSynth struct {
	mu   sync.Mutex
	docs []string
	fail bool
	// rejectForeign answers HTTP 400 to any document switching to Slovak.
	rejectForeign bool
}

func (f *fakeSynth) Synthesize(_ context.Context, doc string, emit func([]byte) error) error {
	f.mu.Lock()
	f.docs = append(f.docs, doc)
	f.mu.Unlock()
	if f.fail {
		return errors.New("boom")
	}
	if f.rejectForeign && strings.Contains(doc, "sk-SK") {
		return &azure.HTTPError{Status: http.StatusBadRequest, Body: "bad lang"}
	}
	return emit([]byte{0, 0, 0, 0})
}

// exchange sends events and returns the event types the server answered with.
func exchange(t *testing.T, synth *fakeSynth, events ...wyoming.Event) ([]string, []*wyoming.Event) {
	t.Helper()
	return exchangeWith(t, synth, nil, events...)
}

func exchangeWith(t *testing.T, synth *fakeSynth, locales []string, events ...wyoming.Event) ([]string, []*wyoming.Event) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dialed, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client := dialed.(*net.TCPConn)
	defer client.Close()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		Synth: synth, Voice: "en-US-EmmaMultilingualNeural", Content: "hu-HU",
		Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if locales != nil {
		srv.SetVoiceLanguages(locales)
	}
	done := make(chan struct{})
	go func() {
		srv.Handle(context.Background(), conn)
		close(done)
	}()

	var types []string
	var got []*wyoming.Event
	read := make(chan struct{})
	go func() {
		defer close(read)
		r := bufio.NewReader(client)
		for {
			ev, err := wyoming.Read(r)
			if err != nil {
				return
			}
			types = append(types, ev.Type)
			got = append(got, ev)
		}
	}()
	for _, ev := range events {
		if err := wyoming.Write(client, ev); err != nil {
			break
		}
	}
	// Half-close like a client that has sent its request and awaits the reply.
	client.CloseWrite()
	<-done
	<-read
	return types, got
}

func TestDescribe(t *testing.T) {
	_, got := exchange(t, &fakeSynth{}, wyoming.Event{Type: "describe"})
	if len(got) != 1 || got[0].Type != "info" {
		t.Fatalf("got %v", got)
	}
	tts := got[0].Data["tts"].([]any)[0].(map[string]any)
	voice := tts["voices"].([]any)[0].(map[string]any)
	if tts["supports_synthesize_streaming"] != true || voice["languages"].([]any)[0] != "hu_HU" {
		t.Fatalf("unexpected info: %v", tts)
	}
}

func TestSynthesize(t *testing.T) {
	synth := &fakeSynth{}
	types, got := exchange(t, synth, wyoming.Event{Type: "synthesize", Data: map[string]any{"text": "Szia!\nMinden rendben."}})
	if want := []string{"audio-start", "audio-chunk", "audio-stop"}; !reflect.DeepEqual(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
	if got[0].Data["rate"].(float64) != 24000 || len(got[1].Payload) != 4 {
		t.Fatalf("bad audio events: %+v", got[:2])
	}
	if len(synth.docs) != 1 || !strings.Contains(synth.docs[0], "Szia! Minden rendben.") {
		t.Fatalf("one request with joined lines expected, got %q", synth.docs)
	}
}

func TestStreaming(t *testing.T) {
	synth := &fakeSynth{}
	types, _ := exchange(t, synth,
		wyoming.Event{Type: "synthesize-start", Data: map[string]any{"voice": map[string]any{"name": "en-US-EmmaMultilingualNeural"}}},
		wyoming.Event{Type: "synthesize-chunk", Data: map[string]any{"text": "Felkapcsoltam a lámpát. Kint"}},
		wyoming.Event{Type: "synthesize-chunk", Data: map[string]any{"text": " 21 fok van."}},
		// Sent for compatibility while streaming; must not be spoken twice.
		wyoming.Event{Type: "synthesize", Data: map[string]any{"text": "Felkapcsoltam a lámpát. Kint 21 fok van."}},
		wyoming.Event{Type: "synthesize-stop"},
	)
	want := []string{
		"audio-start", "audio-chunk", "audio-stop",
		"audio-start", "audio-chunk", "audio-stop",
		"synthesize-stopped",
	}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
	if len(synth.docs) != 2 || !strings.Contains(synth.docs[1], ">Kint 21 fok van.<") {
		t.Fatalf("unexpected requests: %q", synth.docs)
	}
}

func TestSynthesisFailureSendsError(t *testing.T) {
	types, got := exchange(t, &fakeSynth{fail: true},
		wyoming.Event{Type: "synthesize", Data: map[string]any{"text": "Szia"}},
		wyoming.Event{Type: "describe"},
	)
	if want := []string{"audio-start", "error"}; !reflect.DeepEqual(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
	if !strings.Contains(got[1].String("text"), "boom") {
		t.Fatalf("error text: %v", got[1].Data)
	}
}

func TestInlineLanguage(t *testing.T) {
	text := `Felhívtam <lang xml:lang="sk-SK">Novák</lang> urat <b>most</b>.`
	synth := &fakeSynth{}
	exchangeWith(t, synth, []string{"en-US", "hu-HU", "sk-SK"},
		wyoming.Event{Type: "synthesize", Data: map[string]any{"text": text}})
	want := `<lang xml:lang="hu-HU">Felhívtam </lang><lang xml:lang="sk-SK">Novák</lang><lang xml:lang="hu-HU"> urat most.</lang>`
	if len(synth.docs) != 1 || !strings.Contains(synth.docs[0], want) {
		t.Fatalf("got %q", synth.docs)
	}
}

func TestInlineLanguageTheVoiceCannotSpeak(t *testing.T) {
	synth := &fakeSynth{}
	exchangeWith(t, synth, []string{"en-US", "hu-HU"},
		wyoming.Event{Type: "synthesize", Data: map[string]any{"text": `A <lang xml:lang="sk-SK">Michalovce</lang> állomás.`}})
	if len(synth.docs) != 1 || strings.Contains(synth.docs[0], "sk-SK") || !strings.Contains(synth.docs[0], ">A Michalovce állomás.<") {
		t.Fatalf("got %q", synth.docs)
	}
}

func TestRejectedLanguageFallsBack(t *testing.T) {
	synth := &fakeSynth{rejectForeign: true}
	types, _ := exchange(t, synth,
		wyoming.Event{Type: "synthesize", Data: map[string]any{"text": `A <lang xml:lang="sk-SK">Michalovce</lang> állomás.`}})
	if want := []string{"audio-start", "audio-chunk", "audio-stop"}; !reflect.DeepEqual(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
	if len(synth.docs) != 2 || strings.Contains(synth.docs[1], "sk-SK") {
		t.Fatalf("expected a retry without the switch, got %q", synth.docs)
	}
}

func TestStreamingInlineLanguage(t *testing.T) {
	synth := &fakeSynth{}
	types, _ := exchange(t, synth,
		wyoming.Event{Type: "synthesize-start"},
		wyoming.Event{Type: "synthesize-chunk", Data: map[string]any{"text": `Felhívtam <lang xml:la`}},
		wyoming.Event{Type: "synthesize-chunk", Data: map[string]any{"text": `ng="sk-SK">Ján Novák</lang> urat. `}},
		wyoming.Event{Type: "synthesize-chunk", Data: map[string]any{"text": `Kész.</lang>`}},
		wyoming.Event{Type: "synthesize-stop"},
	)
	want := []string{"audio-start", "audio-chunk", "audio-stop", "audio-start", "audio-chunk", "audio-stop", "synthesize-stopped"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
	if !strings.Contains(synth.docs[0], `<lang xml:lang="sk-SK">Ján Novák</lang>`) || strings.Contains(synth.docs[1], "sk-SK") {
		t.Fatalf("got %q", synth.docs)
	}
}

func TestStreamingSkipsMarkupOnlySentence(t *testing.T) {
	synth := &fakeSynth{}
	types, _ := exchange(t, synth,
		wyoming.Event{Type: "synthesize-start"},
		wyoming.Event{Type: "synthesize-chunk", Data: map[string]any{"text": "Kész. <b></b>"}},
		wyoming.Event{Type: "synthesize-stop"},
	)
	want := []string{"audio-start", "audio-chunk", "audio-stop", "synthesize-stopped"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
}
