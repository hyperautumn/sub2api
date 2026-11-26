package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestFinishClaudeWireBodyBillingIndependentOfSubagentRouting(t *testing.T) {
	for _, system := range []string{
		`[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.37.old; cc_entrypoint=claude-desktop-3p; cc_prompt_id=keep-id;"}]`,
		`"x-anthropic-billing-header: cc_version=2.1.37.old; cc_entrypoint=cli; cch=old;"`,
		`[{"type":"text","text":"Keep this."},{"type":"text","text":"  x-anthropic-billing-header: cc_version=2.1.37.old; cc_entrypoint=other; cch=old;"}]`,
	} {
		body := []byte(`{"model":"claude-opus-5-5","system":` + system + `,"messages":[{"role":"user","content":"hey"}]}`)
		want, err := finalizeClaudeClientAttribution(body)
		require.NoError(t, err)
		for _, enabled := range []bool{false, true} {
			ctx := context.WithValue(context.Background(), preserveClaudeAttributionKey{}, enabled)
			got, err := finishClaudeWireBody(ctx, body)
			require.NoError(t, err)
			require.Equal(t, string(want), string(got))
			require.Contains(t, string(got), "cch=fa690;")
			require.Contains(t, string(got), "cc_version=2.1.37.0d9;")
			require.Contains(t, string(got), "cc_entrypoint=cli;")
			require.NotContains(t, string(got), "cc_entrypoint=claude-desktop-3p;")
			require.NotContains(t, string(got), "cc_entrypoint=other;")
			if strings.Contains(system, "cc_prompt_id") {
				require.Contains(t, string(got), "cc_prompt_id=keep-id;")
			}
		}
	}
}

func TestFinishClaudeWireBodyWithoutBillingKeepsUnrelatedRequests(t *testing.T) {
	for _, body := range []string{
		`{"model":"other-model","messages":[{"role":"user","content":"hey"}]}`,
		`{"system":"Explain x-anthropic-billing-header: in this document.","messages":[]}`,
		`{"system":[{"type":"text","text":"Keep this."}],"messages":[{"role":"user","content":"x-anthropic-billing-header: is quoted content."}]}`,
		`{"thread":{"type":"continue","previous_message_id":"keep"}}`,
	} {
		got, err := finishClaudeWireBody(context.Background(), []byte(body))
		require.NoError(t, err)
		require.Equal(t, body, string(got))
	}
}

func TestObserveClaudeAttributionRecordsOnlyBoundedFields(t *testing.T) {
	const text = "x-anthropic-billing-header: cc_version=2.1.331.private-suffix; cc_entrypoint=cli; cc_is_subagent=true; cc_prompt_id=private-prompt; cc_prompt_index=0; cc_turn_index=4; cc_turn_origin=human; cc_prev_req=private-previous; cch=private-integrity;"
	body, err := sjson.Set(`{"system":[{"type":"text"}]}`, "system.0.text", text)
	require.NoError(t, err)
	got := ObserveClaudeAttribution([]byte(body), "claude-cli/2.1.325 (private-user-agent)")
	require.Equal(t, "2.1.325", got.UserAgentVersion)
	require.Equal(t, "2.1.331", got.BillingVersion)
	require.Equal(t, "present", got.Header)
	require.Equal(t, "cli", got.Entrypoint)
	require.Equal(t, "true", got.Subagent)
	require.Equal(t, "human", got.TurnOrigin)
	require.EqualValues(t, 0, *got.PromptIndex)
	require.EqualValues(t, 4, *got.TurnIndex)
	require.True(t, got.HasPromptID && got.HasPreviousRequestID && got.HasContentHash)
	log, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(log), "private-")
}

func TestObserveClaudeAttributionUnknownAndMalformed(t *testing.T) {
	const text = "x-anthropic-billing-header: cc_version=private-version; cc_turn_origin=private-origin; cc_entrypoint=private-entry; cc_prompt_index=-1; cc_turn_index=9999999999999999999999; cc_is_subagent=false; cc_is_subagent=true; cch=;"
	body, err := sjson.Set(`{"system":[{"type":"text"}]}`, "system.0.text", text)
	require.NoError(t, err)
	got := ObserveClaudeAttribution([]byte(body), "private-ua")
	require.Equal(t, "invalid", got.Subagent)
	require.Equal(t, "unknown", got.Entrypoint)
	require.Equal(t, "unknown", got.TurnOrigin)
	require.Nil(t, got.PromptIndex)
	require.Nil(t, got.TurnIndex)
	require.Empty(t, got.BillingVersion)
	require.False(t, got.HasContentHash)
	report, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(report), "private-")
}

func TestClaudeMessageContentHash(t *testing.T) {
	for _, tc := range []struct {
		name, messages, want string
	}{
		{"example", `[{"role":"user","content":"hey"}]`, "fa690"},
		{"newline", `[{"role":"user","content":"hey\n"}]`, "4e955"},
		{"Chinese", `[{"role":"user","content":"你好"}]`, "670d9"},
		{"emoji", `[{"role":"user","content":"a😀b"}]`, "6fba5"},
		{"first user", `[{"role":"assistant","content":"skip"},{"role":"user","content":"hey"},{"role":"user","content":"last"}]`, "fa690"},
		{"all text blocks", `[{"role":"user","content":[{"type":"text","text":"first"},{"type":"image","source":{"type":"base64","data":"skip"}},{"type":"tool_result","content":"skip"},{"type":"text","text":"second"}]}]`, "da83f"},
		{"empty first user", `[{"role":"user","content":[]},{"role":"user","content":"hey"}]`, "e3b0c"},
		{"no text", `[{"role":"user","content":[{"type":"tool_result","content":"skip"}]}]`, "e3b0c"},
		{"missing messages", `null`, "e3b0c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := claudeBillingMessageDigest(gjson.Parse(tc.messages))
			require.Equal(t, tc.want, got)
		})
	}
}

func TestFinalizeClaudeClientAttributionRecomputesContentHash(t *testing.T) {
	const original = `{ "model":"opus","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.331.test; cch=client-value; cc_prev_req=previous; x_cch=keep; extra=cch=value;","cache_control":{"type":"ephemeral"}},{"type":"text","text":"keep this"},{"type":"text","text":"earlier\n  x-anthropic-billing-header: cch=old;\nlater"}],"messages":[{"role":"user","content":"hey"}]}`
	want := strings.ReplaceAll(original, "cch=client-value", "cch=fa690")
	want = strings.ReplaceAll(want, "cc_version=2.1.331.test", "cc_version=2.1.331.49f")
	want = strings.ReplaceAll(want, "extra=cch=value;", "extra=cch=value; cc_entrypoint=cli;")
	want = strings.ReplaceAll(want, "cch=old;", "cch=fa690; cc_entrypoint=cli;")
	body, err := finalizeClaudeClientAttribution([]byte(original))
	require.NoError(t, err)
	require.Equal(t, want, string(body))
	retry, err := finalizeClaudeClientAttribution(body)
	require.NoError(t, err)
	require.Equal(t, body, retry)

	// Model-only routing changes do not change a hash defined over user text.
	changed, err := sjson.SetBytes(body, "model", "haiku")
	require.NoError(t, err)
	retry, err = finalizeClaudeClientAttribution(changed)
	require.NoError(t, err)
	require.Equal(t, changed, retry)
	changed, err = sjson.SetBytes(changed, "messages.0.content", "hey\n")
	require.NoError(t, err)
	retry, err = finalizeClaudeClientAttribution(changed)
	require.NoError(t, err)
	require.Contains(t, gjson.GetBytes(retry, "system.0.text").Str, "cch=4e955;")
}

func TestFinalizeClaudeClientAttributionAddsMissingHash(t *testing.T) {
	for _, tc := range []struct {
		text, want string
	}{
		{"x-anthropic-billing-header: cc_prev_req=private;", "x-anthropic-billing-header: cc_prev_req=private; cch=fa690;"},
		{"x-anthropic-billing-header:", "x-anthropic-billing-header: cch=fa690;"},
		{"x-anthropic-billing-header: cc_prev_req=private", "x-anthropic-billing-header: cc_prev_req=private; cch=fa690;"},
		{"x-anthropic-billing-header: cch=;", "x-anthropic-billing-header: cch=fa690;"},
		{"x-anthropic-billing-header: cch;", "x-anthropic-billing-header: cch=fa690;"},
	} {
		for _, path := range []string{"system", "system.0.text"} {
			t.Run(tc.text+path, func(t *testing.T) {
				body := []byte(`{"messages":[{"role":"user","content":"hey"}]}`)
				var err error
				if path == "system.0.text" {
					body, err = sjson.SetBytes(body, "system.0.type", "text")
					require.NoError(t, err)
				}
				body, err = sjson.SetBytes(body, path, tc.text)
				require.NoError(t, err)
				out, err := finalizeClaudeClientAttribution(body)
				require.NoError(t, err)
				require.Equal(t, tc.want+" cc_entrypoint=cli;", gjson.GetBytes(out, path).Str)
			})
		}
	}
}

func TestFinalizeClaudeClientAttributionAddsEntrypointAndContentHashBlock(t *testing.T) {
	for _, system := range []string{"", `,"system":null`, `,"system":[]`, `,"system":""`, `,"system":"instructions"`, `,"system":[ {"type":"text", "text":"keep", "opaque":9007199254740993} ]`} {
		body := []byte(`{"messages":[{"role":"user","content":"hey"}]` + system + `}`)
		out, err := finalizeClaudeClientAttribution(body)
		require.NoError(t, err)
		block := gjson.GetBytes(out, "system.0")
		require.JSONEq(t, `{"type":"text","text":"x-anthropic-billing-header: cc_entrypoint=cli; cch=fa690;"}`, block.Raw)
		if original := gjson.GetBytes(body, "system"); original.IsArray() && len(original.Array()) > 0 {
			require.Equal(t, original.Get("0").Raw, gjson.GetBytes(out, "system.1").Raw)
		} else if original.Type == gjson.String && original.Str != "" {
			require.Equal(t, original.Raw, gjson.GetBytes(out, "system.1.text").Raw)
		}
		retry, err := finalizeClaudeClientAttribution(out)
		require.NoError(t, err)
		require.Equal(t, out, retry)
	}

	continuation := []byte(`{"thread":{"type":"continue","previous_message_id":"msg_fixture"},"messages":[{"role":"user","content":"hey"}]}`)
	out, err := finalizeClaudeClientAttribution(continuation)
	require.NoError(t, err)
	require.Equal(t, continuation, out)
}

func TestFinalizeClaudeClientAttributionPreservesUnrelatedText(t *testing.T) {
	const raw = `{"system":[{"type":"text","text":"instructions with x-anthropic-billing-header: cch=inline;"}],"messages":[{"role":"user","content":"x-anthropic-billing-header: cch=user content;"}]}`
	out, err := finalizeClaudeClientAttribution([]byte(raw))
	require.NoError(t, err)
	require.Equal(t, gjson.Get(raw, "system.0").Raw, gjson.GetBytes(out, "system.1").Raw)
	require.Equal(t, gjson.Get(raw, "messages").Raw, gjson.GetBytes(out, "messages").Raw)
	unicodePrefix := []byte(`{"system":[{"type":"text","text":"\u0078-anthropic-billing-header: cc_prev_req=keep;"}],"messages":[{"role":"user","content":"hey"}]}`)
	out, err = finalizeClaudeClientAttribution(unicodePrefix)
	require.NoError(t, err)
	require.Len(t, gjson.GetBytes(out, "system").Array(), 1)
	require.Equal(t, "x-anthropic-billing-header: cc_prev_req=keep; cch=fa690; cc_entrypoint=cli;", gjson.GetBytes(out, "system.0.text").Str)
}

func TestFinalizeClaudeClientAttributionPatchesOnlyMatchingTextOffsets(t *testing.T) {
	const leading = " \r\n\t"
	const original = leading + `{ "sample":9007199254740993, "system" : [
		{"type":"text","text":"ordinary"},
		{ "type":"text", "text" : "before\r\n  x-anthropic-billing-header: cch=first; cc_prev_req=keep; x_cch=untouched; cch = second; note=cch=keep;\r\nafter" },
		{"text":"x-anthropic-billing-header: cch=third;", "type":"text", "cache_control": { "type": "ephemeral" }}
	], "messages" : [{"role":"user","content":"hey"}] }`
	const want = leading + `{ "sample":9007199254740993, "system" : [
		{"type":"text","text":"ordinary"},
		{ "type":"text", "text" : "before\r\n  x-anthropic-billing-header: cch=fa690; cc_prev_req=keep; x_cch=untouched; note=cch=keep; cc_entrypoint=cli;\r\nafter" },
		{"text":"x-anthropic-billing-header: cch=fa690; cc_entrypoint=cli;", "type":"text", "cache_control": { "type": "ephemeral" }}
	], "messages" : [{"role":"user","content":"hey"}] }`
	body, err := finalizeClaudeClientAttribution([]byte(original))
	require.NoError(t, err)
	require.Equal(t, want, string(body))
}

func TestFinalizeClaudeClientAttributionNormalizesEntrypoint(t *testing.T) {
	for _, entry := range []string{
		"cc_entrypoint=claude-desktop-3p;",
		"cc_entrypoint=cli;",
		"cc_entrypoint=;",
		"cc_entrypoint;",
		"",
		"cc_entrypoint=cli; cc_entrypoint=claude-desktop-3p;",
		"cc_entrypoint = other; cc_entrypoint=cli;",
	} {
		t.Run(entry, func(t *testing.T) {
			line := "x-anthropic-billing-header: " + entry + " cc_prompt_id=keep; cc_prev_req=previous; cch=old;"
			body, err := sjson.Set(`{"messages":[{"role":"user","content":"hey"}]}`, "system", line)
			require.NoError(t, err)
			out, err := finalizeClaudeClientAttribution([]byte(body))
			require.NoError(t, err)
			text := gjson.GetBytes(out, "system").Str
			require.Equal(t, 1, strings.Count(text, "cc_entrypoint="))
			require.Contains(t, text, "cc_entrypoint=cli;")
			require.Contains(t, text, "cc_prompt_id=keep; cc_prev_req=previous;")
			require.Contains(t, text, "cch=fa690;")
			retry, err := finalizeClaudeClientAttribution(out)
			require.NoError(t, err)
			require.Equal(t, out, retry)
		})
	}
}

func TestFinalizeClaudeClientAttributionRefusesAmbiguousRewrite(t *testing.T) {
	for _, payload := range []string{
		`{"system":"ordinary","system":"x-anthropic-billing-header: opaque"}`,
		`{"system":[{"type":"text","text":"ordinary","text":"x-anthropic-billing-header: opaque"}]}`,
		`{"messages":[],"messages":[],"system":"x-anthropic-billing-header: opaque"}`,
	} {
		body, err := finalizeClaudeClientAttribution([]byte(payload))
		require.Error(t, err)
		require.Nil(t, body)
	}
}

func TestFinalizeClaudeClientAttributionRefreshesReportedVersionSuffix(t *testing.T) {
	for _, tc := range []struct {
		name, content, version, expected string
	}{
		{"provided example", `"hey"`, "2.1.37.old", "2.1.37.0d9"},
		{"missing suffix", `"hey"`, "2.1.37", "2.1.37.0d9"},
		{"different base version", `"hey"`, "2.1.38.000", "2.1.38.dcd"},
		{"sample boundaries", `"0123456789abcdefghijkL"`, "2.1.37.000", "2.1.37.7e4"},
		{"Unicode character indexes", `"abcde😃g😄ijklmnopqrstu😅"`, "2.1.37.000", "2.1.37.705"},
		{"Chinese and emoji", `"你好😀abcdef1234567890xyz"`, "2.1.37.000", "2.1.37.450"},
		{"text block boundaries", `[{"type":"text","text":"0123"},{"type":"image","source":{}},{"type":"text","text":"456789abcdefghijkL"}]`, "2.1.37.000", "2.1.37.7e4"},
		{"unrecognized version", `"hey"`, "unknown", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=` + tc.version + `; cc_prompt_id=keep; cch=old;"}],"messages":[{"role":"assistant","content":"skip"},{"role":"user","content":` + tc.content + `},{"role":"user","content":"later"}]}`)
			out, err := finalizeClaudeClientAttribution(body)
			require.NoError(t, err)
			line := gjson.GetBytes(out, "system.0.text").Str
			require.Contains(t, line, "cc_version="+tc.expected+"; cc_prompt_id=keep;")
			require.NotContains(t, line, "cch=old;")
			require.Equal(t, gjson.GetBytes(body, "messages").Raw, gjson.GetBytes(out, "messages").Raw)
			retry, err := finalizeClaudeClientAttribution(out)
			require.NoError(t, err)
			require.Equal(t, out, retry)
		})
	}
}
