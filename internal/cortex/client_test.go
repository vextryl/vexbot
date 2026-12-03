package cortex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientSendsFullTranscriptAndInstructions(t *testing.T) {
	const transcript = "00:01.00 Mira: Open the gate.\n00:02.00 GM: The gate swings open."
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string
			Messages []message
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if r.Method != http.MethodPost || r.URL.Path != "/configured-path" || r.Header.Get("Authorization") != "Bearer test-key" ||
			request.Model != "local" || len(request.Messages) != 2 ||
			request.Messages[0] != (message{"system", NarrativeInstructions}) || request.Messages[1] != (message{"user", transcript}) {
			t.Error("request did not include expected endpoint, authentication, model and messages")
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Mira opened the gate."},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	client, err := NewClient(server.URL+"/configured-path", "local", "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	recap, err := client.Summarize(context.Background(), transcript)
	if err != nil || recap != "Mira opened the gate." {
		t.Fatalf("Summarize() = %q, %v", recap, err)
	}
}

func TestClientRejectsOversizedTranscriptAndTimesOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "local", "", 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Summarize(context.Background(), strings.Repeat("x", MaxTranscriptBytes+1)); !errors.Is(err, ErrTranscriptTooLarge) {
		t.Fatalf("oversized Summarize() error = %v", err)
	}
	if _, err := client.Summarize(context.Background(), "Transcript"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow Summarize() error = %v", err)
	}
}

func TestClientRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", MaxResponseBytes+1))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "local", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Summarize(context.Background(), "Transcript"); err == nil || !strings.Contains(err.Error(), "response exceeds") {
		t.Fatalf("oversized response error = %v", err)
	}
}
