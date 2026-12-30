package prloop

import (
	"fmt"
	"strings"
	"testing"
)

func TestRejectAPIKeyInModelInput(t *testing.T) {
	key := "sk-" + strings.Repeat("a1", 16)
	cli := codexCLI{live: &experiment{}, root: t.TempDir()}
	for _, role := range []string{"review", "fix"} {
		_, _, err := cli.exec("", []byte(`{"config.yaml":"value: `+key+`"}`), role)
		if err == nil || err.Error() != "refusing model input containing a possible API key" {
			t.Fatalf("%s did not stop before launching Codex", role)
		}
	}
}

func TestRejectIncompleteCodexEvents(t *testing.T) {
	const parent = "aaaaaaaa-1111-2222-3333-444444444444"
	const child = "bbbbbbbb-1111-2222-3333-444444444444"
	start := func(thread string) string {
		return fmt.Sprintf("{\"type\":\"thread.started\",\"thread_id\":%q}\n", thread)
	}
	const turn = "{\"type\":\"turn.started\"}\n"
	const item = "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"ok\"}}\n"
	const done = "{\"type\":\"turn.completed\"}\n"
	for _, tc := range []struct {
		name, events string
		fork         bool
	}{
		{"same thread fork", start(parent), true},
		{"fork with model turn", start(child) + turn + item + done, true},
		{"different resume thread", start(child) + turn + item + done, false},
		{"no result", start(parent) + turn + done, false},
		{"no completion", start(parent) + turn + item, false},
		{"malformed event", start(parent) + turn + "{", false},
		{"failed turn", start(parent) + turn + item + "{\"type\":\"turn.failed\"}\n" + done, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := parseTurn([]byte(tc.events), parent, tc.fork, false, nil); err == nil {
				t.Fatal("accepted invalid Codex events")
			}
		})
	}
}

func TestNativeFixRequiresSuccessfulToolEvent(t *testing.T) {
	const thread = "aaaaaaaa-1111-2222-3333-444444444444"
	const events = `{"type":"thread.started","thread_id":"%s"}
{"type":"turn.started"}
%s
{"type":"item.completed","item":{"type":"agent_message","text":"OK"}}
{"type":"turn.completed"}`
	for _, tc := range []struct {
		event   string
		success bool
	}{
		{"", false},
		{`{"type":"item.completed","item":{"type":"command_execution","status":"failed","exit_code":1}}`, false},
		{`{"type":"item.completed","item":{"type":"command_execution","status":"completed","exit_code":0}}`, true},
	} {
		_, _, err := parseTurn([]byte(fmt.Sprintf(events, thread, tc.event)), thread, false, true, nil)
		if (err == nil) != tc.success {
			t.Fatalf("unexpected result for %q: %v", tc.event, err)
		}
	}
}
