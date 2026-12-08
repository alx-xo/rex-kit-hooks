package main

import (
	"context"
	"crypto/sha256"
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

	for _, tc := range []struct {
		name           string
		completeNaming bool
	}{
		{name: "inside-rex", completeNaming: true},
		{name: "block-only", completeNaming: true},
		{name: "both-targets", completeNaming: true},
		{name: "greeting"},
		{name: "outside-rex"},
		{name: "failed-hook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.name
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
				step := (len(captured) - 1) % 3
				complete := len(captured) == 2 && tc.completeNaming
				mu.Unlock()

				delta := map[string]any{"role": "assistant", "content": "Verified."}
				finish := "stop"
				if step < 2 {
					// Inspect-like shell round-trip before completion reproduces the
					// real naming flow: pending instructions must survive it.
					script := `return shell({command: "printf '{\"label\":\"fix-login-redirect\"}\\n'"})`
					if complete {
						command := findCompletionCommand(request)
						if command == "" {
							t.Error("missing explicit completion command in second real Kit model.request.before injection")
						}
						shellArgs, _ := json.Marshal(map[string]any{"command": command})
						script = "return shell(" + string(shellArgs) + ")"
					}
					arguments, _ := json.Marshal(map[string]any{"script": script, "intent": "Checking tool round-trip"})
					delta = map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"index": 0, "id": "call_test_context", "type": "function",
							"function": map[string]any{
								"name":      "compose",
								"arguments": string(arguments),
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

			initialPrompt := "Fix the login redirect."
			if name == "greeting" {
				initialPrompt = "Hello!"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, kit, "prompt", "--root", root,
				"--provider", "openrouter", "--model", "test-model",
				"--request-budget-seconds", "15", initialPrompt)
			cmd.Dir = root
			// Deliberately do not inherit credentials, Kit config overrides, or
			// real Rex targeting from the invoking process.
			cmd.Env = []string{
				"HOME=" + home, "PATH=" + os.Getenv("PATH"),
				"OPENROUTER_API_KEY=local-test-not-a-secret",
				"OPENROUTER_BASE_URL=" + server.URL + "/chat/completions",
			}
			if name != "outside-rex" && name != "block-only" {
				cmd.Env = append(cmd.Env, "REX_SESSION=fake-test-session")
			}
			if name == "block-only" || name == "both-targets" {
				cmd.Env = append(cmd.Env, "REX_BLOCK=fake-test-block")
			}
			// Find the newly persisted session without depending on CLI display text.
			sessionPattern := filepath.Join(home, ".kit", "sessions", "*", "*.jsonl")
			before, err := filepath.Glob(sessionPattern)
			if err != nil {
				t.Fatal(err)
			}
			existing := make(map[string]bool)
			for _, path := range before {
				existing[path] = true
			}
			output, err := cmd.CombinedOutput()
			if err != nil {
				if len(output) > 4000 {
					output = output[len(output)-4000:]
				}
				t.Fatalf("Kit failed: %v\n%s", err, output)
			}
			after, err := filepath.Glob(sessionPattern)
			if err != nil {
				t.Fatal(err)
			}
			var sessions []string
			for _, path := range after {
				if !existing[path] {
					sessions = append(sessions, strings.TrimSuffix(filepath.Base(path), ".jsonl"))
				}
			}
			if len(sessions) != 1 {
				t.Fatalf("expected one new persisted session, got %v", sessions)
			}
			if tc.completeNaming {
				marker := filepath.Join(home, ".local", "state", "rex-kit-hook", fmt.Sprintf("%x.done", sha256.Sum256([]byte(sessions[0]))))
				if data, err := os.ReadFile(marker); err != nil || string(data) != "complete\n" {
					t.Fatalf("completion CLI did not persist native Kit session %s: %v", sessions[0], err)
				}
			}
			resume := exec.CommandContext(ctx, kit, "prompt", "--root", root,
				"--provider", "openrouter", "--model", "test-model",
				"--request-budget-seconds", "15", "--resume", sessions[0], "Now verify the redirect.")
			resume.Dir, resume.Env = cmd.Dir, cmd.Env
			if output, err := resume.CombinedOutput(); err != nil {
				t.Fatalf("Kit resume failed: %v\n%.4000s", err, output)
			}
			mu.Lock()
			requests := append([]any(nil), captured...)
			mu.Unlock()
			if len(requests) != 6 {
				t.Fatalf("expected two turns with two tool round-trips each (6 model requests), got %d", len(requests))
			}
			for i, request := range requests {
				want := 0
				if (i < 2 && tc.completeNaming) || name == "greeting" {
					want = 1
				}
				if got := countKitInstructions(request); got != want {
					t.Errorf("request %d: instruction count = %d, want %d", i+1, got, want)
				}
			}
			resumed, err := json.Marshal(requests[3])
			if err != nil {
				t.Fatal(err)
			}
			for _, prompt := range []string{initialPrompt, "Now verify the redirect."} {
				if !strings.Contains(string(resumed), prompt) {
					t.Errorf("resumed session missing prompt %q", prompt)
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

// Locate the distinct completion part even when Kit flattens developer context.
func findCompletionCommand(value any) string {
	switch v := value.(type) {
	case string:
		_, tail, ok := strings.Cut(v, "by running exactly:\n")
		if ok {
			command, _, _ := strings.Cut(tail, "\n")
			return command
		}
	case []any:
		for _, child := range v {
			if command := findCompletionCommand(child); command != "" {
				return command
			}
		}
	case map[string]any:
		for _, child := range v {
			if command := findCompletionCommand(child); command != "" {
				return command
			}
		}
	}
	return ""
}
