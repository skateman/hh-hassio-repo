// Package wyoming reads and writes Wyoming protocol events.
//
// An event is a JSON header line, optionally followed by a JSON data block
// (data_length bytes) and a binary payload (payload_length bytes). Older peers put
// the data inline in the header, so both forms are accepted when reading.
package wyoming

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Version is the protocol version advertised in written headers.
const Version = "1.8.0"

const maxBlock = 16 << 20

type Event struct {
	Type    string
	Data    map[string]any
	Payload []byte
}

type header struct {
	Type          string         `json:"type"`
	Data          map[string]any `json:"data"`
	DataLength    int            `json:"data_length"`
	PayloadLength int            `json:"payload_length"`
}

// Read returns the next event, or io.EOF when the peer closed the connection
// cleanly between events.
func Read(r *bufio.Reader) (*Event, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) == 0 {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("read header: %w", err)
	}

	var h header
	if err := json.Unmarshal(line, &h); err != nil {
		return nil, fmt.Errorf("decode header: %w", err)
	}
	if h.Type == "" {
		return nil, errors.New("event without type")
	}
	if h.DataLength < 0 || h.DataLength > maxBlock || h.PayloadLength < 0 || h.PayloadLength > maxBlock {
		return nil, fmt.Errorf("event %q: block length out of range", h.Type)
	}

	ev := &Event{Type: h.Type, Data: h.Data}
	if ev.Data == nil {
		ev.Data = map[string]any{}
	}
	if h.DataLength > 0 {
		block := make([]byte, h.DataLength)
		if _, err := io.ReadFull(r, block); err != nil {
			return nil, fmt.Errorf("read data: %w", err)
		}
		var extra map[string]any
		if err := json.Unmarshal(block, &extra); err != nil {
			return nil, fmt.Errorf("decode data: %w", err)
		}
		for k, v := range extra {
			ev.Data[k] = v
		}
	}
	if h.PayloadLength > 0 {
		ev.Payload = make([]byte, h.PayloadLength)
		if _, err := io.ReadFull(r, ev.Payload); err != nil {
			return nil, fmt.Errorf("read payload: %w", err)
		}
	}
	return ev, nil
}

// Write sends one event with a single write call, so concurrent writers guarded
// by the caller never interleave partial events.
func Write(w io.Writer, ev Event) error {
	h := map[string]any{"type": ev.Type, "version": Version}
	var data []byte
	if len(ev.Data) > 0 {
		var err error
		if data, err = json.Marshal(ev.Data); err != nil {
			return fmt.Errorf("encode data: %w", err)
		}
		h["data_length"] = len(data)
	}
	if len(ev.Payload) > 0 {
		h["payload_length"] = len(ev.Payload)
	}
	head, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("encode header: %w", err)
	}

	buf := make([]byte, 0, len(head)+1+len(data)+len(ev.Payload))
	buf = append(buf, head...)
	buf = append(buf, '\n')
	buf = append(buf, data...)
	buf = append(buf, ev.Payload...)
	_, err = w.Write(buf)
	return err
}

// String returns a string field from the event data, or "".
func (e *Event) String(key string) string {
	s, _ := e.Data[key].(string)
	return s
}

// VoiceName returns data.voice.name, as sent with synthesize and synthesize-start.
func (e *Event) VoiceName() string {
	voice, _ := e.Data["voice"].(map[string]any)
	name, _ := voice["name"].(string)
	return name
}
