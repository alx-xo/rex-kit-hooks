package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// Environment smoke check, not isolated proof of this hook: existing Kit
// configuration, hooks, and instructions can influence the result. It checks
// for a formatted rename during the first turn, not task relevance or ordering.
// Opt-in: uses configured credentials, model quota, and a disposable Rex session.
func TestKitLiveFirstTurnSmoke(t *testing.T) {
	if os.Getenv("REX_KIT_LIVE") != "1" {
		t.Skip("set REX_KIT_LIVE=1 to use a real model and disposable Rex sessions")
	}
	kit, err := exec.LookPath("kit")
	if err != nil {
		t.Fatal(err)
	}
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "hook")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}

	for _, target := range []string{"legacy-session", "block-only"} {
		t.Run(target, func(t *testing.T) {
			liveNamingSmoke(t, kit, rex, binary, target)
		})
	}
}

func liveNamingSmoke(t *testing.T, kit, rex, binary, target string) {
	t.Helper()

	root := t.TempDir()
	config := filepath.Join(root, ".agents", "hooks.json")
	data, err := json.Marshal(map[string]any{"protocolVersion": "draft", "hooks": []any{installerRegistration(binary)}})
	if err != nil {
		t.Fatal(err)
	}
	installerWrite(t, config, data)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	const initial = "rex-hook-live-probe"
	output, err := exec.CommandContext(ctx, rex, "new", "--json", "--cwd", root, initial, "--", "/bin/sleep", "300").Output()
	if err != nil {
		t.Fatalf("create disposable Rex session: %v", err)
	}
	var created struct {
		ID      string `json:"session_id"`
		Windows []struct {
			Blocks []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(output, &created); err != nil || created.ID == "" {
		t.Fatalf("invalid Rex session response: %s", output)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if output, err := exec.CommandContext(cleanupCtx, rex, "session", "kill", created.ID).CombinedOutput(); err != nil {
			t.Errorf("cleanup Rex session %s: %v\n%s", created.ID, err, output)
		}
	})
	cmd := exec.CommandContext(ctx, kit, "prompt", "--root", root, "--request-budget-seconds", "90", "Explain unit tests in two sentences.")
	cmd.Dir = root
	// Override only Rex targeting; retain the user's configured provider/auth.
	cmd.Env = withoutRexTarget(os.Environ())
	if target == "block-only" {
		if len(created.Windows) == 0 || len(created.Windows[0].Blocks) == 0 {
			t.Fatal("Rex new did not return an initial block")
		}
		cmd.Env = append(cmd.Env, "REX_BLOCK="+created.Windows[0].Blocks[0])
	} else {
		cmd.Env = append(cmd.Env, "REX_SESSION="+created.ID)
	}
	promptOutput, err := cmd.CombinedOutput()
	if output := promptOutput; err != nil {
		if len(output) > 2000 {
			output = output[len(output)-2000:]
		}
		t.Fatalf("Kit prompt: %v\n%s", err, output)
	}
	output, err = exec.CommandContext(ctx, rex, "session", "inspect", created.ID, "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var inspected struct {
		Label string `json:"label"`
	}
	if err := json.Unmarshal(output, &inspected); err != nil {
		t.Fatal(err)
	}
	if inspected.Label == initial {
		t.Fatal("first turn completed without naming the session")
	}
	if !regexp.MustCompile(`^[a-z]+(?:-[a-z]+){1,3}$`).MatchString(inspected.Label) {
		t.Fatalf("unexpected naming format: %q", inspected.Label)
	}
	var completed string
	for _, id := range regexp.MustCompile(`\bs-[A-Za-z0-9_-]+`).FindAllString(string(promptOutput), -1) {
		if namingComplete(id) {
			completed = id
			break
		}
	}
	if completed == "" {
		t.Fatalf("renamed to %q but no completed Kit session found in output: %.2000s", inspected.Label, promptOutput)
	}
	// This marker belongs only to the disposable Kit conversation above.
	t.Cleanup(func() {
		path, err := namingPath(completed)
		if err == nil {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
	})
	t.Logf("observed first-turn label %q and completion marker for %s; relevance not evaluated", inspected.Label, completed)
}

func withoutRexTarget(env []string) []string {
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		key := entry
		for i, c := range entry {
			if c == '=' {
				key = entry[:i]
				break
			}
		}
		if key != "REX_SESSION" && key != "REX_BLOCK" {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}
