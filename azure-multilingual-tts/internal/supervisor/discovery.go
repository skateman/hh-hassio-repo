// Package supervisor announces the service to Home Assistant.
package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const discoveryURL = "http://supervisor/discovery"

// Announce registers a Wyoming service at uri, so Home Assistant offers to add
// it without the user typing a host and port.
func Announce(ctx context.Context, token, uri string) error {
	body, err := json.Marshal(map[string]any{
		"service": "wyoming",
		"config":  map[string]string{"uri": uri},
	})
	if err != nil {
		return err
	}

	var last error
	for attempt := range 5 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
		}
		if last = post(ctx, token, body); last == nil {
			return nil
		}
	}
	return last
}

func post(ctx context.Context, token string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, discoveryURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("discovery: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
	}
	return nil
}
