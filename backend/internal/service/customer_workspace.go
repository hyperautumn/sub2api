package service

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	pkgerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	CustomerWorkspaceInherit = "inherit"
	CustomerWorkspaceRatio   = "ratio"
	CustomerWorkspaceManual  = "manual"
)

type CustomerWorkspaceLimits struct {
	RPM         int64   `json:"rpm"`
	TPM         int64   `json:"tpm"`
	Concurrency int64   `json:"concurrency"`
	FiveHour    float64 `json:"spend_5h"`
	Day         float64 `json:"spend_day"`
	Month       float64 `json:"spend_month"`
}

func (l CustomerWorkspaceLimits) HasSpend() bool { return l.FiveHour > 0 || l.Day > 0 || l.Month > 0 }

type CustomerWorkspaceRule struct {
	Limits   CustomerWorkspaceLimits `json:"limits"`
	Discount *float64                `json:"discount,omitempty"`
}

type CustomerWorkspacePolicy struct {
	Limits        CustomerWorkspaceLimits          `json:"limits"`
	Models        map[string]CustomerWorkspaceRule `json:"models,omitempty"`
	AllowedModels []string                         `json:"allowed_models,omitempty"`
	Discount      *float64                         `json:"discount,omitempty"`
}

type CustomerWorkspaceKeyPolicy struct {
	Mode          string                             `json:"mode"`
	Ratio         float64                            `json:"ratio,omitempty"`
	Limits        CustomerWorkspaceLimits            `json:"limits"`
	Models        map[string]CustomerWorkspaceLimits `json:"models,omitempty"`
	AllowedModels []string                           `json:"allowed_models,omitempty"`
}

type CustomerWorkspaceScope struct {
	Name   string                  `json:"scope"`
	Model  string                  `json:"model,omitempty"`
	KeyID  int64                   `json:"key_id,omitempty"`
	Limits CustomerWorkspaceLimits `json:"limits"`
}

type CustomerWorkspaceMeter struct {
	Scope CustomerWorkspaceScope  `json:"scope"`
	Used  CustomerWorkspaceLimits `json:"used"`
}

type CustomerWorkspaceAdmission struct {
	UserID int64
	KeyID  int64
	Model  string
	Scopes []CustomerWorkspaceScope
	Tokens int64
	Cost   float64
}

type CustomerWorkspaceRepository interface {
	LoadCustomerWorkspace(context.Context, int64, int64) (*CustomerWorkspacePolicy, *CustomerWorkspaceKeyPolicy, error)
	SaveCustomerWorkspace(context.Context, int64, CustomerWorkspacePolicy, string) error
	SaveCustomerWorkspaceKey(context.Context, int64, int64, CustomerWorkspaceKeyPolicy) error
	CustomerWorkspaceMeters(context.Context, int64, []CustomerWorkspaceScope) ([]CustomerWorkspaceMeter, error)
	AdmitCustomerWorkspace(context.Context, CustomerWorkspaceAdmission) (int64, error)
	RenewCustomerWorkspace(context.Context, int64) error
	ReleaseCustomerWorkspace(context.Context, int64) error
	DiscardCustomerWorkspaceAttempt(context.Context, int64) error
}

func (s *APIKeyService) CustomerWorkspace() CustomerWorkspaceRepository {
	if s == nil {
		return nil
	}
	store, _ := s.apiKeyRepo.(CustomerWorkspaceRepository)
	return store
}

func CustomerWorkspaceModel(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}

func validateWorkspaceModel(model string) bool {
	if model == "" || len(model) > 160 || model != CustomerWorkspaceModel(model) {
		return false
	}
	for i, c := range model {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && strings.ContainsRune("._:/+@-", c) {
			continue
		}
		return false
	}
	return true
}

func validateWorkspaceModels(models []string) bool {
	if len(models) > 300 {
		return false
	}
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		if !validateWorkspaceModel(model) || seen[model] {
			return false
		}
		seen[model] = true
	}
	return true
}

func validWorkspaceMoney(n float64) bool     { return n >= 0 && n <= 1e8 }
func validWorkspaceDiscount(d *float64) bool { return d == nil || (*d >= 0 && *d <= 1) }

func (l CustomerWorkspaceLimits) valid(native bool) bool {
	return l.RPM >= 0 && l.RPM <= 1e7 && l.TPM >= 0 && l.TPM <= 1e10 &&
		l.Concurrency >= 0 && l.Concurrency <= 1e6 &&
		validWorkspaceMoney(l.FiveHour) && validWorkspaceMoney(l.Day) && validWorkspaceMoney(l.Month) &&
		(!native || (l.RPM == 0 && l.Concurrency == 0))
}

func (p CustomerWorkspacePolicy) Validate() error {
	if p.Limits.valid(true) && validWorkspaceDiscount(p.Discount) && validateWorkspaceModels(p.AllowedModels) && len(p.Models) <= 300 {
		for model, rule := range p.Models {
			if !validateWorkspaceModel(model) || !rule.Limits.valid(false) || !validWorkspaceDiscount(rule.Discount) {
				return ErrCustomerWorkspacePolicy
			}
		}
		return nil
	}
	return ErrCustomerWorkspacePolicy
}

func (p CustomerWorkspaceKeyPolicy) Validate() error {
	if !validateWorkspaceModels(p.AllowedModels) || !p.Limits.valid(false) || len(p.Models) > 300 {
		return ErrCustomerWorkspacePolicy
	}
	switch p.Mode {
	case CustomerWorkspaceRatio:
		if !(p.Ratio > 0 && p.Ratio <= 1) {
			return ErrCustomerWorkspacePolicy
		}
	case CustomerWorkspaceInherit, CustomerWorkspaceManual:
		if p.Ratio != 0 {
			return ErrCustomerWorkspacePolicy
		}
	default:
		return ErrCustomerWorkspacePolicy
	}
	for model, limits := range p.Models {
		if !validateWorkspaceModel(model) || !limits.valid(false) {
			return ErrCustomerWorkspacePolicy
		}
	}
	return nil
}

var ErrCustomerWorkspacePolicy = pkgerrors.BadRequest("CUSTOMER_POLICY_INVALID", "Invalid customer workspace policy")
var ErrCustomerWorkspaceModel = pkgerrors.NotFound("CUSTOMER_MODEL_NOT_ALLOWED", "This model is outside the customer or API key model allowlist")
var ErrCustomerWorkspaceTransport = pkgerrors.New(422, "CUSTOMER_POLICY_UNSUPPORTED", "This operation cannot apply the configured customer limits or discount")

func (p *CustomerWorkspacePolicy) Allows(model string) bool {
	return p == nil || workspaceAllows(p.AllowedModels, model)
}
func (p *CustomerWorkspaceKeyPolicy) Allows(model string) bool {
	return p == nil || workspaceAllows(p.AllowedModels, model)
}
func workspaceAllows(allowed []string, model string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, id := range allowed {
		if id == CustomerWorkspaceModel(model) {
			return true
		}
	}
	return false
}

func (p *CustomerWorkspacePolicy) DiscountFor(model string) *float64 {
	if p == nil {
		return nil
	}
	if rule := p.Models[CustomerWorkspaceModel(model)]; rule.Discount != nil {
		return rule.Discount
	}
	return p.Discount
}

func (p *CustomerWorkspacePolicy) RequiresAdmission() bool {
	if p == nil {
		return false
	}
	if p.Discount != nil || p.Limits != (CustomerWorkspaceLimits{}) || len(p.AllowedModels) > 0 {
		return true
	}
	for _, rule := range p.Models {
		if rule.Discount != nil || rule.Limits != (CustomerWorkspaceLimits{}) {
			return true
		}
	}
	return false
}

func (p *CustomerWorkspaceKeyPolicy) RequiresAdmission() bool {
	return p != nil && (p.Mode == CustomerWorkspaceRatio || (p.Mode == CustomerWorkspaceManual &&
		(p.Limits != (CustomerWorkspaceLimits{}) || len(p.Models) > 0)) || len(p.AllowedModels) > 0)
}

func workspaceChildLimits(parent, manual CustomerWorkspaceLimits, ratio float64) CustomerWorkspaceLimits {
	count := func(p, m int64) int64 {
		if ratio > 0 && p > 0 {
			return int64(math.Max(1, math.Floor(float64(p)*ratio+1e-8)))
		}
		if m > 0 && p > 0 {
			return min(p, m)
		}
		return m
	}
	money := func(p, m float64) float64 {
		if ratio > 0 && p > 0 {
			return math.Min(p, math.Max(.01, math.Floor(p*ratio*100+1e-8)/100))
		}
		if m > 0 && p > 0 {
			return min(p, m)
		}
		return m
	}
	return CustomerWorkspaceLimits{
		RPM: count(parent.RPM, manual.RPM), TPM: count(parent.TPM, manual.TPM),
		Concurrency: count(parent.Concurrency, manual.Concurrency),
		FiveHour:    money(parent.FiveHour, manual.FiveHour), Day: money(parent.Day, manual.Day), Month: money(parent.Month, manual.Month),
	}
}

func CustomerWorkspaceScopes(user *User, keyID int64, model string, p *CustomerWorkspacePolicy, k *CustomerWorkspaceKeyPolicy) []CustomerWorkspaceScope {
	var total, perModel CustomerWorkspaceLimits
	if p != nil {
		total, perModel = p.Limits, p.Models[model].Limits
	}
	scopes := make([]CustomerWorkspaceScope, 0, 4)
	add := func(name, modelID string, id int64, limits CustomerWorkspaceLimits) {
		if limits != (CustomerWorkspaceLimits{}) {
			scopes = append(scopes, CustomerWorkspaceScope{Name: name, Model: modelID, KeyID: id, Limits: limits})
		}
	}
	add("customer", "", 0, total)
	if model != "" {
		add("customer_model", model, 0, perModel)
	}
	if k == nil {
		return scopes
	}
	total.RPM, total.Concurrency = int64(user.RPMLimit), int64(user.Concurrency)
	// Model inherits the customer aggregate where a per-model cap is absent.
	modelCap := func(a, b int64) int64 {
		if a == 0 {
			return b
		}
		if b == 0 {
			return a
		}
		return min(a, b)
	}
	moneyCap := func(a, b float64) float64 {
		if a == 0 {
			return b
		}
		if b == 0 {
			return a
		}
		return min(a, b)
	}
	parentModel := CustomerWorkspaceLimits{
		RPM: modelCap(total.RPM, perModel.RPM), TPM: modelCap(total.TPM, perModel.TPM),
		Concurrency: modelCap(total.Concurrency, perModel.Concurrency),
		FiveHour:    moneyCap(total.FiveHour, perModel.FiveHour), Day: moneyCap(total.Day, perModel.Day), Month: moneyCap(total.Month, perModel.Month),
	}
	switch k.Mode {
	case CustomerWorkspaceRatio:
		add("key", "", keyID, workspaceChildLimits(total, CustomerWorkspaceLimits{}, k.Ratio))
		if model != "" && perModel != (CustomerWorkspaceLimits{}) {
			add("key_model", model, keyID, workspaceChildLimits(perModel, CustomerWorkspaceLimits{}, k.Ratio))
		}
	case CustomerWorkspaceManual:
		add("key", "", keyID, workspaceChildLimits(total, k.Limits, 0))
		if model != "" {
			add("key_model", model, keyID, workspaceChildLimits(parentModel, k.Models[model], 0))
		}
	}
	return scopes
}

type customerWorkspaceRepoContext struct{}
type customerWorkspaceRequestContext struct{}

func WithCustomerWorkspaceRepository(ctx context.Context, repo CustomerWorkspaceRepository) context.Context {
	if repo == nil {
		return ctx
	}
	return context.WithValue(ctx, customerWorkspaceRepoContext{}, repo)
}

func CustomerWorkspaceRepositoryFromContext(ctx context.Context) CustomerWorkspaceRepository {
	if ctx == nil {
		return nil
	}
	repo, _ := ctx.Value(customerWorkspaceRepoContext{}).(CustomerWorkspaceRepository)
	return repo
}

type CustomerWorkspaceRequest struct {
	Discount      *float64
	reservationID int64
	mu            sync.Mutex
	refs          int
	keep          bool
	repo          CustomerWorkspaceRepository
	stop          chan struct{}
}

func WithCustomerWorkspaceRequest(ctx context.Context, request *CustomerWorkspaceRequest) context.Context {
	if request == nil {
		return ctx
	}
	return context.WithValue(ctx, customerWorkspaceRequestContext{}, request)
}

func CustomerWorkspaceRequestFromContext(ctx context.Context) *CustomerWorkspaceRequest {
	if ctx == nil {
		return nil
	}
	request, _ := ctx.Value(customerWorkspaceRequestContext{}).(*CustomerWorkspaceRequest)
	return request
}

func NewCustomerWorkspaceRequest(repo CustomerWorkspaceRepository, id int64, discount *float64) *CustomerWorkspaceRequest {
	if id == 0 && discount == nil {
		return nil
	}
	r := &CustomerWorkspaceRequest{Discount: discount, reservationID: id, refs: 1, repo: repo, stop: make(chan struct{})}
	if id != 0 {
		go r.renew()
	}
	return r
}

func (r *CustomerWorkspaceRequest) renew() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			_ = r.repo.RenewCustomerWorkspace(ctx, r.reservationID)
			cancel()
		}
	}
}

func (r *CustomerWorkspaceRequest) HoldBilling() func() {
	if r == nil || r.reservationID == 0 {
		return func() {}
	}
	r.mu.Lock()
	r.refs++
	r.keep = true
	r.mu.Unlock()
	return sync.OnceFunc(r.release)
}

// DiscardFailedAttempt also releases the RPM count for an internal retry. A
// terminal client request still uses HandlerDone and keeps its normal count.
func (r *CustomerWorkspaceRequest) DiscardFailedAttempt(ctx context.Context) error {
	if r == nil || r.reservationID == 0 {
		return nil
	}
	return r.repo.DiscardCustomerWorkspaceAttempt(ctx, r.reservationID)
}

func (r *CustomerWorkspaceRequest) HandlerDone() {
	if r != nil && r.reservationID != 0 {
		r.release()
	}
}

func (r *CustomerWorkspaceRequest) release() {
	r.mu.Lock()
	r.refs--
	if r.refs != 0 {
		r.mu.Unlock()
		return
	}
	close(r.stop)
	keep := r.keep
	r.mu.Unlock()
	// If a billing task failed to commit, retain the estimate until it naturally
	// ages out instead of reopening quota for potentially consumed usage.
	if !keep {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = r.repo.ReleaseCustomerWorkspace(ctx, r.reservationID)
	}
}

func CustomerWorkspaceLimitError(scope, metric string, reset time.Time) error {
	err := pkgerrors.TooManyRequests("CUSTOMER_WORKSPACE_LIMIT", fmt.Sprintf("%s %s limit exceeded", scope, metric))
	if !reset.IsZero() {
		return withWindowResetsMetadata(err, reset.UTC())
	}
	return err
}

func (s *APIKeyService) CustomerWorkspaceUser(ctx context.Context, id int64) (*User, error) {
	user, err := s.userRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if user.IsAdmin() {
		return nil, ErrInsufficientPerms
	}
	return user, nil
}

type CustomerWorkspaceBillRow struct {
	ID                  int64     `json:"id"`
	KeyID               int64     `json:"api_key_id"`
	KeyName             string    `json:"key_name"`
	RequestID           string    `json:"request_id"`
	Model               string    `json:"model"`
	InputTokens         int64     `json:"input_tokens"`
	OutputTokens        int64     `json:"output_tokens"`
	CacheCreationTokens int64     `json:"cache_creation_tokens"`
	CacheReadTokens     int64     `json:"cache_read_tokens"`
	BaseCost            float64   `json:"base_cost"`
	Charged             float64   `json:"charged"`
	Discount            *float64  `json:"discount,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
}

type CustomerWorkspaceBillTotal struct {
	KeyID               int64   `json:"api_key_id"`
	KeyName             string  `json:"key_name"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	BaseCost            float64 `json:"base_cost"`
	Charged             float64 `json:"charged"`
}

type CustomerWorkspaceBill struct {
	Rows  []CustomerWorkspaceBillRow   `json:"rows"`
	ByKey []CustomerWorkspaceBillTotal `json:"by_key,omitempty"`
	Total int64                        `json:"total"`
}

type CustomerWorkspaceBillingReader interface {
	ReadCustomerWorkspaceBilling(ctx context.Context, user, key int64, start, end time.Time, limit, offset int, summary bool) (CustomerWorkspaceBill, error)
}
