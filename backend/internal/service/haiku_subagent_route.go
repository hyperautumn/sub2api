package service

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// This family name is used only while scheduling. The provider receives a
// concrete, account-declared model ID chosen for that particular attempt.
const haikuSchedulingFamily = "claude-haiku"

var (
	modernHaikuID = regexp.MustCompile(`^claude-haiku-([0-9]{1,3})(?:[-.]([0-9]{1,3}))?(?:-([0-9]{8}))?$`)
	legacyHaikuID = regexp.MustCompile(`^claude-([0-9]{1,3})(?:[-.]([0-9]{1,3}))?-haiku(?:-([0-9]{8}))?$`)
)

type haikuVersion struct {
	major, minor int
	snapshot, id string
}

func parseHaikuVersion(id string) (haikuVersion, bool) {
	match := modernHaikuID.FindStringSubmatch(id)
	if match == nil {
		match = legacyHaikuID.FindStringSubmatch(id)
	}
	if match == nil {
		return haikuVersion{}, false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	return haikuVersion{major, minor, match[3], id}, true
}

func (v haikuVersion) newerThan(other haikuVersion) bool {
	if v.major != other.major {
		return v.major > other.major
	}
	if v.minor != other.minor {
		return v.minor > other.minor
	}
	if v.snapshot != other.snapshot {
		return v.snapshot > other.snapshot
	}
	return v.id > other.id
}

type haikuSelectionKey struct{}

type haikuSelection struct {
	provider  string
	channel   *channelLookup
	preferred []int64
	groupID   int64
	accountID int64
	model     string
	allowed   func(string) bool
}

func haikuPolicy(ctx context.Context, model string) *haikuSelection {
	if model != haikuSchedulingFamily {
		return nil
	}
	p, _ := ctx.Value(haikuSelectionKey{}).(*haikuSelection)
	return p
}

func preferredGatewayAccounts(ctx context.Context, group *Group, model string) []int64 {
	if policy := haikuPolicy(ctx, model); policy != nil {
		return policy.preferred
	}
	return group.GetRoutingAccountIDs(model)
}

// A bound Messages thread needs a provider that implements the native Messages
// thread protocol. Bedrock Invoke and Vertex rawPredict don't implement it.
type haikuThreadRequiredKey struct{}

func WithHaikuMessageThread(ctx context.Context) context.Context {
	return context.WithValue(ctx, haikuThreadRequiredKey{}, true)
}

func haikuNativeMessages(a *Account) bool { return !a.IsBedrock() && !a.IsVertexServiceAccount() }

func haikuMessagesPrincipal(a *Account) bool {
	if a == nil || a.Platform != PlatformAnthropic {
		return false
	}
	switch a.Type {
	case AccountTypeAPIKey:
		key := strings.TrimSpace(a.GetCredential("api_key"))
		// An OAuth credential placed in an API key field doesn't acquire API-key permissions.
		return key != "" && !strings.HasPrefix(key, "sk-ant-oat") && !strings.HasPrefix(key, "sk-ant-ort")
	case AccountTypeOAuth, AccountTypeSetupToken:
		token := strings.TrimSpace(a.GetCredential("access_token"))
		if expires := a.GetCredentialAsTime("expires_at"); token == "" || (expires != nil && !expires.After(time.Now())) {
			return false
		}
		scopes := strings.Fields(a.GetCredential("scope"))
		if slices.ContainsFunc(scopes, func(scope string) bool { return strings.HasPrefix(scope, "user:") }) {
			return false
		}
		if a.IsCustomBaseURLEnabled() {
			dest, err := url.Parse(a.GetCustomBaseURL())
			if err != nil || dest.Scheme != "https" || dest.Hostname() == "" || dest.User != nil || dest.RawQuery != "" || dest.Fragment != "" {
				return false
			}
			host := strings.TrimSuffix(strings.ToLower(dest.Hostname()), ".")
			for _, domain := range []string{"anthropic.com", "claude.ai", "claude.com"} {
				if host == domain || strings.HasSuffix(host, "."+domain) {
					return false
				}
			}
			// Send only a credential explicitly issued for this receiver. A configured
			// proxy URL alone is not authority to hand it an Anthropic session token.
			return !strings.HasPrefix(token, "sk-ant-") && strings.EqualFold(a.GetCredential("token_audience"), "https://"+dest.Host)
		}
		// Anthropic's federated service-account grant uses workspace:developer.
		// user:inference belongs to the interactive CLI; customer-bound linked
		// billing credentials require a separate customer-to-connection binding.
		if a.GetCredential("connection_id") != "" {
			return false
		}
		return slices.Contains(scopes, "workspace:developer") || (slices.Contains(scopes, "workspace:inference") && a.GetCredential("federation_rule_id") != "")
	case AccountTypeBedrock:
		if a.IsBedrockAPIKey() {
			return a.GetCredential("api_key") != ""
		}
		return a.GetCredential("aws_access_key_id") != "" && a.GetCredential("aws_secret_access_key") != ""
	case AccountTypeServiceAccount:
		_, err := parseVertexServiceAccountKey(a)
		return err == nil
	default:
		return false
	}
}

var bedrockHaikuID = regexp.MustCompile(`^(?:(?:us|us-gov|eu|apac|jp|au|global)\.)?anthropic\.(claude-[a-z0-9.-]+?)(?:-v[0-9]+(?::[0-9]+)?)?$`)

// Public IDs drive ACLs and thread bindings; provider IDs are the actual
// identifiers sent in the body (Messages) or URL (Bedrock and Vertex).
func haikuCandidate(a *Account, declared string) (haikuVersion, string, bool) {
	target := a.GetMappedModel(declared)
	public := declared
	if a.IsBedrock() {
		if match := bedrockHaikuID.FindStringSubmatch(declared); match != nil {
			public = match[1]
		}
	} else if a.IsVertexServiceAccount() {
		public = strings.Replace(declared, "@", "-", 1)
	}
	version, ok := parseHaikuVersion(public)
	if !ok {
		return haikuVersion{}, "", false
	}
	// A public alias may resolve to the corresponding transport spelling; it
	// must never turn an authorized Haiku into another provider model.
	if target != declared {
		switch {
		case a.IsBedrock():
			m := bedrockHaikuID.FindStringSubmatch(target)
			if m == nil || m[1] != public {
				return haikuVersion{}, "", false
			}
		case a.IsVertexServiceAccount() && strings.Replace(target, "@", "-", 1) == public:
		default:
			return haikuVersion{}, "", false
		}
	}
	provider := target
	switch {
	case a.IsBedrock():
		provider, ok = ResolveBedrockModelID(a, declared)
		if !ok || bedrockHaikuID.FindStringSubmatch(provider) == nil {
			return haikuVersion{}, "", false
		}
	case a.IsVertexServiceAccount():
		provider = normalizeVertexAnthropicModelID(claude.NormalizeModelID(target))
	}
	return version, provider, true
}

// Explicit mapping targets and per-account synced inventory are evidence
// of a version. A family wildcard or the global default catalogue is not.
func (p *haikuSelection) choose(ctx context.Context, account *Account) (haikuVersion, string) {
	if !haikuMessagesPrincipal(account) || (p.accountID != 0 && account.ID != p.accountID) ||
		(ctx.Value(haikuThreadRequiredKey{}) == true && !haikuNativeMessages(account)) {
		return haikuVersion{}, ""
	}
	if p.groupID != 0 && !slices.Contains(account.GroupIDs, p.groupID) &&
		!slices.ContainsFunc(account.AccountGroups, func(ag AccountGroup) bool { return ag.GroupID == p.groupID }) {
		return haikuVersion{}, ""
	}
	var best, available haikuVersion
	var bestProvider, availableProvider string
	consider := func(declared string) {
		version, provider, ok := haikuCandidate(account, declared)
		if !ok || (p.provider != "" && provider != p.provider) || (p.model != "" && version.id != p.model) || (p.allowed != nil && !p.allowed(version.id)) {
			return
		}
		if p.channel != nil {
			restrictedID := version.id
			if p.channel.channel.BillingModelSource == BillingModelSourceUpstream {
				restrictedID = provider
			}
			if checkRestricted(p.channel, p.groupID, restrictedID) {
				return
			}
		}
		if version.newerThan(best) || (version == best && provider > bestProvider) {
			best, bestProvider = version, provider
		}
		if (version.newerThan(available) || (version == available && provider > availableProvider)) &&
			account.GetModelRateLimitRemainingTimeWithContext(ctx, version.id) == 0 && account.GetModelRateLimitRemainingTimeWithContext(ctx, provider) == 0 {
			available, availableProvider = version, provider
		}
	}
	mapping := account.GetModelMapping()
	for alias, id := range mapping {
		if alias != "" && !strings.Contains(alias, "*") {
			consider(id)
		}
	}
	if snapshot := account.GetUpstreamModelMetadataSnapshot(); snapshot != nil {
		for id := range snapshot.Models {
			if len(mapping) == 0 || mappingSupportsRequestedModel(mapping, id) {
				consider(id)
			}
		}
	}
	if available.id != "" {
		return available, availableProvider
	}
	return best, bestProvider
}
func (p *haikuSelection) accountModel(ctx context.Context, account *Account) string {
	model, _ := p.choose(ctx, account)
	return model.id
}

func (s *GatewayService) HaikuSubagentInboundModelRestricted(ctx context.Context, groupID *int64, requested string) bool {
	return s.checkChannelPricingRestriction(ctx, groupID, requested)
}

// SelectHaikuSubagentAccount runs the normal load, quota, priority, sticky and
// concurrency scheduler with an account-specific model. For a continuation
// the caller must provide the original account and concrete model together.
func (s *GatewayService) SelectHaikuSubagentAccount(ctx context.Context, groupID *int64, sessionHash string, excludedIDs map[int64]struct{}, metadataUserID string, userID, requiredAccountID int64, requiredModel string, allowed func(string) bool) (*AccountSelectionResult, string, error) {
	if groupID == nil || (requiredAccountID == 0) != (requiredModel == "") {
		return nil, "", ErrNoAvailableAccounts
	}
	group, effectiveID, err := s.resolveGatewayGroup(ctx, groupID)
	if err != nil {
		return nil, "", err
	}
	if group == nil || group.Platform != PlatformAnthropic || !group.ClaudeSubagentRoutingEnabled || effectiveID == nil || *effectiveID != *groupID {
		return nil, "", ErrNoAvailableAccounts
	}
	// Load the group's channel once. A failed lookup must not open the route.
	var channel *channelLookup
	if s.channelService != nil {
		channel, err = s.channelService.lookupGroupChannel(ctx, *groupID)
		if err != nil {
			return nil, "", err
		}
	}
	policy := &haikuSelection{groupID: *groupID, accountID: requiredAccountID, model: requiredModel, allowed: allowed, channel: channel}
	if group.ModelRoutingEnabled && len(group.ModelRouting) > 0 {
		accounts, _, err := s.listSchedulableAccounts(ctx, groupID, PlatformAnthropic, false)
		if err != nil {
			return nil, "", err
		}
		for i := range accounts {
			account := &accounts[i]
			model := policy.accountModel(ctx, account)
			if model == "" {
				continue
			}
			ids := group.GetRoutingAccountIDs(model)
			if len(ids) == 0 {
				ids = group.GetRoutingAccountIDs(haikuSchedulingFamily)
			}
			if slices.Contains(ids, account.ID) {
				policy.preferred = append(policy.preferred, account.ID)
			}
		}
	}
	ctx = context.WithValue(s.withGroupContext(ctx, group), haikuSelectionKey{}, policy)
	excluded := make(map[int64]struct{}, len(excludedIDs))
	for id := range excludedIDs {
		excluded[id] = struct{}{}
	}
	for {
		result, err := s.SelectAccountWithLoadAwareness(ctx, groupID, sessionHash, haikuSchedulingFamily, excluded, metadataUserID, userID)
		if err != nil {
			return nil, "", err
		}
		version, provider := policy.choose(ctx, result.Account)
		if version.id != "" && result.Account.IsSchedulableForModelWithContext(ctx, version.id) && result.Account.IsSchedulableForModelWithContext(ctx, provider) {
			result.HaikuProviderModel = provider
			return result, version.id, nil
		}
		// Hydration may see an account update after selection. Release any
		// slot before retrying with another eligible account.
		if result.ReleaseFunc != nil {
			result.ReleaseFunc()
		}
		excluded[result.Account.ID] = struct{}{}
	}
}

// ValidateHaikuSubagentEnvelope prevents first-key and last-key JSON parsers
// from routing, reserving or continuing different operations.
func ValidateHaikuSubagentEnvelope(body []byte) error {
	root := gjson.ParseBytes(body)
	if err := checkHaikuRoutingKeys(root, "model", "system", "thread", "fallbacks"); err != nil {
		return err
	}
	if err := checkHaikuRoutingKeys(root.Get("thread"), "type", "previous_message_id"); err != nil {
		return err
	}
	return checkHaikuRoutingKeys(root.Get("system.0"), "type", "text")
}

func checkHaikuRoutingKeys(object gjson.Result, keys ...string) error {
	if !object.IsObject() {
		return nil
	}
	seen := make(map[string]bool, len(keys))
	var err error
	object.ForEach(func(key, _ gjson.Result) bool {
		for _, field := range keys {
			if strings.EqualFold(key.Str, field) {
				if field != key.Str || seen[field] {
					err = fmt.Errorf("ambiguous subagent routing field %s", field)
					return false
				}
				seen[field] = true
				break
			}
		}
		return true
	})
	return err
}

func PrepareHaikuSubagentAttempt(parsed *ParsedRequest, account *Account, model, provider string) (*ParsedRequest, error) {
	if parsed == nil || model == "" || provider == "" {
		return nil, ErrNoAvailableAccounts
	}
	ctx := context.Background()
	body := parsed.Body.Bytes()
	thread := gjson.GetBytes(body, "thread")
	if thread.Exists() && thread.Type != gjson.Null {
		ctx = WithHaikuMessageThread(ctx)
	}
	pin := haikuSelection{groupID: derefGroupID(parsed.GroupID), model: model, provider: provider}
	version, confirmed := pin.choose(ctx, account)
	if version.id != model || confirmed != provider || !account.IsSchedulableForModel(model) || !account.IsSchedulableForModel(provider) {
		return nil, ErrNoAvailableAccounts
	}
	// The handler authenticates unmarked continuations against their key-scoped binding.
	if ObserveClaudeAttribution(body, "").Subagent != "true" && !(thread.Get("type").Str == "continue" && thread.Get("previous_message_id").Str != "" && !gjson.GetBytes(body, "system").Exists()) {
		return nil, fmt.Errorf("missing subagent marker or thread continuation")
	}
	body = ReplaceModelInBody(body, model)
	var err error
	if gjson.GetBytes(body, "fallbacks").Exists() {
		body, err = sjson.DeleteBytes(body, "fallbacks")
		if err != nil {
			return nil, err
		}
	}
	attempt, err := parsed.CloneForBody(body)
	if err != nil {
		return nil, err
	}
	attempt.haikuSubagentModel = model
	attempt.haikuProviderModel = provider
	attempt.haikuSubagentAccountID = account.ID
	return attempt, nil
}

type haikuForwardKey struct{}
type preserveClaudeAttributionKey struct{}

func finishClaudeWireBody(ctx context.Context, body []byte) ([]byte, error) {
	// Existing billing metadata must reflect the final request body regardless
	// of whether the group routes subagents to Haiku. Keep unrelated Messages
	// requests unchanged when they have no billing block and haven't opted in.
	if ctx.Value(preserveClaudeAttributionKey{}) != true && !hasClaudeBillingAttribution(body) {
		return body, nil
	}
	return finalizeClaudeClientAttribution(body)
}

// Only Messages protocol headers should identify the transformed API request.
// Account auth, proxy and public protocol betas keep their normal semantics.
func applyHaikuGatewayHeaders(h http.Header, beta string) {
	for key := range h {
		lower := strings.ToLower(key)
		if strings.HasPrefix(lower, "x-stainless-") || strings.HasPrefix(lower, "x-claude-code-") || lower == "x-app" || lower == "x-anthropic-billing-header" {
			delete(h, key)
		}
	}
	setHeaderRaw(h, "user-agent", "Sub2API")
	deleteHeaderAllForms(h, "anthropic-beta")
	if beta != "" {
		setHeaderRaw(h, "anthropic-beta", beta)
	}
}

func haikuGatewayBeta(beta string) string {
	return stripBetaTokensWithSet(beta, map[string]struct{}{claude.BetaClaudeCode: {}, claude.BetaOAuth: {}})
}
