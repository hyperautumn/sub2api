//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardExistingClaudeBillingWithSubagentRoutingDisabled(t *testing.T) {
	const instruction = "Keep the reply short."
	const billing = "x-anthropic-billing-header: cc_version=2.1.332.c87; cc_entrypoint=claude-desktop-3p; cc_prompt_id=fixture-prompt;"
	for _, tc := range []struct {
		name, kind, model string
		passthrough       bool
	}{
		{"Messages", AccountTypeAPIKey, "claude-opus-5-5", false},
		{"Messages passthrough", AccountTypeAPIKey, "claude-opus-5-5", true},
		{"Bedrock", AccountTypeBedrock, "claude-opus-4-6", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := testHaikuAccount(31, 1, tc.model)
			account.Type = tc.kind
			account.Extra = map[string]any{"anthropic_passthrough": tc.passthrough}
			if tc.kind == AccountTypeBedrock {
				account.Credentials["aws_region"] = "us-east-1"
				account.Credentials["auth_mode"] = "apikey"
			}

			forward := func(systemText string) *anthropicHTTPUpstreamRecorder {
				t.Helper()
				body := fmt.Sprintf(`{"model":%q,"max_tokens":64,"messages":[{"role":"user","content":"Hello"}],"system":[{"type":"text","text":%q}]}`, tc.model, systemText)
				parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(body)), PlatformAnthropic)
				require.NoError(t, err)
				require.False(t, parsed.PreserveClaudeClientAttribution)
				transport := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK, Header: http.Header{},
					Body: io.NopCloser(strings.NewReader(`{"type":"message","usage":{"input_tokens":2,"output_tokens":1}}`)),
				}}
				svc := &GatewayService{cfg: testConfig(), httpUpstream: transport, rateLimitService: &RateLimitService{}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				c.Request.Header.Set("User-Agent", "sub2api-integration-test")
				c.Request.Header.Set("Anthropic-Version", "2023-06-01")

				_, err = svc.Forward(context.Background(), c, &account, parsed)
				require.NoError(t, err)
				require.NotNil(t, transport.lastReq)
				return transport
			}

			plain := forward(instruction)
			require.Equal(t, instruction, gjson.GetBytes(plain.lastBody, "system.0.text").Str)
			require.NotContains(t, string(plain.lastBody), "cch=")

			const cliBilling = "x-anthropic-billing-header: cc_entrypoint=cli;"
			cli := forward(cliBilling)
			cliText := gjson.GetBytes(cli.lastBody, "system.0.text").Str
			require.Equal(t, cliBilling+" cch=185f8;", cliText)

			withBilling := forward(billing + "\n" + instruction)
			blocks := gjson.GetBytes(withBilling.lastBody, "system").Array()
			require.Len(t, blocks, 1)
			lines := strings.Split(blocks[0].Get("text").Str, "\n")
			require.Len(t, lines, 2)
			require.Contains(t, lines[0], "cc_entrypoint=cli;")
			require.NotContains(t, lines[0], "cc_entrypoint=claude-desktop-3p;")
			require.Contains(t, lines[0], "cc_prompt_id=fixture-prompt;")
			require.Contains(t, lines[0], "cch=185f8;")
			require.Equal(t, instruction, lines[1])
			require.Equal(t, plain.lastReq.Header, withBilling.lastReq.Header)
			require.Equal(t, plain.lastReq.URL.String(), withBilling.lastReq.URL.String())
			if tc.kind == AccountTypeBedrock {
				require.Equal(t, "/model/us.anthropic.claude-opus-4-6-v1/invoke", withBilling.lastReq.URL.Path)
				require.False(t, gjson.GetBytes(withBilling.lastBody, "model").Exists())
			} else {
				require.Equal(t, tc.model, gjson.GetBytes(withBilling.lastBody, "model").Str)
			}
		})
	}
}
