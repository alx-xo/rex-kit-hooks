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

// TestKitDelegation uses default acp.kit: the version-matched
// docs/user/subagents-and-acp-harnesses.md documents inherited provider/model.
// Neither delegation call supplies harness or model overrides.
func TestKitDelegation(t *testing.T) {
	if os.Getenv("REX_KIT_INTEGRATION") != "1" {
		t.Skip("set REX_KIT_INTEGRATION=1 to run the real Kit integration test")
	}
	kit, err := exec.LookPath("kit")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	binary := filepath.Join(home, "rex-kit-hook")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	install := exec.Command(binary, "install", "--home", home)
	install.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	if output, err := install.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, output)
	}
	root := filepath.Join(home, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	const parent = "delegation-parent-unique"
	const fresh = "delegation-fresh-unique"
	const forked = "delegation-fork-unique"
	var mu sync.Mutex
	captured := map[string][]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"data":[{"id":"test-model","name":"Test model","context_length":128000}]}`)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "unexpected method", 405)
			return
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode: %v", err)
			http.Error(w, "invalid JSON", 400)
			return
		}
		// Classify user content only: parent assistant tool arguments also contain
		// both child markers and must not count as child prompts.
		kind := parent
		messages, _ := request["messages"].([]any)
		for _, value := range messages {
			message, _ := value.(map[string]any)
			if message["role"] != "user" {
				continue
			}
			content, _ := json.Marshal(message["content"])
			if strings.Contains(string(content), fresh) {
				kind = fresh
			}
			if strings.Contains(string(content), forked) {
				kind = forked
			}
		}
		mu.Lock()
		captured[kind] = append(captured[kind], request)
		first := len(captured[kind]) == 1
		mu.Unlock()
		delta := map[string]any{"role": "assistant", "content": "Verified."}
		finish := "stop"
		if kind == parent && first {
			script := `child = subagent({name: "FreshProbe", prompt: "delegation-fresh-unique"})
branch = fork({name: "ForkProbe", prompt: "delegation-fork-unique"})
return {fresh: child.output, forked: branch.output}`
			args, _ := json.Marshal(map[string]any{"script": script, "intent": "Checking real delegation"})
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_delegation", "type": "function", "function": map[string]any{"name": "compose", "arguments": string(args)}}}}
			finish = "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
			chunk, _ := json.Marshal(map[string]any{"id": "mock-delegation", "object": "chat.completion.chunk", "created": 1, "model": "test-model", "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, kit, "prompt", "--root", root, "--provider", "openrouter", "--model", "test-model", "--request-budget-seconds", "45", parent)
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "OPENROUTER_API_KEY=local-test-not-a-secret", "OPENROUTER_BASE_URL=" + server.URL + "/chat/completions", "REX_SESSION=fake-test-session"}
	output, err := cmd.CombinedOutput()
	if err != nil {
		if len(output) > 4000 {
			output = output[len(output)-4000:]
		}
		t.Fatalf("Kit: %v\n%s", err, output)
	}
	mu.Lock()
	defer mu.Unlock()
	for kind, want := range map[string]int{parent: 2, fresh: 1, forked: 1} {
		if len(captured[kind]) != want {
			t.Fatalf("%s: requests=%d, want %d; Kit: %.4000s", kind, len(captured[kind]), want, output)
		}
	}
	for i, request := range captured[parent] {
		// Parent naming remains pending throughout delegation.
		want := 1
		if got := countKitInstructions(request); got != want {
			t.Errorf("parent request %d: instruction count = %d, want %d", i+1, got, want)
		}
	}
	if countKitInstructions(captured[fresh][0]) != 0 {
		t.Error("fresh child unexpectedly received instructions")
	}
	// Fork really copies the parent prompt, unlike a fresh child. The AHP
	// docs say deliverAt=now injection is request-local, not saved transcript;
	// thus the fork copies the prompt but not these transient instructions.
	for _, kind := range []string{fresh, forked} {
		data, err := json.Marshal(captured[kind][0])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), parent) != (kind == forked) {
			t.Errorf("%s: unexpected parent prompt inheritance", kind)
		}
	}
	if countKitInstructions(captured[forked][0]) != 0 {
		t.Error("fork received request-local instructions despite their exclusion from saved history")
	}
}
