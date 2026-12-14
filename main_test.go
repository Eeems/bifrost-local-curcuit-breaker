package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

func TestNextBackoffGrowsAndCaps(t *testing.T) {
	base := 10 * time.Second
	max := 80 * time.Second
	if got := nextBackoff(base, max, 1); got != 10*time.Second {
		t.Fatalf("expected 10s, got %s", got)
	}
	if got := nextBackoff(base, max, 2); got != 20*time.Second {
		t.Fatalf("expected 20s, got %s", got)
	}
	if got := nextBackoff(base, max, 10); got != 80*time.Second {
		t.Fatalf("expected cap 80s, got %s", got)
	}
	if got := nextBackoff(base, max, 100); got != 80*time.Second {
		t.Fatalf("expected cap 80s, got %s", got)
	}
}

func TestProviderKeyFromRequest(t *testing.T) {
	req := &schemas.BifrostRequest{
		ChatRequest: &schemas.BifrostChatRequest{Provider: "openai", Model: "openai/gpt-4o"},
	}
	if got := providerKeyFromRequest(req); got != "openai/openai/gpt-4o" {
		t.Fatalf("expected model key, got %q", got)
	}
	if got := providerKeyFromRequest(nil); got != "" {
		t.Fatalf("expected empty key, got %q", got)
	}
}

func TestInitValidation(t *testing.T) {
	mustJSON := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if err := Init(mustJSON(`{}`)); err == nil {
		t.Fatal("expected error for missing ttl")
	}
	if err := Init(mustJSON(`{"ttl":"bad","max_ttl":2}`)); err == nil {
		t.Fatal("expected error for invalid ttl")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":0}`)); err == nil {
		t.Fatal("expected error for invalid max_ttl")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":"bad"}`)); err == nil {
		t.Fatal("expected error for invalid providers")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"foo":1}`)); err == nil {
		t.Fatal("expected error for unexpected key")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"","timeout":1,"per_model":true,"enabled":true,"poll":1}}}`)); err == nil {
		t.Fatal("expected error for empty url")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"http://x","timeout":0,"per_model":true,"enabled":true,"poll":1}}}`)); err == nil {
		t.Fatal("expected error for bad timeout")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"http://x","timeout":1,"per_model":"bad","enabled":true,"poll":1}}}`)); err == nil {
		t.Fatal("expected error for bad per_model")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"http://x","timeout":1,"per_model":true,"enabled":"bad","poll":1}}}`)); err == nil {
		t.Fatal("expected error for bad enabled")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"http://x","timeout":1,"per_model":true,"enabled":true,"poll":0}}}`)); err == nil {
		t.Fatal("expected error for bad poll")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"http://x","timeout":1,"per_model":true,"enabled":true,"poll":1,"extra":1}}}`)); err == nil {
		t.Fatal("expected error for unexpected provider key")
	}
	if err := Init(mustJSON(`{"ttl":1,"max_ttl":2,"providers":{"p":{"url":"http://x","timeout":1,"per_model":true,"enabled":true,"poll":1}}}`)); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
	if len(providerConfigs) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(providerConfigs))
	}
	pc := providerConfigs["p"]
	if pc.URL != "http://x" || pc.Timeout != time.Second || !pc.PerModel || !pc.Enabled || pc.Poll != time.Second {
		t.Fatalf("unexpected provider config: %+v", pc)
	}
}

func TestDurationFromConfig(t *testing.T) {
	if got := durationFromConfig(map[string]any{"x": 5}, "x"); got != 5*time.Second {
		t.Fatalf("expected 5s, got %s", got)
	}
	if got := durationFromConfig(map[string]any{"x": float64(5)}, "x"); got != 5*time.Second {
		t.Fatalf("expected 5s, got %s", got)
	}
	if got := durationFromConfig(map[string]any{"x": "bad"}, "x"); got != 0 {
		t.Fatalf("expected 0, got %s", got)
	}
	if got := durationFromConfig(map[string]any{}, "x"); got != 0 {
		t.Fatalf("expected 0, got %s", got)
	}
}

func TestIsLivenessFailure(t *testing.T) {
	status := 503
	err := &schemas.BifrostError{
		StatusCode: &status,
		Error: &schemas.ErrorField{
			Code: strPtr("provider_error"),
		},
	}
	if !isLivenessFailure(err) {
		t.Fatal("expected 503 to be a liveness failure")
	}

	clientStatus := 400
	clientErr := &schemas.BifrostError{
		StatusCode: &clientStatus,
		Error: &schemas.ErrorField{
			Code: strPtr("bad_request"),
		},
	}
	if isLivenessFailure(clientErr) {
		t.Fatal("did not expect 400 to be a liveness failure")
	}
}

func TestPostLLMMarksProvider(t *testing.T) {
	clearState()
	status := 500
	bifrostErr := &schemas.BifrostError{
		StatusCode:  &status,
		ExtraFields: schemas.BifrostErrorExtraFields{Provider: "openai/gpt-4o"},
		Error: &schemas.ErrorField{
			Code: strPtr("provider_error"),
		},
	}
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	ctx.SetValue(providerContextKey, "openai/gpt-4o")

	PostLLMHook(ctx, nil, bifrostErr)
	if _, ok := state.Load("openai/gpt-4o"); !ok {
		t.Fatal("expected provider to be marked")
	}
	clearState()
}

func TestProviderHealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	providerConfigs = map[string]providerHealthConfig{"p": {URL: srv.URL, Timeout: time.Second}}
	if err := providerHealthy("p"); err != nil {
		t.Fatal("expected healthy")
	}
	providerConfigs["p"] = providerHealthConfig{URL: srv.URL, Enabled: false}
	if err := providerHealthy("p"); err != nil {
		t.Fatal("ignored should be healthy")
	}
	providerConfigs = map[string]providerHealthConfig{"p": {URL: "http://127.0.0.1:9", Timeout: time.Second, Enabled: true}}
	if err := providerHealthy("p"); err == nil {
		t.Fatal("expected unreachable to return an error")
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()
	providerConfigs = map[string]providerHealthConfig{"p": {URL: slow.URL, Timeout: 100 * time.Millisecond, Enabled: true}}
	if err := providerHealthy("p"); err == nil {
		t.Fatal("expected timeout to mark unhealthy")
	}
	providerConfigs = map[string]providerHealthConfig{"p": {URL: slow.URL, Timeout: 200 * time.Millisecond, Enabled: true}}
	if err := providerHealthy("p"); err != nil {
		t.Fatal("expected larger timeout to succeed")
	}
	providerConfigs = nil
}

func TestMarkProviderFailed(t *testing.T) {
	clearState()
	markProviderFailed("p")
	if _, ok := state.Load("p"); !ok {
		t.Fatal("expected state")
	}
	markProviderFailed("p")
	raw, _ := state.Load("p")
	if raw.(*providerState).failures != 2 {
		t.Fatalf("expected 2 failures, got %d", raw.(*providerState).failures)
	}
	clearState()
}

func TestPreLLMHookShortCircuits(t *testing.T) {
	clearState()
	state.Store("openai/openai/gpt-4o", &providerState{until: time.Now().Add(time.Minute), failures: 1})
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostRequest{ChatRequest: &schemas.BifrostChatRequest{Provider: "openai", Model: "openai/gpt-4o"}}
	_, sc, err := PreLLMHook(ctx, req)
	if err != nil || sc == nil {
		t.Fatalf("expected short circuit, got err=%v sc=%v", err, sc)
	}
	clearState()
}
func clearState() {
	state.Range(func(k, _ any) bool {
		state.Delete(k)
		return true
	})
}
