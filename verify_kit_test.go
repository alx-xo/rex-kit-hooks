package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestKitIntegration exercises global registration with real Kit and a local
// model mock. It never contacts a live model or changes the real user's home.
func TestKitIntegration(t *testing.T) {
	if os.Getenv("REX_KIT_INTEGRATION") != "1" {
		t.Skip("set REX_KIT_INTEGRATION=1 to run the real Kit integration test")
	}
	kit, err := exec.LookPath("kit")
	if err != nil {
		t.Fatalf("kit not found on PATH: %v", err)
	}
	home := t.TempDir()
	install := exec.Command("./install.sh", "--home", home)
	// Preserve the Go cache/toolchain environment for the build. The explicit
	// --home confines installation to the temporary home; Kit runs isolated below.
	if output, err := install.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, output)
	}
	installed := filepath.Join(home, ".local", "share", "rex-kit-hook", "rex-kit-hook")
	output, err := exec.Command(installed, "version").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(output), "rex-kit-hook ") || strings.TrimSpace(strings.TrimPrefix(string(output), "rex-kit-hook ")) == "" {
		t.Fatalf("installed version: %v\n%s", err, output)
	}
	root := filepath.Join(home, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"inside-rex", "outside-rex", "failed-hook"} {
		t.Run(name, func(t *testing.T) {
			if name == "failed-hook" {
				installed := filepath.Join(home, ".local", "share", "rex-kit-hook", "rex-kit-hook")
				if err := os.WriteFile(installed, []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(installed, 0755); err != nil {
					t.Fatal(err)
				}
			}

			var mu sync.Mutex
			var captured []any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"data":[{"id":"test-model","name":"Test model","context_length":128000}]}`)
					return
				}
				if r.Method != http.MethodPost {
					http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
					return
				}
				var request any
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode model request: %v", err)
					http.Error(w, "invalid JSON", http.StatusBadRequest)
					return
				}
				mu.Lock()
				captured = append(captured, request)
				first := len(captured) == 1
				mu.Unlock()

				delta := map[string]any{"role": "assistant", "content": "Verified."}
				finish := "stop"
				if first {
					// A startup-only injection must not pass: force another model
					// request after Kit executes a harmless real compose call.
					delta = map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"index": 0, "id": "call_test_context", "type": "function",
							"function": map[string]any{
								"name":      "compose",
								"arguments": `{"script":"return {checked: true}","intent":"Checking tool round-trip"}`,
							},
						}},
					}
					finish = "tool_calls"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				chunk := map[string]any{
					"id": "test-response", "object": "chat.completion.chunk",
					"created": 1, "model": "test-model",
					"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}},
				}
				writeChunk := func() {
					data, err := json.Marshal(chunk)
					if err != nil {
						t.Errorf("encode SSE chunk: %v", err)
						return
					}
					fmt.Fprintf(w, "data: %s\n\n", data)
				}
				writeChunk()
				chunk["choices"] = []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}
				writeChunk()
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, kit, "prompt", "--root", root,
				"--provider", "openrouter", "--model", "test-model",
				"--request-budget-seconds", "15", "Fix the login redirect.")
			cmd.Dir = root
			// Deliberately do not inherit credentials, Kit config overrides, or
			// a real REX_SESSION from the invoking process.
			cmd.Env = []string{
				"HOME=" + home, "PATH=" + os.Getenv("PATH"),
				"OPENROUTER_API_KEY=local-test-not-a-secret",
				"OPENROUTER_BASE_URL=" + server.URL + "/chat/completions",
			}
			if name != "outside-rex" {
				cmd.Env = append(cmd.Env, "REX_SESSION=fake-test-session")
			}
			output, err := cmd.CombinedOutput()
			if err != nil {
				if len(output) > 4000 {
					output = output[len(output)-4000:]
				}
				t.Fatalf("Kit failed: %v\n%s", err, output)
			}
			mu.Lock()
			requests := append([]any(nil), captured...)
			mu.Unlock()
			if len(requests) != 2 {
				t.Fatalf("expected a tool round-trip (2 model requests), got %d", len(requests))
			}
			for i, request := range requests {
				// Startup can contain both session.start and model.request.before
				// reminders. As in the original verifier, require presence rather
				// than exactly one occurrence.
				injected := countKitInstructions(request) > 0
				if injected != (name == "inside-rex") {
					t.Errorf("request %d: instruction injection = %v, want %v", i+1, injected, name == "inside-rex")
				}
			}
		})
	}
}

// Count the exact instruction text, not just a distinctive keyword, including
// when the provider embeds it within a larger message string.
func countKitInstructions(value any) int {
	switch value := value.(type) {
	case string:
		return strings.Count(value, instructions)
	case []any:
		count := 0
		for _, child := range value {
			count += countKitInstructions(child)
		}
		return count
	case map[string]any:
		count := 0
		for _, child := range value {
			count += countKitInstructions(child)
		}
		return count
	default:
		return 0
	}
}
