package ragent_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PivotLLM/ragent"
	"github.com/PivotLLM/ragent/pkg/ragentd"
)

func TestPublicClientFacade(t *testing.T) {
	address := serveResponses(t, []ragentd.Response{
		{Type: "response", Session: "abc123", Target: "eric@127.0.0.1", Text: "Ottawa\n"},
		{Type: "response", Session: "abc123", Target: "eric@127.0.0.1", Text: "About 1 million\n"},
		{Type: "sessions", Sessions: []ragent.Session{{ID: "abc123", Target: "eric@127.0.0.1"}}},
		{Type: "closed", Session: "abc123", Target: "eric@127.0.0.1"},
	})

	client, err := ragent.NewClient(ragent.WithAddress(address))
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

	start, err := client.Start(context.Background(), "eric@127.0.0.1", "tool", "capital?")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if start.Session != "abc123" || start.Text != "Ottawa\n" {
		t.Fatalf("Start response = %#v", start)
	}

	resume, err := client.Resume(context.Background(), start.Session, "population?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if resume.Session != "abc123" || resume.Text != "About 1 million\n" {
		t.Fatalf("Resume response = %#v", resume)
	}

	sessions, err := client.List(context.Background())
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "abc123" {
		t.Fatalf("sessions = %#v", sessions)
	}

	closed, err := client.Close(context.Background(), start.Session)
	if err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	if closed.Type != "closed" || closed.Session != "abc123" {
		t.Fatalf("Close response = %#v", closed)
	}
}

func TestPublicClientAllowsSelfSignedTLSWhenConfigured(t *testing.T) {
	address := serveTLSResponses(t, []ragentd.Response{
		{Type: "response", Session: "abc123", Target: "eric@127.0.0.1", Text: "Ottawa\n"},
	})
	client, err := ragent.NewClient(
		ragent.WithAddress(address),
		ragent.WithInsecureSkipVerify(true),
	)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}
	resp, err := client.Start(context.Background(), "eric@127.0.0.1", "tool", "capital?")
	if err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if resp.Session != "abc123" {
		t.Fatalf("response = %#v", resp)
	}
}

func serveResponses(t *testing.T, responses []ragentd.Response) string {
	t.Helper()
	server := httptest.NewServer(responseHandler(t, responses))
	t.Cleanup(server.Close)
	return server.URL
}

func serveTLSResponses(t *testing.T, responses []ragentd.Response) string {
	t.Helper()
	server := httptest.NewTLSServer(responseHandler(t, responses))
	t.Cleanup(server.Close)
	return server.URL
}

func responseHandler(t *testing.T, responses []ragentd.Response) http.Handler {
	t.Helper()
	index := 0
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/request" {
			t.Errorf("path = %q, want /v1/request", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req ragentd.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if index >= len(responses) {
			t.Errorf("unexpected request %#v", req)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		response := responses[index]
		index++
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})
}
