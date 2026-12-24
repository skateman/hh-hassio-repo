// Package azure streams speech from the Azure Speech REST API.
package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Raw PCM needs no container parsing, so audio is forwarded as it arrives.
const (
	OutputFormat = "raw-24khz-16bit-mono-pcm"
	SampleRate   = 24000
	SampleWidth  = 2
	Channels     = 1
)

const readSize = 4096

type HTTPError struct {
	Status int
	Body   string
	// RetryAfter is the server's requested delay, if it sent one.
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("azure speech: HTTP %d: %s", e.Status, e.Body)
}

func (e *HTTPError) retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

type Client struct {
	Key  string
	Base string
	HTTP *http.Client
	// Attempts covers failures before any audio arrived; a stream that breaks
	// midway is not retried, because that would repeat speech.
	Attempts int
	MaxDelay time.Duration
}

func New(key, region string) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 15 * time.Second
	transport.MaxIdleConnsPerHost = 4
	transport.IdleConnTimeout = 5 * time.Minute
	return &Client{
		Key:      key,
		Base:     fmt.Sprintf("https://%s.tts.speech.microsoft.com", region),
		HTTP:     &http.Client{Transport: transport},
		Attempts: 3,
		MaxDelay: 2 * time.Second,
	}
}

// Synthesize posts ssml and passes PCM to emit as it streams in. Every slice
// passed to emit holds whole 16-bit samples and is not reused afterwards.
func (c *Client) Synthesize(ctx context.Context, ssml string, emit func([]byte) error) error {
	attempts := max(c.Attempts, 1)
	var last error
	for attempt := range attempts {
		if attempt > 0 {
			if err := sleep(ctx, c.backoff(attempt, last)); err != nil {
				return err
			}
		}
		resp, err := c.post(ctx, ssml)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			last = err
			continue
		}
		if resp.StatusCode >= 400 {
			herr := readHTTPError(resp)
			if !herr.retryable() {
				// 400 means bad SSML and 401 a bad key; retrying cannot help.
				return herr
			}
			last = herr
			continue
		}
		err = stream(resp.Body, emit)
		resp.Body.Close()
		return err
	}
	return fmt.Errorf("azure speech failed after %d attempt(s): %w", attempts, last)
}

// Voice describes one voice the region offers.
type Voice struct {
	Name        string // e.g. "en-US-EmmaMultilingualNeural"
	DisplayName string // e.g. "Emma Multilingual"
	Gender      string
	Status      string // "GA" or "Preview"
	// Locales the voice speaks: its own first, then any secondary ones of a
	// multilingual voice.
	Locales []string
}

// Voices lists the voices of the region. Calling it at startup also validates
// the key and warms the connection used by the first reply.
func (c *Client) Voices(ctx context.Context) ([]Voice, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/cognitiveservices/voices/list", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Ocp-Apim-Subscription-Key", c.Key)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, readHTTPError(resp)
	}
	defer resp.Body.Close()
	var list []struct {
		ShortName           string   `json:"ShortName"`
		DisplayName         string   `json:"DisplayName"`
		Gender              string   `json:"Gender"`
		Status              string   `json:"Status"`
		Locale              string   `json:"Locale"`
		SecondaryLocaleList []string `json:"SecondaryLocaleList"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("decode voice list: %w", err)
	}
	voices := make([]Voice, 0, len(list))
	for _, v := range list {
		voices = append(voices, Voice{
			Name:        v.ShortName,
			DisplayName: v.DisplayName,
			Gender:      v.Gender,
			Status:      v.Status,
			Locales:     append([]string{v.Locale}, v.SecondaryLocaleList...),
		})
	}
	return voices, nil
}

func (c *Client) post(ctx context.Context, ssml string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/cognitiveservices/v1", bytes.NewBufferString(ssml))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Ocp-Apim-Subscription-Key", c.Key)
	req.Header.Set("Content-Type", "application/ssml+xml")
	req.Header.Set("X-Microsoft-OutputFormat", OutputFormat)
	req.Header.Set("User-Agent", "azure-multilingual-tts")
	return c.HTTP.Do(req)
}

func (c *Client) backoff(attempt int, last error) time.Duration {
	delay := time.Duration(250<<(attempt-1)) * time.Millisecond
	var herr *HTTPError
	if errors.As(last, &herr) && herr.RetryAfter > 0 {
		delay = herr.RetryAfter
	}
	if c.MaxDelay > 0 {
		delay = min(delay, c.MaxDelay)
	}
	return delay
}

func readHTTPError(resp *http.Response) *HTTPError {
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
	herr := &HTTPError{Status: resp.StatusCode, Body: string(bytes.TrimSpace(body))}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		herr.RetryAfter = time.Duration(s) * time.Second
	}
	return herr
}

func stream(body io.Reader, emit func([]byte) error) error {
	buf := make([]byte, readSize)
	var carry []byte
	total := 0
	for {
		n, err := body.Read(buf)
		if n > 0 {
			data := append(carry, buf[:n]...)
			whole := len(data) &^ (SampleWidth - 1)
			if whole > 0 {
				chunk := make([]byte, whole)
				copy(chunk, data[:whole])
				if emitErr := emit(chunk); emitErr != nil {
					return emitErr
				}
				total += whole
			}
			carry = append([]byte(nil), data[whole:]...)
		}
		if errors.Is(err, io.EOF) {
			if total == 0 {
				return errors.New("azure speech returned no audio")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("audio stream interrupted: %w", err)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
