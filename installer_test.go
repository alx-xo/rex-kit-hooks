package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func installerPaths(home string) (string, string) {
	return filepath.Join(home, ".agents", "hooks.json"), filepath.Join(home, ".local", "share", "rex-kit-hook", "rex-kit-hook")
}
func installerRead(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func installerWrite(t *testing.T, path string, b []byte) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
}
func installerData(t *testing.T, path string) map[string]any {
	t.Helper()
	var d map[string]any
	if e := json.Unmarshal(installerRead(t, path), &d); e != nil {
		t.Fatal(e)
	}
	return d
}
func installerSave(t *testing.T, path string, d any) {
	t.Helper()
	b, e := json.Marshal(d)
	if e != nil {
		t.Fatal(e)
	}
	installerWrite(t, path, b)
}
func installerRun(t *testing.T, home string, uninstall bool) {
	t.Helper()
	if _, e := update(home, uninstall); e != nil {
		t.Fatal(e)
	}
}

func TestInstallerPreservesUnrelatedConfig(t *testing.T) {
	home := t.TempDir()
	config, binary := installerPaths(home)
	original := map[string]any{"protocolVersion": "draft", "extra": true, "hooks": []any{map[string]any{"id": "other"}}}
	installerSave(t, config, original)
	originalBytes := installerRead(t, config)
	installerRun(t, home, false)
	backups, err := filepath.Glob(config + ".rex-backup-*")
	if err != nil {
		t.Fatal(err)
	}
	foundOriginal := false
	for _, path := range backups {
		if bytes.Equal(installerRead(t, path), originalBytes) {
			foundOriginal = true
		}
	}
	if !foundOriginal {
		t.Fatal("first install did not back up the original configuration bytes")
	}
	installerRun(t, home, false)
	data := installerData(t, config)
	hooks := data["hooks"].([]any)
	if data["extra"] != true || len(hooks) != 2 {
		t.Fatal(data)
	}
	entry := hooks[1].(map[string]any)
	transport := entry["transport"].(map[string]any)
	if transport["command"] != binary || !reflect.DeepEqual(transport["args"], []any{"serve"}) {
		t.Fatal(transport)
	}
	subscription := entry["subscriptions"].([]any)[0].(map[string]any)
	if subscription["failurePolicy"] != "fail-open" {
		t.Fatal(entry)
	}
	if !reflect.DeepEqual(subscription["events"], []any{"model.request.before"}) {
		t.Fatalf("unexpected hook events: %v", subscription["events"])
	}
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(installerRead(t, binary), installerRead(t, executable)) {
		t.Fatal("binary not copied")
	}
	info, e := os.Stat(binary)
	if e != nil || info.Mode().Perm() != 0755 {
		t.Fatal("binary mode", e)
	}
	installerRun(t, home, true)
	if !reflect.DeepEqual(installerData(t, config), original) {
		t.Fatal("unrelated config changed")
	}
	if _, e := os.Stat(binary); !os.IsNotExist(e) {
		t.Fatal("binary remains", e)
	}
}

func TestInstallerInvalidConfigUnchanged(t *testing.T) {
	for _, contents := range []string{`{}`, `{"hooks":[]}`, `{"protocolVersion":"draft"}`, "broken json", `{"protocolVersion":"future","hooks":[]}`, `{"protocolVersion":"draft","hooks":[{"id":"local.rex.kit-session-name"}]}`} {
		home := t.TempDir()
		config, _ := installerPaths(home)
		installerWrite(t, config, []byte(contents))
		if _, e := update(home, false); e == nil {
			t.Fatal("accepted invalid config")
		}
		if string(installerRead(t, config)) != contents {
			t.Fatal("changed invalid config")
		}
	}
}

func TestInstallerConflictingTransportUnchanged(t *testing.T) {
	for _, kind := range []string{"command", "type", "null"} {
		for _, uninstall := range []bool{false, true} {
			home := t.TempDir()
			config, binary := installerPaths(home)
			installerRun(t, home, false)
			data := installerData(t, config)
			hook := data["hooks"].([]any)[0].(map[string]any)
			if kind == "null" {
				hook["transport"] = nil
			} else {
				hook["transport"].(map[string]any)[kind] = "different"
			}
			installerSave(t, config, data)
			before := installerRead(t, config)
			source := installerRead(t, binary)
			if _, e := update(home, uninstall); e == nil {
				t.Fatal("accepted conflict")
			}
			if !bytes.Equal(before, installerRead(t, config)) || !bytes.Equal(source, installerRead(t, binary)) {
				t.Fatal("conflicting files changed")
			}
		}
	}
}

func TestInstallerUnownedDestination(t *testing.T) {
	home := t.TempDir()
	config, binary := installerPaths(home)
	installerWrite(t, binary, []byte("existing hook"))
	if _, e := update(home, false); e == nil {
		t.Fatal("overwrote unowned binary")
	}
	if string(installerRead(t, binary)) != "existing hook" {
		t.Fatal("binary changed")
	}
	if _, e := os.Stat(config); !os.IsNotExist(e) {
		t.Fatal("config created", e)
	}
}

func TestInstallerLocalEditsBackedUp(t *testing.T) {
	home := t.TempDir()
	_, binary := installerPaths(home)
	installerRun(t, home, false)
	installerWrite(t, binary, []byte("local edit"))
	installerRun(t, home, false)
	backups, _ := filepath.Glob(binary + ".backup-*")
	found := false
	for _, p := range backups {
		found = found || string(installerRead(t, p)) == "local edit"
	}
	if !found {
		t.Fatal("local edits not backed up")
	}
}

func TestInstallerSymlinkRefusal(t *testing.T) {
	home := t.TempDir()
	config, _ := installerPaths(home)
	installerRun(t, home, false)
	before := installerRead(t, config)
	target := filepath.Join(home, "elsewhere.json")
	if e := os.Rename(config, target); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, config); e != nil {
		t.Fatal(e)
	}
	if _, e := update(home, false); e == nil {
		t.Fatal("accepted symlink")
	}
	if !bytes.Equal(before, installerRead(t, target)) {
		t.Fatal("target changed")
	}
}

func TestInstallerWriteFailuresRemainRetryable(t *testing.T) {
	for _, scenario := range []string{"fresh-config", "fresh-binary", "reinstall-binary", "uninstall-config"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			config, binary := installerPaths(home)
			uninstall := scenario == "uninstall-config"
			if scenario == "reinstall-binary" || uninstall {
				installerRun(t, home, false)
				installerWrite(t, binary, []byte("local change"))
			}
			target := binary
			if scenario == "fresh-config" || uninstall {
				target = config
			}
			originalRename := installerRename
			t.Cleanup(func() { installerRename = originalRename })
			installerRename = func(src, dst string) error {
				if dst == target {
					return errors.New("simulated write failure")
				}
				return originalRename(src, dst)
			}
			if _, e := update(home, uninstall); e == nil {
				t.Fatal("expected failure")
			}
			installerRename = originalRename
			if scenario == "fresh-binary" {
				if _, e := os.Stat(binary); !os.IsNotExist(e) {
					t.Fatal("binary unexpectedly exists")
				}
				if len(installerData(t, config)["hooks"].([]any)) != 1 {
					t.Fatal("ownership lost")
				}
			}
			installerRun(t, home, uninstall)
			if uninstall {
				if _, e := os.Stat(binary); !os.IsNotExist(e) {
					t.Fatal("binary remains")
				}
				installerRun(t, home, false)
			}
			if _, e := os.Stat(binary); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestInstallerDeleteFailureRemainsRetryable(t *testing.T) {
	home := t.TempDir()
	_, binary := installerPaths(home)
	installerRun(t, home, false)
	originalRemove := installerRemove
	t.Cleanup(func() { installerRemove = originalRemove })
	installerRemove = func(path string) error {
		if path == binary {
			return errors.New("simulated delete failure")
		}
		return originalRemove(path)
	}
	if _, e := update(home, true); e == nil {
		t.Fatal("expected failure")
	}
	installerRemove = originalRemove
	installerRun(t, home, true)
	installerRun(t, home, false)
	if _, e := os.Stat(binary); e != nil {
		t.Fatal(e)
	}
}

func TestInstallerDuplicateKeysUnchanged(t *testing.T) {
	for _, contents := range []string{
		`{"protocolVersion":"draft","hooks":[{"id":"keep-me"}],"hooks":[]}`,
		`{"protocolVersion":"draft","hooks":[{"id":"other","transport":{"type":"stdio","command":"keep-me","command":"replace-me"}}]}`,
		`{"protocolVersion":"draft","hooks":[],"extra":{"key":1,"\u006bey":2}}`,
	} {
		for _, uninstall := range []bool{false, true} {
			home := t.TempDir()
			config, binary := installerPaths(home)
			installerWrite(t, config, []byte(contents))
			if _, err := update(home, uninstall); err == nil {
				t.Fatal("accepted duplicate keys")
			}
			if string(installerRead(t, config)) != contents {
				t.Fatal("changed ambiguous config")
			}
			if _, err := os.Stat(binary); !os.IsNotExist(err) {
				t.Fatal("created binary for rejected config")
			}
			backups, _ := filepath.Glob(config + ".rex-backup-*")
			if len(backups) != 0 {
				t.Fatal("backup created before validation")
			}
		}
	}
}

func TestInstallerPreservesDistinctObjectsWithSameKeys(t *testing.T) {
	home := t.TempDir()
	config, _ := installerPaths(home)
	contents := `{"protocolVersion":"draft","hooks":[{"id":"one","extra":{"key":1}},{"id":"two","extra":{"key":2}}],"extra":{"key":3}}`
	installerWrite(t, config, []byte(contents))
	before := installerData(t, config)
	installerRun(t, home, false)
	installerRun(t, home, true)
	if !reflect.DeepEqual(installerData(t, config), before) {
		t.Fatal("unrelated config changed")
	}
}
