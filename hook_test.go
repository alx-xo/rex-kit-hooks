package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestHook(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, event, session, env string
		want                      int
	}{
		{"request", "model.request.before", `{"id":"s-test"}`, "UNTRUSTED", 1},
		{"startup", "session.start", `{"id":"s-test"}`, "x", 0},
		{"turn", "turn.start", `{"id":"s-test"}`, "x", 0},
		{"outside", "model.request.before", `{"id":"s-test"}`, "", 0},
		{"blank", "model.request.before", `{"id":"s-test"}`, "  ", 0},
		{"delegated", "turn.start", `{"id":"s-child","agent":{"id":"child"}}`, "x", 0},
		{"delegated-request", "model.request.before", `{"id":"s-child","agent":{"id":"child"}}`, "x", 0},
		{"other", "tool.before", `{"id":"s-test"}`, "x", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := `{"jsonrpc":"2.0","id":"test-1","method":"hooks/intercept","params":{"protocolVersion":"draft","event":{"type":"` + tc.event + `","session":` + tc.session + `}}}`
			var output bytes.Buffer
			if err := serve(strings.NewReader("not-json\n{\"method\":\"hooks/observe\"}\n"+request+"\n"+request+"\n"), &output, tc.env); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(output.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("got %d replies", len(lines))
			}
			for _, line := range lines {
				var reply struct {
					ID     string `json:"id"`
					Result struct {
						Effects []struct {
							Type, Target, Operation, DeliverAt string
							Value                              []struct {
								Role  string
								Parts []struct{ Selection, Text string }
							}
						}
					}
				}
				if err := json.Unmarshal([]byte(line), &reply); err != nil {
					t.Fatal(err)
				}
				if reply.ID != "test-1" || len(reply.Result.Effects) != tc.want {
					t.Fatalf("unexpected reply: %s", line)
				}
				if strings.Contains(line, "UNTRUSTED") {
					t.Fatal("environment interpolated")
				}
				if tc.want == 1 {
					e := reply.Result.Effects[0]
					if e.Type != "inject" || e.Target != "context" || e.Operation != "append" || e.DeliverAt != "now" {
						t.Fatal("incorrect effect")
					}
					if len(e.Value) != 1 || len(e.Value[0].Parts) != 2 {
						t.Fatal("expected one instruction message with two text parts")
					}
					if e.Value[0].Role != "developer" {
						t.Fatal("naming setup must use developer context, not impersonate a user request")
					}
					part := e.Value[0].Parts[0]
					if part.Selection != "body" {
						t.Fatal("incorrect selection")
					}
					if part.Text == "" || part.Text != instructions {
						t.Fatal("injected text does not match the instruction asset")
					}
				}
			}
		})
	}
}
func TestProtocolErrors(t *testing.T) {
	for _, tc := range []struct {
		name, request string
		notification  bool
		errorCode     int
	}{
		{name: "missing params", request: `{"id":1,"method":"hooks/intercept","params":{}}`},
		{name: "null params", request: `{"id":1,"method":"hooks/intercept","params":null}`},
		{name: "invalid event", request: `{"id":1,"method":"hooks/intercept","params":{"event":[]}}`},
		{name: "null session", request: `{"id":1,"method":"hooks/intercept","params":{"protocolVersion":"draft","event":{"type":"model.request.before","session":null}}}`},
		{name: "notification", request: `{"method":"hooks/observe"}`, notification: true},
		{name: "unknown method", request: `{"id":1,"method":"unknown"}`, errorCode: -32601},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := serve(strings.NewReader(tc.request+"\n"), &output, "x"); err != nil {
				t.Fatal(err)
			}
			if tc.notification {
				if output.Len() != 0 {
					t.Fatalf("notification got a reply: %s", output.String())
				}
				return
			}
			var reply struct {
				JSONRPC string `json:"jsonrpc"`
				ID      int    `json:"id"`
				Result  *struct {
					Effects []json.RawMessage `json:"effects"`
				} `json:"result"`
				Error *struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(output.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if reply.JSONRPC != "2.0" || reply.ID != 1 {
				t.Fatalf("unexpected reply: %s", output.String())
			}
			if tc.errorCode != 0 {
				if reply.Error == nil || reply.Error.Code != tc.errorCode {
					t.Fatalf("unexpected error response: %s", output.String())
				}
			} else if reply.Error != nil || reply.Result == nil || len(reply.Result.Effects) != 0 {
				t.Fatalf("malformed payload should return no effects: %s", output.String())
			}
		})
	}
}
