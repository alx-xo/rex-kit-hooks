package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func namingEffects(t *testing.T, session any) int {
	t.Helper()
	request, err := json.Marshal(map[string]any{"id": 1, "method": "hooks/intercept", "params": map[string]any{"protocolVersion": "draft", "event": map[string]any{"type": "model.request.before", "session": session}}})
	if err != nil {
		t.Fatal(err)
	}
	reply := response(request, "rex-target")
	return len(reply["result"].(map[string]any)["effects"].([]any))
}

func TestNamingCompletion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KIT_SESSION_ID", "wrong-environment-session")
	session := map[string]any{"id": "s-real-session"}
	for i := 0; i < 2; i++ {
		if got := namingEffects(t, session); got != 1 {
			t.Fatalf("uncompleted turn %d: %d effects", i, got)
		}
	}
	if err := run([]string{"complete", "s-real-session"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"complete", "s-real-session"}); err != nil {
		t.Fatal(err)
	}
	if got := namingEffects(t, session); got != 0 {
		t.Fatalf("completed session: %d effects", got)
	}
	if got := namingEffects(t, map[string]any{"id": "s-fresh"}); got != 1 {
		t.Fatalf("fresh session: %d effects", got)
	}
	if namingComplete("wrong-environment-session") {
		t.Fatal("used implicit environment identity")
	}
	if got := namingEffects(t, map[string]any{"id": "s-child", "agent": map[string]any{"id": "child"}}); got != 0 {
		t.Fatal("child got naming")
	}
	path, err := namingPath("s-real-session")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(filepath.Base(path), "s-real-session") || len(filepath.Base(path)) != 69 {
		t.Fatalf("unhashed path: %s", path)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("marker mode: %v %v", info, err)
	}
}

func TestInvalidNamingIDs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, id := range []string{"", " ", "../escape", "/absolute", "a/b", "a\\b", "a\n", "a'", strings.Repeat("a", 257)} {
		if _, err := namingPath(id); err == nil {
			t.Errorf("accepted path ID %q", id)
		}
		if err := run([]string{"complete", id}); err == nil {
			t.Errorf("accepted command ID %q", id)
		}
		if got := namingEffects(t, map[string]any{"id": id}); got != 0 {
			t.Errorf("invalid ID %q injected", id)
		}
	}
	for _, session := range []any{map[string]any{}, map[string]any{"id": 123}} {
		if namingEffects(t, session) != 0 {
			t.Fatal("missing/non-string identity injected")
		}
	}
	if err := run([]string{"complete"}); err == nil {
		t.Fatal("missing ID accepted")
	}
	if err := run([]string{"complete", "a", "b"}); err == nil {
		t.Fatal("extra args accepted")
	}
}

func TestNamingStorageFailure(t *testing.T) {
	for _, kind := range []string{"blocked-directory", "unreadable-marker"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			path, err := namingPath("s-test")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "blocked-directory" {
				err = os.WriteFile(filepath.Join(home, ".local"), []byte("blocked"), 0600)
			} else {
				if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				err = os.Mkdir(path, 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			if namingComplete("s-test") {
				t.Fatal("failed read treated as completion")
			}
			if namingEffects(t, map[string]any{"id": "s-test"}) != 1 {
				t.Fatal("storage failure blocked hook")
			}
			if err := completeNaming("s-test"); err == nil {
				t.Fatal("expected storage error")
			}
			if err := run([]string{"complete", "s-test"}); err != nil {
				t.Fatalf("operational failure must fail open: %v", err)
			}
		})
	}
}

func TestCompletionShellQuoting(t *testing.T) {
	executable := "/a path/with 'quotes'/$variables;commands"
	command := completionInstructions(executable, "s-test")
	if !strings.Contains(command, shellQuote(executable)+" complete 's-test'") {
		t.Fatal(command)
	}
	output, err := exec.Command("sh", "-c", "printf '%s' "+shellQuote(executable)).Output()
	if err != nil || string(output) != executable {
		t.Fatalf("shell quoting: %q %v", output, err)
	}
}

func TestNamingCompletionRecoversIncompleteMarker(t *testing.T) {
	for _, contents := range []string{"", "partial"} {
		t.Run(contents, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			path, err := namingPath("s-recovery")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			session := map[string]any{"id": "s-recovery"}
			if namingEffects(t, session) != 1 {
				t.Fatal("incomplete marker suppressed naming")
			}
			if err := completeNaming("s-recovery"); err != nil {
				t.Fatal(err)
			}
			if namingEffects(t, session) != 0 {
				t.Fatal("recovered completion still injects reminders")
			}
			if err := completeNaming("s-recovery"); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("temporary files remain: %v", entries)
			}
		})
	}
}
