package anthropic

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

func TestAPIMessagesMapTheTranscript(t *testing.T) {
	msgs := []assistant.Message{
		{Role: assistant.RoleAssistant, Text: "Hi! How can I help?"},
		{Role: assistant.RoleShopper, Text: "a kettle"},
		{Role: assistant.RoleShopper, Text: "steel"},
		{Role: assistant.RoleAssistant, Text: "Here are two."},
		{Role: assistant.RoleShopper, Text: "the first"},
	}
	got := apiMessages(msgs)
	want := []apiMessage{
		{Role: "user", Content: []apiContent{{Type: "text", Text: "(The shopper opened the chat.)"}}},
		{Role: "assistant", Content: []apiContent{{Type: "text", Text: "Hi! How can I help?"}}},
		{Role: "user", Content: []apiContent{{Type: "text", Text: "a kettle\n\nsteel"}}},
		{Role: "assistant", Content: []apiContent{{Type: "text", Text: "Here are two."}}},
		{Role: "user", Content: []apiContent{{Type: "text", Text: "the first"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messages = %+v", got)
	}
	if apiMessages(nil) != nil {
		t.Fatal("no transcript, no messages")
	}
}

func TestRunToolsRefusesArgumentsThatAreNotAnObject(t *testing.T) {
	inv := &recordingInvoker{}
	uses := []apiContent{{Type: contentToolUse, ID: "a", Name: "get_cart", Input: json.RawMessage(`[1]`)}, {Type: contentToolUse, ID: "b", Name: "get_cart"}}
	audit := &reasoning.Reply{}
	results := runTools(context.Background(), uses, inv, audit)
	if !results[0].IsError || results[0].Content != "invalid-arguments: the arguments must be a JSON object" || results[1].IsError {
		t.Fatalf("results = %+v", results)
	}
	if len(inv.calls) != 1 || audit.ToolCalls[0].Outcome != "invalid-arguments" || audit.ToolCalls[1].Outcome != "ok" {
		t.Fatalf("calls %v audit %+v", inv.calls, audit.ToolCalls)
	}
}

func TestSystemPromptWithoutFacts(t *testing.T) {
	if systemPrompt(nil) != basePrompt {
		t.Fatal("no facts, base prompt only")
	}
}

func TestTextOfSkipsBlankBlocks(t *testing.T) {
	got := textOf([]apiContent{{Type: "text", Text: " a "}, {Type: "text", Text: "  "}, {Type: "tool_use"}, {Type: "text", Text: "b"}})
	if got != "a\n\nb" {
		t.Fatalf("text = %q", got)
	}
}
