package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func weatherToolDefinition() ToolDefinition {
	return ToolDefinition{
		Type:        "function",
		Name:        "get_weather",
		Description: "Get the weather for a city",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city": map[string]any{"type": "string"},
				"unit": map[string]any{"type": "string", "enum": []any{"c", "f"}},
			},
			"required": []any{"city"},
		},
		Source: toolSourceClient,
	}
}

func TestNormalizeToolDefinitionsAcceptsModernAndLegacyShapes(t *testing.T) {
	modern := []any{map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "get_weather",
			"description": "Get the weather",
			"parameters":  map[string]any{"type": "object"},
		},
	}}
	legacy := []any{map[string]any{
		"name":       "get_weather",
		"parameters": map[string]any{"type": "object"},
	}}

	fromModern := normalizeToolDefinitions(modern)
	if len(fromModern) != 1 || fromModern[0].Name != "get_weather" || fromModern[0].Type != "function" {
		t.Fatalf("unexpected modern normalization: %#v", fromModern)
	}
	fromLegacy := normalizeLegacyToolDefinitions(nil, legacy)
	if len(fromLegacy) != 1 || fromLegacy[0].Name != "get_weather" {
		t.Fatalf("unexpected legacy normalization: %#v", fromLegacy)
	}
}

func TestNormalizeToolDefinitionsDropsWebSearchAndDuplicates(t *testing.T) {
	tools := normalizeToolDefinitions([]any{
		map[string]any{"type": "web_search_preview"},
		map[string]any{"type": "function", "function": map[string]any{"name": "a"}},
		map[string]any{"type": "function", "function": map[string]any{"name": "a"}},
	})
	if len(tools) != 1 || tools[0].Name != "a" {
		t.Fatalf("expected one deduplicated tool, got %#v", tools)
	}
}

func TestValidateToolArgumentsEnforcesSchema(t *testing.T) {
	tool := weatherToolDefinition()
	if err := validateToolArguments(map[string]any{"city": "Shanghai"}, tool); err != nil {
		t.Fatalf("valid arguments rejected: %v", err)
	}
	if err := validateToolArguments(map[string]any{}, tool); err == nil {
		t.Fatal("expected missing required argument error")
	}
	if err := validateToolArguments(map[string]any{"city": 1}, tool); err == nil {
		t.Fatal("expected string type error")
	}
	if err := validateToolArguments(map[string]any{"city": "SH", "unit": "k"}, tool); err == nil {
		t.Fatal("expected enum violation error")
	}
}

func TestValidateJSONSchemaIntegerRejectsFraction(t *testing.T) {
	schema := map[string]any{"type": "integer"}
	if err := validateJSONSchema(float64(3), schema, "arguments"); err != nil {
		t.Fatalf("integer rejected: %v", err)
	}
	if err := validateJSONSchema(3.5, schema, "arguments"); err == nil {
		t.Fatal("expected fractional integer to fail")
	}
}

func TestExtractFencedToolCalls(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	text := "先查一下天气。\n```get_weather\n{\"city\": \"Shanghai\"}\n```\n"
	calls := extractToolCallsFromText(text, tools, nil)
	if len(calls) != 1 {
		t.Fatalf("expected one call, got %d", len(calls))
	}
	if calls[0].Name != "get_weather" {
		t.Fatalf("unexpected call name %q", calls[0].Name)
	}
	if got := string(calls[0].Arguments); got != `{"city":"Shanghai"}` {
		t.Fatalf("unexpected arguments %s", got)
	}
	if !strings.HasPrefix(calls[0].ID, "call_") {
		t.Fatalf("unexpected call id %q", calls[0].ID)
	}
}

func TestExtractFencedToolCallsRejectsSchemaViolation(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	text := "```get_weather\n{\"unit\": \"c\"}\n```"
	if calls := extractToolCallsFromText(text, tools, nil); len(calls) != 0 {
		t.Fatalf("expected schema violation to be dropped, got %#v", calls)
	}
}

func TestExtractFencedToolCallsIgnoresUnrelatedFence(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	text := "```python\nprint(1)\n```"
	if calls := extractToolCallsFromText(text, tools, nil); len(calls) != 0 {
		t.Fatalf("expected non-tool fence to be ignored, got %#v", calls)
	}
}

func TestExtractTaggedToolCallsAcceptsArray(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	text := notionToolCallOpenTag +
		`[{"name":"get_weather","arguments":{"city":"A"}},{"name":"get_weather","arguments":{"city":"B"}}]` +
		notionToolCallCloseTag
	calls := extractToolCallsFromText(text, tools, nil)
	if len(calls) != 2 {
		t.Fatalf("expected two calls, got %d", len(calls))
	}
	if calls[0].ID == calls[1].ID {
		t.Fatal("expected distinct call ids")
	}
}

func TestToolChoiceGating(t *testing.T) {
	if toolChoiceAllows("none", "get_weather") {
		t.Fatal("none must block every tool")
	}
	if !toolChoiceAllows("auto", "get_weather") {
		t.Fatal("auto must allow tools")
	}
	pinned := map[string]any{"type": "function", "function": map[string]any{"name": "get_weather"}}
	if !toolChoiceAllows(pinned, "get_weather") {
		t.Fatal("pinned tool must be allowed")
	}
	if toolChoiceAllows(pinned, "other") {
		t.Fatal("non-pinned tool must be blocked")
	}
	if normalizedToolChoiceMode(pinned) != "required" {
		t.Fatal("pinned choice must normalize to required")
	}
}

func TestExtractToolCallsRespectsToolChoiceNone(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	text := "```get_weather\n{\"city\":\"A\"}\n```"
	if calls := extractToolCallsFromText(text, tools, "none"); len(calls) != 0 {
		t.Fatalf("tool_choice none must suppress extraction, got %#v", calls)
	}
}

func TestStripToolCallMarkupRemovesOnlyToolFences(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	text := "答案如下。\n```get_weather\n{\"city\":\"A\"}\n```\n```python\nprint(1)\n```"
	stripped := stripToolCallMarkup(text, tools)
	if strings.Contains(stripped, "get_weather") {
		t.Fatalf("tool fence not stripped: %q", stripped)
	}
	if !strings.Contains(stripped, "print(1)") {
		t.Fatalf("unrelated fence should survive: %q", stripped)
	}
}

func TestValidateToolConversationPairsCallsAndResults(t *testing.T) {
	assistant := toolTranscriptMessage{
		Role:      "assistant",
		ToolCalls: []any{map[string]any{"id": "call_1", "function": map[string]any{"name": "get_weather", "arguments": "{}"}}},
	}
	result := toolTranscriptMessage{Role: "tool", ToolCallID: "call_1", Text: "sunny"}

	if err := validateToolConversation([]toolTranscriptMessage{assistant, result}); err != nil {
		t.Fatalf("valid pairing rejected: %v", err)
	}
	if err := validateToolConversation([]toolTranscriptMessage{assistant}); err == nil {
		t.Fatal("expected missing tool result error")
	}
	orphan := toolTranscriptMessage{Role: "tool", ToolCallID: "call_x", Text: "x"}
	if err := validateToolConversation([]toolTranscriptMessage{orphan}); err == nil {
		t.Fatal("expected unexpected tool result error")
	}
	if err := validateToolConversation([]toolTranscriptMessage{assistant, assistant}); err == nil {
		t.Fatal("expected missing results before second assistant turn")
	}
}

func TestBuildAgentLedgerTracksCompletionAndRepetition(t *testing.T) {
	messages := []toolTranscriptMessage{
		{Role: "user", Text: "check"},
		{Role: "assistant", ToolCalls: []any{map[string]any{"id": "c1", "function": map[string]any{"name": "run", "arguments": `{"cmd":"ls"}`}}}},
		{Role: "tool", ToolCallID: "c1", Text: "error: failed"},
		{Role: "assistant", ToolCalls: []any{map[string]any{"id": "c2", "function": map[string]any{"name": "run", "arguments": `{"cmd":"ls"}`}}}},
		{Role: "tool", ToolCallID: "c2", Text: "error: failed"},
	}
	ledger := buildAgentLedger(messages, 4000)
	if ledger.ToolRounds != 2 {
		t.Fatalf("unexpected tool rounds: %d", ledger.ToolRounds)
	}
	if len(ledger.Completed) != 2 || len(ledger.Pending) != 0 {
		t.Fatalf("unexpected ledger state: %#v", ledger)
	}
	if !ledger.RepeatedCall {
		t.Fatal("expected repeated call detection")
	}
	if !ledger.RepeatedFailure {
		t.Fatal("expected repeated failure detection")
	}
	if !ledger.Completed[0].Failed {
		t.Fatal("expected failure signal on result")
	}
}

func TestBuildAgentLedgerMarksPendingCall(t *testing.T) {
	messages := []toolTranscriptMessage{
		{Role: "assistant", ToolCalls: []any{map[string]any{"id": "c1", "function": map[string]any{"name": "run", "arguments": "{}"}}}},
	}
	ledger := buildAgentLedger(messages, 4000)
	if len(ledger.Pending) != 1 {
		t.Fatalf("expected one pending call, got %#v", ledger.Pending)
	}
	if err := ledger.CanContinue(16); err == nil {
		t.Fatal("expected pending results to block another turn")
	}
}

func TestFilterCompletedCallsDropsExactRepeat(t *testing.T) {
	ledger := agentLedger{Completed: []toolEvidence{{Name: "run", Arguments: `{"cmd":"ls"}`, Result: "ok"}}}
	calls := []DetectedToolCall{
		{Name: "run", Arguments: json.RawMessage(`{"cmd": "ls"}`)},
		{Name: "run", Arguments: json.RawMessage(`{"cmd":"pwd"}`)},
	}
	filtered := filterCompletedCalls(calls, ledger)
	if len(filtered) != 1 || string(filtered[0].Arguments) != `{"cmd":"pwd"}` {
		t.Fatalf("unexpected filtered calls: %#v", filtered)
	}
}

func TestCanContinueEnforcesRoundLimit(t *testing.T) {
	ledger := agentLedger{ToolRounds: 16}
	if err := ledger.CanContinue(16); err == nil {
		t.Fatal("expected round limit error")
	}
	if err := (agentLedger{ToolRounds: 2}).CanContinue(16); err != nil {
		t.Fatalf("unexpected error below limit: %v", err)
	}
}

func TestCompactToolResultKeepsHeadAndTail(t *testing.T) {
	text := strings.Repeat("a", 200) + "MIDDLE" + strings.Repeat("b", 200)
	compacted := compactToolResult(text, 200)
	if len(compacted) >= len(text) {
		t.Fatalf("expected compaction, got %d bytes", len(compacted))
	}
	if !strings.HasPrefix(compacted, "aaa") || !strings.HasSuffix(compacted, "bbb") {
		t.Fatalf("head/tail not preserved: %q", compacted)
	}
	if !strings.Contains(compacted, "truncated") {
		t.Fatalf("expected truncation marker: %q", compacted)
	}
}

func TestParseToolRouterDecision(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	calls, parsed := parseToolRouterDecision(`{"calls":[{"name":"get_weather","arguments":{"city":"Shanghai"}}]}`, tools, nil)
	if !parsed || len(calls) != 1 {
		t.Fatalf("unexpected router decision: parsed=%v calls=%#v", parsed, calls)
	}

	empty, parsed := parseToolRouterDecision("```json\n{\"calls\":[]}\n```", tools, nil)
	if !parsed {
		t.Fatal("fenced empty envelope must parse")
	}
	if len(empty) != 0 {
		t.Fatalf("expected no calls, got %#v", empty)
	}

	if _, parsed := parseToolRouterDecision("I cannot help with that.", tools, nil); parsed {
		t.Fatal("prose must not parse as a decision")
	}
}

func TestParseToolRouterDecisionDropsUnknownAndInvalid(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	calls, parsed := parseToolRouterDecision(`{"calls":[{"name":"nope","arguments":{}},{"name":"get_weather","arguments":{}}]}`, tools, nil)
	if !parsed {
		t.Fatal("expected envelope to parse")
	}
	if len(calls) != 0 {
		t.Fatalf("unknown tool and schema violation must be dropped, got %#v", calls)
	}
}

func TestAdaptiveToolCallLimitSerializesMutatingCalls(t *testing.T) {
	readOnly := []DetectedToolCall{{Name: "read_file"}, {Name: "list_dir"}}
	if got := adaptiveToolCallLimit(readOnly, 4, true); got != 4 {
		t.Fatalf("expected parallel read-only calls, got %d", got)
	}
	mixed := []DetectedToolCall{{Name: "read_file"}, {Name: "write_file"}}
	if got := adaptiveToolCallLimit(mixed, 4, true); got != 1 {
		t.Fatalf("expected serialization for mutating call, got %d", got)
	}
	if got := adaptiveToolCallLimit(readOnly, 4, false); got != 1 {
		t.Fatalf("expected serialization when parallel disabled, got %d", got)
	}
}

func TestLimitToolCallsTruncates(t *testing.T) {
	calls := []DetectedToolCall{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	if got := limitToolCalls(calls, 2); len(got) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(got))
	}
	if got := limitToolCalls(calls, 0); len(got) != 1 {
		t.Fatalf("expected floor of 1 call, got %d", len(got))
	}
}

func TestRescopeToolCallIDsIsDeterministicPerScope(t *testing.T) {
	calls := []DetectedToolCall{{Name: "run", Arguments: json.RawMessage(`{}`)}}
	first := rescopeToolCallIDs(append([]DetectedToolCall(nil), calls...), "scope-a")
	again := rescopeToolCallIDs(append([]DetectedToolCall(nil), calls...), "scope-a")
	other := rescopeToolCallIDs(append([]DetectedToolCall(nil), calls...), "scope-b")
	if first[0].ID != again[0].ID {
		t.Fatal("same scope must produce a stable id")
	}
	if first[0].ID == other[0].ID {
		t.Fatal("different scopes must produce different ids")
	}
}

func TestBuildToolCallCompletionShape(t *testing.T) {
	calls := []DetectedToolCall{{ID: "call_1", Type: "function", Name: "get_weather", Arguments: json.RawMessage(`{"city":"A"}`)}}
	payload := buildToolCallCompletion(calls, "auto", "prompt", agentLedger{}, false)
	choices, ok := payload["choices"].([]map[string]any)
	if !ok || len(choices) != 1 {
		t.Fatalf("unexpected choices: %#v", payload["choices"])
	}
	if choices[0]["finish_reason"] != "tool_calls" {
		t.Fatalf("unexpected finish_reason: %v", choices[0]["finish_reason"])
	}
	message, _ := choices[0]["message"].(map[string]any)
	toolCalls, _ := message["tool_calls"].([]map[string]any)
	if len(toolCalls) != 1 {
		t.Fatalf("unexpected tool_calls: %#v", message["tool_calls"])
	}
	function, _ := toolCalls[0]["function"].(map[string]any)
	if function["name"] != "get_weather" || function["arguments"] != `{"city":"A"}` {
		t.Fatalf("unexpected function payload: %#v", function)
	}
	if strings.TrimSpace(stringValue(message["content"])) == "" {
		t.Fatal("expected a plan summary alongside the structured call")
	}
}

func TestBuildNativeToolPromptInjectsDefinitions(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	prompt := buildNativeToolPrompt("今天上海天气", tools, "auto", agentLedger{})
	if !strings.Contains(prompt, "<tools>") || !strings.Contains(prompt, "get_weather") {
		t.Fatalf("tool definitions missing from prompt: %q", prompt)
	}
	if !strings.Contains(prompt, "今天上海天气") {
		t.Fatal("user request missing from prompt")
	}
	if unchanged := buildNativeToolPrompt("hi", tools, "none", agentLedger{}); unchanged != "hi" {
		t.Fatalf("tool_choice none must leave the prompt untouched, got %q", unchanged)
	}
}

func TestBuildToolRouterPromptCarriesModeAndEvidence(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	ledger := agentLedger{ToolRounds: 1, Completed: []toolEvidence{{ID: "c1", Name: "get_weather", Arguments: "{}", Result: "sunny"}}}
	prompt := buildToolRouterPrompt("天气", tools, "required", ledger)
	if !strings.Contains(prompt, "MODE: required") {
		t.Fatalf("mode missing: %q", prompt)
	}
	if !strings.Contains(prompt, "EVIDENCE_LEDGER") {
		t.Fatalf("evidence missing: %q", prompt)
	}
}

func TestTextMayContainToolCallGuardsStreamBuffer(t *testing.T) {
	tools := []ToolDefinition{weatherToolDefinition()}
	if !textMayContainToolCall("部分内容 ```", tools) {
		t.Fatal("open fence must keep buffering")
	}
	if !textMayContainToolCall("prefix <notion-tool", tools) {
		t.Fatal("partial tag must keep buffering")
	}
	if textMayContainToolCall("plain answer", tools) {
		t.Fatal("plain text must not buffer")
	}
}
