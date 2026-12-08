package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"strings"
)

//go:embed instructions.txt
var instructions string

func response(line []byte, rexTarget string) map[string]any {
	var request map[string]json.RawMessage
	if json.Unmarshal(line, &request) != nil {
		return nil
	}
	id, ok := request["id"]
	if !ok {
		return nil
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": id}
	var method string
	_ = json.Unmarshal(request["method"], &method)
	if method != "hooks/intercept" {
		reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
		return reply
	}
	effects := []any{}
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
		Event           struct {
			Type    string          `json:"type"`
			Session json.RawMessage `json:"session"`
		} `json:"event"`
	}
	err := json.Unmarshal(request["params"], &params)
	session := map[string]any{}
	if len(params.Event.Session) > 0 {
		if sessionErr := json.Unmarshal(params.Event.Session, &session); sessionErr != nil || session == nil {
			reply["result"] = map[string]any{"protocolVersion": "draft", "effects": effects}
			return reply
		}
	}
	sessionID, _ := session["id"].(string)
	if err == nil && validSessionID(sessionID) && !namingComplete(sessionID) && params.ProtocolVersion == "draft" &&
		params.Event.Type == "model.request.before" &&
		strings.TrimSpace(rexTarget) != "" && !hasAgent(session["agent"]) {
		executable, executableErr := os.Executable()
		if executableErr != nil {
			reply["result"] = map[string]any{"protocolVersion": "draft", "effects": effects}
			return reply
		}
		effects = append(effects, map[string]any{
			"type": "inject", "target": "context", "operation": "append", "deliverAt": "now",
			"value": []any{map[string]any{"id": "rex-session-naming", "role": "developer", "parts": []any{map[string]any{
				"id": "rex-session-naming/text", "kind": "text", "mediaType": "text/plain", "selection": "body", "text": instructions,
			}, map[string]any{
				"id": "rex-session-naming/completion", "kind": "text", "mediaType": "text/plain", "selection": "body", "text": completionInstructions(executable, sessionID),
			}}}},
		})
	}
	reply["result"] = map[string]any{"protocolVersion": "draft", "effects": effects}
	return reply
}
func hasAgent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case map[string]any:
		return len(v) != 0
	case []any:
		return len(v) != 0
	default:
		return true
	}
}
func serve(input io.Reader, output io.Writer, rexTarget string) error {
	reader := bufio.NewReader(input)
	encoder := json.NewEncoder(output)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if reply := response(line, rexTarget); reply != nil {
				if writeErr := encoder.Encode(reply); writeErr != nil {
					return writeErr
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
