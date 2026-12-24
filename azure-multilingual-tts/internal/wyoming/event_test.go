package wyoming

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := Event{Type: "audio-chunk", Data: map[string]any{"rate": 24000}, Payload: []byte{1, 2, 3, 4}}
	if err := Write(&buf, in); err != nil {
		t.Fatal(err)
	}
	if err := Write(&buf, Event{Type: "audio-stop"}); err != nil {
		t.Fatal(err)
	}

	r := bufio.NewReader(&buf)
	got, err := Read(r)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != in.Type || got.Data["rate"].(float64) != 24000 || !bytes.Equal(got.Payload, in.Payload) {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	stop, err := Read(r)
	if err != nil || stop.Type != "audio-stop" || len(stop.Data) != 0 {
		t.Fatalf("second event: %+v, %v", stop, err)
	}
}

func TestReadMergesInlineAndBlockData(t *testing.T) {
	block := `{"text":"Szia"}`
	raw := `{"type":"synthesize","data":{"voice":{"name":"v"}},"data_length":` +
		strconv.Itoa(len(block)) + "}\n" + block
	ev, err := Read(bufio.NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if ev.String("text") != "Szia" || ev.VoiceName() != "v" {
		t.Fatalf("data not merged: %+v", ev.Data)
	}
}
