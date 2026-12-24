package azure

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestClient(handler http.HandlerFunc) (*Client, *httptest.Server) {
	srv := httptest.NewServer(handler)
	c := New("key", "test")
	c.Base = srv.URL
	c.MaxDelay = 0
	return c, srv
}

func TestSynthesizeStreamsWholeSamples(t *testing.T) {
	audio := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Microsoft-OutputFormat") != OutputFormat || r.Header.Get("Ocp-Apim-Subscription-Key") != "key" {
			t.Errorf("unexpected headers: %v", r.Header)
		}
		// Odd-sized writes force a sample to straddle two reads.
		for _, part := range [][]byte{audio[:3], audio[3:]} {
			w.Write(part)
			w.(http.Flusher).Flush()
		}
	})
	defer srv.Close()

	var got []byte
	err := c.Synthesize(context.Background(), "<speak/>", func(pcm []byte) error {
		if len(pcm)%SampleWidth != 0 {
			t.Errorf("chunk of %d bytes splits a sample", len(pcm))
		}
		got = append(got, pcm...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, audio) {
		t.Fatalf("got %v, want %v", got, audio)
	}
}

func TestSynthesizeRetriesServerErrorsOnly(t *testing.T) {
	for _, tc := range []struct {
		status    int
		wantCalls int32
	}{
		{http.StatusServiceUnavailable, 2},
		{http.StatusBadRequest, 1},
	} {
		var calls atomic.Int32
		c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				http.Error(w, "nope", tc.status)
				return
			}
			w.Write([]byte{0, 0})
		})

		err := c.Synthesize(context.Background(), "<speak/>", func([]byte) error { return nil })
		srv.Close()

		if calls.Load() != tc.wantCalls {
			t.Errorf("HTTP %d: %d calls, want %d", tc.status, calls.Load(), tc.wantCalls)
		}
		var herr *HTTPError
		if tc.status == http.StatusBadRequest && !errors.As(err, &herr) {
			t.Errorf("HTTP 400: want HTTPError, got %v", err)
		}
		if tc.status != http.StatusBadRequest && err != nil {
			t.Errorf("HTTP %d: retry should succeed, got %v", tc.status, err)
		}
	}
}

func TestSynthesizeRejectsEmptyAudio(t *testing.T) {
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {})
	defer srv.Close()
	if err := c.Synthesize(context.Background(), "<speak/>", func([]byte) error { return nil }); err == nil {
		t.Fatal("empty response should be an error")
	}
}

func TestVoices(t *testing.T) {
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
			{"ShortName":"hu-HU-NoemiNeural","DisplayName":"Noemi","Gender":"Female","Status":"GA","Locale":"hu-HU"},
			{"ShortName":"en-US-EmmaMultilingualNeural","DisplayName":"Emma Multilingual","Gender":"Female","Status":"GA","Locale":"en-US","SecondaryLocaleList":["hu-HU","sk-SK"]}
		]`))
	})
	defer srv.Close()

	got, err := c.Voices(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	if v := got[1]; v.Name != "en-US-EmmaMultilingualNeural" || v.DisplayName != "Emma Multilingual" ||
		strings.Join(v.Locales, ",") != "en-US,hu-HU,sk-SK" {
		t.Fatalf("got %+v", v)
	}
	if strings.Join(got[0].Locales, ",") != "hu-HU" {
		t.Fatalf("got %+v", got[0])
	}
}
