package trace_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tahakcbg/redelivery/internal/trace"
)

type fixture struct {
	Name   string  `json:"name"`
	Text   *string `json:"text"`
	Path   []any   `json:"path"`
	Value  any     `json:"value"`
	Error  string  `json:"error"`
	GoOnly bool    `json:"go_only"`
}

func read(t testing.TB, name string) []byte {
	t.Helper()
	content, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func replace(t *testing.T, node any, path []any, value any) {
	t.Helper()
	last := len(path) - 1
	for i, step := range path {
		switch container := node.(type) {
		case map[string]any:
			key := step.(string)
			if i == last {
				container[key] = value
			}
			node = container[key]
		case []any:
			index := int(step.(float64))
			if i == last {
				container[index] = value
			}
			node = container[index]
		default:
			t.Fatalf("path %v does not exist", path)
		}
	}
}

func TestDecodeAcceptsRecordedTrace(t *testing.T) {
	original := read(t, "valid.json")
	document, err := trace.Decode(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := trace.Encode(&encoded, document); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded.Bytes(), original) {
		t.Error("encoding a decoded trace changed it")
	}
}

func TestDecodeRejectsSharedInvalidCases(t *testing.T) {
	var fixtures []fixture
	if err := json.Unmarshal(read(t, "invalid.json"), &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			var encoded []byte
			if fixture.Text != nil {
				encoded = []byte(*fixture.Text)
			} else {
				var document any
				if err := json.Unmarshal(read(t, "valid.json"), &document); err != nil {
					t.Fatal(err)
				}
				replace(t, document, fixture.Path, fixture.Value)
				var err error
				if encoded, err = json.Marshal(document); err != nil {
					t.Fatal(err)
				}
			}
			_, err := trace.Decode(bytes.NewReader(encoded))
			if err == nil || !strings.Contains(err.Error(), fixture.Error) {
				t.Errorf("error = %v, want %q", err, fixture.Error)
			}
		})
	}
}

func TestDecodeRejectsOversizedInput(t *testing.T) {
	_, err := trace.Decode(bytes.NewReader(make([]byte, trace.MaxBytes+1)))
	if !errors.Is(err, trace.ErrTooLarge) {
		t.Errorf("error = %v, want ErrTooLarge", err)
	}
}

func TestEncodeRefusesTracesItCannotReadBack(t *testing.T) {
	document, err := trace.Decode(bytes.NewReader(read(t, "valid.json")))
	if err != nil {
		t.Fatal(err)
	}
	document.Runs[0].Summary.Entries++
	var encoded bytes.Buffer
	if err := trace.Encode(&encoded, document); err == nil || encoded.Len() != 0 {
		t.Errorf("wrote %d bytes with error %v, want none and an error", encoded.Len(), err)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(read(f, "valid.json"))
	f.Add([]byte(`{"format":"redelivery-trace","version":1,"runs":[]}`))
	f.Add([]byte(`{"format":"redelivery-trace","version":2}`))
	f.Fuzz(func(t *testing.T, encoded []byte) {
		document, err := trace.Decode(bytes.NewReader(encoded))
		if err != nil {
			return
		}
		var again bytes.Buffer
		if err := trace.Encode(&again, document); err != nil {
			t.Fatal(err)
		}
		if _, err := trace.Decode(&again); err != nil {
			t.Fatalf("accepted trace is rejected after encoding: %v", err)
		}
	})
}
