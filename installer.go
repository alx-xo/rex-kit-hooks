package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const installerHookID = "local.rex.kit-session-name"

// Indirections allow failure/retry tests without touching real home config.
var installerRename = os.Rename
var installerRemove = os.Remove

func installerRegistration(binary string) map[string]any {
	return map[string]any{"id": installerHookID, "transport": map[string]any{"type": "stdio", "command": binary, "args": []string{"serve"}, "lifecycle": "persistent"}, "subscriptions": []any{map[string]any{"events": []string{"session.start", "model.request.before"}, "mode": "intercept", "timeoutMs": 1000, "failurePolicy": "fail-open", "content": map[string]any{"default": "omit"}}}}
}

func installerAtomicWrite(path string, content []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(content); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Chmod(f.Name(), mode); err != nil {
		return err
	}
	return installerRename(f.Name(), path)
}

func installerBackup(path, prefix string, content []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), prefix)
	if err != nil {
		return "", err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func installerInspect(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular or symlinked file: %s", path)
	}
	return info, nil
}

func update(home string, uninstall bool) (string, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	config := filepath.Join(home, ".agents", "hooks.json")
	binary := filepath.Join(home, ".local", "share", "rex-kit-hook", "rex-kit-hook")
	if err = os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		return "", err
	}
	lockPath := filepath.Join(filepath.Dir(config), ".rex-kit-hook.lock")
	fd, err := syscall.Open(lockPath, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return "", err
	}
	defer syscall.Close(fd)
	if err = syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		return "", err
	}
	defer syscall.Flock(fd, syscall.LOCK_UN)
	info, err := installerInspect(config)
	if err != nil {
		return "", err
	}
	data := map[string]any{"protocolVersion": "draft", "hooks": []any{}}
	var original []byte
	mode := os.FileMode(0600)
	if info != nil {
		mode = info.Mode().Perm()
		original, err = os.ReadFile(config)
		if err != nil {
			return "", err
		}
		if err = validateConfigJSON(original); err != nil {
			return "", err
		}
		data = nil // Decode existing configuration without supplying missing required fields.
		decoder := json.NewDecoder(bytes.NewReader(original))
		decoder.UseNumber()
		if err = decoder.Decode(&data); err != nil {
			return "", err
		}
		var extra any
		if err = decoder.Decode(&extra); err != io.EOF {
			return "", fmt.Errorf("unsupported hooks.json; left unchanged")
		}
	}
	hooks, ok := data["hooks"].([]any)
	if !ok || data["protocolVersion"] != "draft" {
		return "", fmt.Errorf("unsupported hooks.json; left unchanged")
	}
	updated := []any{}
	owned := false
	for _, value := range hooks {
		hook, ok := value.(map[string]any)
		if !ok {
			return "", fmt.Errorf("unsupported hooks.json; left unchanged")
		}
		if hook["id"] != installerHookID {
			updated = append(updated, hook)
			continue
		}
		transport, ok := hook["transport"].(map[string]any)
		if !ok || transport["type"] != "stdio" {
			return "", fmt.Errorf("hook ID has a conflicting transport; left unchanged")
		}
		args, ok := transport["args"].([]any)
		current := ok && len(args) == 1 && args[0] == "serve" && transport["command"] == binary
		if !current {
			return "", fmt.Errorf("hook ID has a conflicting command; left unchanged")
		}
		owned = true
	}
	if uninstall && !owned {
		return "Hook not registered; nothing changed.", nil
	}
	binaryInfo, err := installerInspect(binary)
	if err != nil {
		return "", err
	}
	if binaryInfo != nil && !owned {
		return "", fmt.Errorf("destination binary exists without our registration; left unchanged")
	}
	var source []byte
	if !uninstall {
		executable, e := os.Executable()
		if e != nil {
			return "", e
		}
		source, err = os.ReadFile(executable)
		if err != nil {
			return "", err
		}
		updated = append(updated, installerRegistration(binary))
	}
	data["hooks"] = updated
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "", err
	}
	encoded = append(encoded, '\n')
	backup := "(new registration file)"
	if info != nil {
		backup, err = installerBackup(config, "hooks.json.rex-backup-", original)
		if err != nil {
			return "", err
		}
	}
	if binaryInfo != nil {
		content, e := os.ReadFile(binary)
		if e != nil {
			return "", e
		}
		if _, e = installerBackup(binary, filepath.Base(binary)+".backup-", content); e != nil {
			return "", e
		}
	}
	// Keep registration ownership until removal succeeds; register before
	// installing the executable so interrupted operations remain retryable.
	if uninstall {
		if binaryInfo != nil {
			if err = installerRemove(binary); err != nil {
				return "", err
			}
		}
		if err = installerAtomicWrite(config, encoded, mode); err != nil {
			return "", err
		}
	} else {
		if err = installerAtomicWrite(config, encoded, mode); err != nil {
			return "", err
		}
		if err = os.MkdirAll(filepath.Dir(binary), 0700); err != nil {
			return "", err
		}
		if err = installerAtomicWrite(binary, source, 0755); err != nil {
			return "", err
		}
	}
	action := "Registered"
	if uninstall {
		action = "Unregistered"
	}
	return fmt.Sprintf("%s %s\nBackup: %s", action, installerHookID, backup), nil
}
