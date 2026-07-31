package app

import "testing"

func storedResponseWithFunctionCall(callID string, name string, arguments string) map[string]any {
	return map[string]any{
		"id":     "resp_prev",
		"output": []any{
			map[string]any{
				"id":      "msg_1",
				"type":    "message",
				"role":    "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "calling a tool"}},
			},
			map[string]any{
				"id":        "fc_1",
				"type":      "function_call",
				"status":    "completed",
				"name":      name,
				"arguments": arguments,
				"call_id":   callID,
			},
		},
	}
}

func TestBuildToolTranscriptFromStoredResponse(t *testing.T) {
	t.Run("projects function_call only", func(t *testing.T) {
		messages := buildToolTranscriptFromStoredResponse(storedResponseWithFunctionCall("call_abc", "lookup", `{"q":"x"}`))
		if len(messages) != 1 {
			t.Fatalf("expected 1 message, got %d", len(messages))
		}
		if messages[0].Role != "assistant" {
			t.Fatalf("role = %q, want assistant", messages[0].Role)
		}
		if len(messages[0].ToolCalls) != 1 {
			t.Fatalf("expected 1 tool call, got %d", len(messages[0].ToolCalls))
		}
		call := mapValue(messages[0].ToolCalls[0])
		if stringValue(call["id"]) != "call_abc" {
			t.Fatalf("id = %q, want call_abc", stringValue(call["id"]))
		}
		fn := mapValue(call["function"])
		if stringValue(fn["name"]) != "lookup" {
			t.Fatalf("name = %q, want lookup", stringValue(fn["name"]))
		}
		// The assistant's visible text must not be projected here; it already
		// reaches the prompt through serializeStoredResponsePrompt.
		if messages[0].Text != "" {
			t.Fatalf("text = %q, want empty", messages[0].Text)
		}
	})

	t.Run("no function_call yields nothing", func(t *testing.T) {
		previous := map[string]any{"output": []any{
			map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "plain answer"}}},
		}}
		if messages := buildToolTranscriptFromStoredResponse(previous); len(messages) != 0 {
			t.Fatalf("expected no messages, got %d", len(messages))
		}
	})

	t.Run("nil and empty are safe", func(t *testing.T) {
		if messages := buildToolTranscriptFromStoredResponse(nil); messages != nil {
			t.Fatalf("expected nil for nil input, got %v", messages)
		}
		if messages := buildToolTranscriptFromStoredResponse(map[string]any{}); messages != nil {
			t.Fatalf("expected nil for empty input, got %v", messages)
		}
	})

	t.Run("call without id or name is skipped", func(t *testing.T) {
		previous := map[string]any{"output": []any{
			map[string]any{"type": "function_call", "name": "", "call_id": "call_1"},
			map[string]any{"type": "function_call", "name": "lookup"},
		}}
		if messages := buildToolTranscriptFromStoredResponse(previous); len(messages) != 0 {
			t.Fatalf("expected no messages, got %d", len(messages))
		}
	})
}

// A client continuing after a gateway tool call sends previous_response_id plus
// a bare function_call_output. Without replaying the stored function_call, the
// protocol validator rejects the result as unexpected.
func TestPrepareToolTurnFromResponsesInputAcceptsContinuationViaPreviousResponse(t *testing.T) {
	cfg := defaultConfig()
	cfg.Tools.Enabled = true
	previous := storedResponseWithFunctionCall("call_abc", "lookup", `{"q":"x"}`)
	input := []any{
		map[string]any{"type": "function_call_output", "call_id": "call_abc", "output": "result text"},
	}
	tools := []any{
		map[string]any{"type": "function", "function": map[string]any{
			"name":       "lookup",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
		}},
	}

	if _, err := prepareToolTurnFromResponsesInput(cfg, input, tools, nil, nil); err == nil {
		t.Fatal("expected validation to fail without the previous response")
	}

	turn, err := prepareToolTurnFromResponsesInput(cfg, input, tools, nil, previous)
	if err != nil {
		t.Fatalf("unexpected error with previous response: %v", err)
	}
	if len(turn.Transcript) != 2 {
		t.Fatalf("expected 2 transcript messages, got %d", len(turn.Transcript))
	}
	if turn.Transcript[0].Role != "assistant" || turn.Transcript[1].Role != "tool" {
		t.Fatalf("unexpected transcript roles: %q, %q", turn.Transcript[0].Role, turn.Transcript[1].Role)
	}
	if !toolTranscriptHasToolActivity(turn.Transcript) {
		t.Fatal("expected tool activity to be detected")
	}
}

// When the client replays the function_call itself, merging must not duplicate
// the id or the validator reports a duplicate tool call.
func TestPrepareToolTurnFromResponsesInputDoesNotDuplicateReplayedCall(t *testing.T) {
	cfg := defaultConfig()
	cfg.Tools.Enabled = true
	previous := storedResponseWithFunctionCall("call_abc", "lookup", `{"q":"x"}`)
	input := []any{
		map[string]any{"type": "function_call", "call_id": "call_abc", "name": "lookup", "arguments": `{"q":"x"}`},
		map[string]any{"type": "function_call_output", "call_id": "call_abc", "output": "result text"},
	}

	turn, err := prepareToolTurnFromResponsesInput(cfg, input, nil, nil, previous)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(turn.Transcript) != 2 {
		t.Fatalf("expected 2 transcript messages, got %d", len(turn.Transcript))
	}
}

func TestMergeStoredResponseToolCallsKeepsUnrelatedCalls(t *testing.T) {
	previous := []toolTranscriptMessage{{
		Role: "assistant",
		ToolCalls: []any{
			map[string]any{"id": "call_a", "type": "function", "function": map[string]any{"name": "a"}},
			map[string]any{"id": "call_b", "type": "function", "function": map[string]any{"name": "b"}},
		},
	}}
	inbound := []toolTranscriptMessage{
		{Role: "assistant", ToolCalls: []any{map[string]any{"id": "call_a", "type": "function", "function": map[string]any{"name": "a"}}}},
		{Role: "tool", ToolCallID: "call_a", Text: "done"},
	}

	merged := mergeStoredResponseToolCalls(previous, inbound)
	if len(merged) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(merged))
	}
	remaining := merged[0].ToolCalls
	if len(remaining) != 1 {
		t.Fatalf("expected only the unreplayed call to survive, got %d", len(remaining))
	}
	if id := stringValue(mapValue(remaining[0])["id"]); id != "call_b" {
		t.Fatalf("surviving id = %q, want call_b", id)
	}
}

func TestMergeStoredResponseToolCallsPassesThroughWithoutPrevious(t *testing.T) {
	inbound := []toolTranscriptMessage{{Role: "user", Text: "hi"}}
	merged := mergeStoredResponseToolCalls(nil, inbound)
	if len(merged) != 1 || merged[0].Text != "hi" {
		t.Fatalf("unexpected passthrough result: %#v", merged)
	}
}
