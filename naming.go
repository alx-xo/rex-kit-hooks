package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Kit's native session IDs use ASCII letters, digits, hyphens and underscores.
// Validate before touching storage; hash IDs rather than using them as paths.
func validSessionID(id string) bool {
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func namingPath(id string) (string, error) {
	if !validSessionID(id) {
		return "", fmt.Errorf("invalid Kit session ID")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "rex-kit-hook", fmt.Sprintf("%x.done", sha256.Sum256([]byte(id)))), nil
}

func namingComplete(id string) bool {
	path, err := namingPath(id)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && string(data) == "complete\n"
}

func completeNaming(id string) error {
	path, err := namingPath(id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// Publish only a fully written marker, replacing incomplete earlier attempts.
	// Rename replaces a destination symlink rather than writing through it.
	f, err := os.CreateTemp(filepath.Dir(path), ".completion-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString("complete\n")
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func completionInstructions(executable, id string) string {
	return "After retaining a matching label or successfully renaming, record one-time completion for this Kit conversation by running exactly:\n" + shellQuote(executable) + " complete " + shellQuote(id) + "\nDo not run this for greetings, deferred naming, or a failed inspection or rename."
}
