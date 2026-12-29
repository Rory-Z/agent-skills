package prloop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
)

// The only provider used by the demo. It receives the real CLI's Responses
// requests. Only the native scenario asks the CLI to run a fixed local command.
type offlineModel struct {
	requests atomic.Int32
}

type prompt struct {
	Task, Note, Head, Diff string
	Result                 *comment
}

type reply struct {
	Reviewed            []string          `json:"reviewed,omitempty"`
	Context             []contextRequest  `json:"context,omitempty"`
	Unavailable         contextExclusions `json:"unavailable_context,omitempty"`
	blockers            []string
	History             []string
	Head, Verdict, Body string
	ExtraFile           bool
}

func (m *offlineModel) start() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(m.serve))
}

func (m *offlineModel) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
		http.NotFound(w, r)
		return
	}
	n := m.requests.Add(1)
	var req struct {
		Input []struct {
			Role, Type string
			Content    []struct{ Type, Text string }
		}
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	var turns []prompt
	for _, msg := range req.Input {
		if msg.Role != "user" {
			continue
		}
		for _, part := range msg.Content {
			var p prompt
			if part.Type == "input_text" && json.Unmarshal([]byte(part.Text), &p) == nil && p.Task != "" {
				turns = append(turns, p)
			}
		}
	}
	if len(turns) == 0 {
		http.Error(w, "missing fixture prompt", http.StatusBadRequest)
		return
	}
	last := turns[len(turns)-1]
	answer := reply{Head: last.Head}
	for _, previous := range turns[:len(turns)-1] {
		answer.History = append(answer.History, previous.Task)
	}
	switch last.Task {
	case "review":
		answer.Verdict, answer.Body = review(last.Diff)
	case "fix":
		answer.ExtraFile = turns[0].Note == "also update the README"
	}
	text, _ := json.Marshal(answer)
	item := map[string]any{
		"type": "message", "role": "assistant", "status": "completed", "id": fmt.Sprintf("msg_%d", n),
		"content": []any{map[string]any{"type": "output_text", "text": string(text), "annotations": []any{}}},
	}
	if last.Task == "native" && req.Input[len(req.Input)-1].Type != "function_call_output" {
		// Never interpolate model or PR content into a shell command.
		args, _ := json.Marshal(map[string]string{"cmd": `test "$(cat timeout-seconds.txt)" = 0 && printf '30\n' > timeout-seconds.txt && test "$(cat timeout-seconds.txt)" = 30`})
		item = map[string]any{"type": "function_call", "id": "fc_fix", "call_id": "call_fix",
			"status": "completed", "name": "exec_command", "arguments": string(args)}
	}
	res := map[string]any{
		"id": fmt.Sprintf("resp_%d", n), "object": "response", "model": "test-model",
		"status": "in_progress", "output": []any{}, "created_at": 1,
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(event string, data map[string]any) {
		data["type"] = event
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	}
	send("response.created", map[string]any{"response": res})
	send("response.output_item.done", map[string]any{"item": item, "output_index": 0})
	res["status"], res["output"] = "completed", []any{item}
	send("response.completed", map[string]any{"response": res})
}
