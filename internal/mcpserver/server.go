// Package mcpserver is the seam around the MCP SDK (architecture section 5, rule 2: only
// mcpserver and transport import github.com/modelcontextprotocol/go-sdk). It registers the
// enabled catalog tools, maps errs.Error to CallToolResult, and offers the handler port for
// "need input" confirmations (MRTR for 2026-07-28 clients, form elicitation for 2025-11-25
// clients).
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/adlibrary"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/oembed"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// Era names of the two supported protocol versions, as negotiated per session.
const (
	EraModern = "2026-07-28"
	EraLegacy = "2025-11-25"
)

// Form asks the human one question. Schema is a flat JSON schema object (type object,
// primitive properties) of the fields to fill in. When URL is non-empty, the server emits
// a URL-mode elicitation instead of a form-mode elicitation.
type Form struct {
	Message       string
	Schema        map[string]any
	URL           string
	ElicitationID string
}

// Responses is the human's answer to a Form, as seen by the handler on the next round.
// Action is "accept", "decline" or "cancel". Content holds the submitted fields on accept.
type Responses struct {
	Action  string
	Content map[string]any
}

// Call is one round of one tool invocation.
type Call struct {
	// Tool is the tool name.
	Tool string
	// Args is the raw JSON arguments object.
	Args json.RawMessage
	// Era is the protocol version the caller negotiated (EraModern or EraLegacy).
	Era string
	// Responses is nil on the first round and holds the human's answer on the next round.
	Responses *Responses
	// State is the state echoed from the previous NeedInput ("" on the first round).
	State string
}

// Reply is the outcome of one round: a Result or a NeedInput.
type Reply interface{ isReply() }

// Result completes the call. Structured becomes structuredContent, Text the text content.
type Result struct {
	Text       string
	Structured any
}

// NeedInput asks the human a question and carries State back on the next round.
type NeedInput struct {
	Form  Form
	State string
}

func (Result) isReply()    {}
func (NeedInput) isReply() {}

// Handler runs one round of a tool. A returned *errs.Error (or any error wrapping one)
// becomes a CallToolResult with isError and the errs wire form; other errors become
// code internal.
type Handler func(ctx context.Context, call Call) (Reply, error)

// Options configure a Server.
type Options struct {
	// Version and Commit are reported by server_diagnostics.
	Version string
	Commit  string
	// Config supplies mode, toolsets and readonly.
	Config config.Config

	// Optional Wave 1 dependencies. When all service dependencies are nil, Server runs
	// in Wave 0 compatibility mode (registering only server_diagnostics).
	Clock            clock.Clock
	DB               *store.DB
	Accounts         *accounts.Registry
	Connector        *accounts.Connector
	Threads          threads.ThreadsAPI
	Ops              *ops.Service
	Gate             *confirm.Gate
	Codes            *confirm.Codes
	Quota            *quota.Ledger
	Audit            *audit.Log
	ToolCodeEnabled  bool
	DefaultPrincipal string
	PrincipalFromCtx func(context.Context) string
	Stderr           io.Writer
	Logger           *slog.Logger

	// Optional Wave 2 dependencies. When any Wave 2 dependency is set, Server registers
	// all Phase-1 catalog tools and the quota resource.
	Stager     *media.Stager
	Guard      *quota.Guard
	Breaker    *quota.Breaker
	Executor   *publish.Executor
	Reconciler *publish.Reconciler

	// Optional Wave 3 dependencies.
	PublicURL  string
	LinkIssuer *confirm.LinkIssuer
	StateCodec *confirm.StateCodec
	Jobs       jobs.Enqueuer
	Metrics    obs.Metrics

	// Optional Wave 7C brand-voice directory (<config_dir>/voices).
	// Ignored when Config.Mode == "remote".
	VoicesDir string

	// Optional Wave 8B context economics, policy, and direct local video upload options.
	DryRun          bool
	DisabledActions []string
	RuploadClient   *instagram.RuploadClient

	// Optional Wave 9 opt-in flags (mirrored with Config.EnableMCPUI and Config.IGDM.AutoDMEnabled).
	EnableMCPUI     bool
	IGAutoDMEnabled bool

	// Optional Wave 10 dependencies (ffmpeg media prep and Meta oEmbed lookup).
	Transcoder transcode.Transcoder
	OEmbed     oembed.Client

	// Optional Wave 11 dependencies (multi-step IG DM CRM, Ad Library, and Intel v1.5).
	CRM        CRMService
	AdLibrary  adlibrary.Client
	Vault      *secrets.Vault
	IntelUsage *intel.UsageTracker

	// Optional Wave 12 dependencies (BYOK enrichment, media-kit.yaml config dir, PDF renderer).
	IntelBYOK   intel.EnrichmentProvider
	ConfigDir   string
	PDFRenderer pdf.Renderer
}

// Stats is a snapshot of server-wide counters.
type Stats struct {
	// Sessions is the number of live SDK sessions. Stateless requests hold a session only
	// while they run, so with only stateless clients connected it settles at zero.
	Sessions int
}

type disabledTool struct {
	entry  tools.Entry
	reason string
	hint   string
	code   errs.Code
}

type callMetaKey struct{}

type callMeta struct {
	era               string
	caps              confirm.Caps
	hasURLElicitation bool
	transport         confirm.Transport
	principal         string
}

func withCallMeta(ctx context.Context, m callMeta) context.Context {
	return context.WithValue(ctx, callMetaKey{}, m)
}

func callMetaFrom(ctx context.Context) callMeta {
	if v, ok := ctx.Value(callMetaKey{}).(callMeta); ok {
		return v
	}
	return callMeta{
		transport: confirm.TransportStdio,
		principal: "local",
	}
}

// Server is the MCP server: the enabled catalog plus any extra tools and resources.
type Server struct {
	opts              Options
	effectiveToolsets []string
	dryRun            bool
	policyDisabled    map[string]bool
	disabledActions   []string
	sdk               *mcp.Server

	mu          sync.RWMutex
	disabled    map[string]disabledTool
	pendingMeta map[string]confirm.OpMeta
}

var _ domain.Notifier = (*Server)(nil)

var defaultToolsets = []string{
	"accounts",
	"media",
	"ops",
	"threads.read",
	"threads.write",
}

func hasWave1Deps(opts Options) bool {
	return opts.Accounts != nil ||
		opts.Connector != nil ||
		opts.Threads != nil ||
		opts.Ops != nil ||
		opts.Gate != nil ||
		opts.Codes != nil ||
		opts.Quota != nil ||
		opts.Audit != nil
}

func hasWave2Deps(opts Options) bool {
	return opts.Stager != nil ||
		opts.Guard != nil ||
		opts.Breaker != nil ||
		opts.Executor != nil ||
		opts.Reconciler != nil
}

func hasWave3Deps(opts Options) bool {
	return opts.PublicURL != "" ||
		opts.LinkIssuer != nil ||
		opts.StateCodec != nil ||
		opts.Jobs != nil ||
		opts.Metrics != nil
}

// New builds a Server with the enabled catalog tools and Wave 1/Wave 2/Wave 3 resources. An unknown
// toolset in opts.Config.Toolsets is a *config.KeyError.
func New(opts Options) (*Server, error) {
	if strings.TrimSpace(opts.Config.Tools) == "read" {
		opts.Config.ReadOnly = true
	}
	dryRun := opts.DryRun || opts.Config.DryRun
	opts.DryRun = dryRun
	opts.Config.DryRun = dryRun

	enableMCPUI := opts.EnableMCPUI || opts.Config.EnableMCPUI
	opts.EnableMCPUI = enableMCPUI
	opts.Config.EnableMCPUI = enableMCPUI

	autoDMEnabled := opts.IGAutoDMEnabled || opts.Config.IGDM.AutoDMEnabled
	opts.IGAutoDMEnabled = autoDMEnabled
	opts.Config.IGDM.AutoDMEnabled = autoDMEnabled

	mergedDisabled := make([]string, 0, len(opts.DisabledActions)+len(opts.Config.Policy.DisabledActions))
	mergedDisabled = append(mergedDisabled, opts.Config.Policy.DisabledActions...)
	mergedDisabled = append(mergedDisabled, opts.DisabledActions...)
	_, policyDisabled := tools.FilterDisabled(nil, mergedDisabled)
	var normalizedDisabled []string
	if len(policyDisabled) > 0 {
		normalizedDisabled = make([]string, 0, len(policyDisabled))
		for name := range policyDisabled {
			normalizedDisabled = append(normalizedDisabled, name)
		}
		sort.Strings(normalizedDisabled)
	}
	opts.DisabledActions = normalizedDisabled
	opts.Config.Policy.DisabledActions = normalizedDisabled

	if _, err := tools.Enabled(tools.Registry(), opts.Config); err != nil {
		return nil, err
	}

	for _, w := range opts.Config.Warnings() {
		if opts.Stderr != nil {
			_, _ = fmt.Fprintf(opts.Stderr, "warning: %s\n", w)
		}
		if opts.Logger != nil {
			opts.Logger.Warn(w)
		}
	}

	eff, err := computeEffectiveToolsets(opts.Config)
	if err != nil {
		return nil, err
	}
	if opts.Config.Mode == "" {
		opts.Config.Mode = "local"
	}
	if opts.Executor != nil {
		if opts.RuploadClient != nil {
			opts.Executor.WithRuploadClient(opts.RuploadClient)
		}
		if opts.Config.Mode == "remote" {
			opts.Executor.WithRemoteMode(true)
		}
	}

	wave2 := hasWave2Deps(opts) || hasWave3Deps(opts)
	wave1 := hasWave1Deps(opts) || wave2

	impl := &mcp.Implementation{
		Name:    "threads-instagram-mcp",
		Version: opts.Version,
	}

	var sdkOpts *mcp.ServerOptions
	if wave1 || opts.Logger != nil || opts.DB != nil {
		sdkOpts = &mcp.ServerOptions{
			Logger: opts.Logger,
		}
		if opts.Accounts != nil || opts.Ops != nil || opts.Guard != nil || opts.Quota != nil || opts.DB != nil {
			sdkOpts.SubscribeHandler = func(context.Context, *mcp.SubscribeRequest) error {
				return nil
			}
			sdkOpts.UnsubscribeHandler = func(context.Context, *mcp.UnsubscribeRequest) error {
				return nil
			}
		}
	}
	sdkSrv := mcp.NewServer(impl, sdkOpts)

	s := &Server{
		opts:              opts,
		effectiveToolsets: eff,
		dryRun:            dryRun,
		policyDisabled:    policyDisabled,
		disabledActions:   normalizedDisabled,
		sdk:               sdkSrv,
		disabled:          make(map[string]disabledTool),
		pendingMeta:       make(map[string]confirm.OpMeta),
	}

	sdkSrv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				if callReq, ok := req.(*mcp.CallToolRequest); ok && callReq.Params != nil {
					if dis, found := s.getDisabled(callReq.Params.Name); found {
						return disabledToolResult(dis), nil
					}
				}
			}
			return next(ctx, method, req)
		}
	})

	handlers := s.catalogHandlers(wave1, wave2)
	for _, entry := range tools.Catalog() {
		h, ok := handlers[entry.Name]
		if !ok {
			continue
		}
		if entry.Name == "server_diagnostics" && opts.Config.IGDM.Enabled {
			entry = withDiagWarningDocField(entry)
		}
		if err := s.AddTool(entry, h); err != nil {
			return nil, err
		}
	}

	// Register Wave 6 + Wave 7B + Wave 9 IG DM tools ONLY when --enable-ig-dm is set (STORY-20-02, FR-123 AC1, STORY-30-01).
	// When the flag is off, the tools are omitted from tools/list and calling them returns
	// tool_disabled with a hint naming --enable-ig-dm.
	dmHandlers := map[string]Handler{
		"ig_dm_list_threads": s.handleIGDMListThreads,
		"ig_dm_get_thread":   s.handleIGDMGetThread,
		"ig_dm_send":         s.handleIGDMSend,
		"ig_dm_set_profile":  s.handleIGDMSetProfile,
		"ig_private_reply":   s.handleIGPrivateReply,
	}
	for _, entry := range tools.IGDMCatalog() {
		if !opts.Config.IGDM.Enabled {
			s.mu.Lock()
			s.disabled[entry.Name] = disabledTool{
				entry:  entry,
				reason: "flag_disabled",
				hint:   "start the server with --enable-ig-dm",
			}
			s.mu.Unlock()
			continue
		}
		if h, ok := dmHandlers[entry.Name]; ok {
			if err := s.AddTool(entry, h); err != nil {
				return nil, err
			}
		}
	}

	// Register Wave 9 AutoDM tools ONLY behind DOUBLE OPT-IN: BOTH --enable-ig-dm AND --enable-ig-autodm (NFR-30-1).
	autoDMHandlers := map[string]Handler{
		"ig_autodm_rule_list": s.handleIGAutoDMRuleList,
		"ig_autodm_rule_set":  s.handleIGAutoDMRuleSet,
	}
	for _, entry := range tools.IGAutoDMCatalog() {
		if !opts.Config.IGDM.AutoDMActive() {
			s.mu.Lock()
			s.disabled[entry.Name] = disabledTool{
				entry:  entry,
				reason: "flag_disabled",
				hint:   "start the server with both --enable-ig-dm and --enable-ig-autodm",
			}
			s.mu.Unlock()
			continue
		}
		if h, ok := autoDMHandlers[entry.Name]; ok {
			if err := s.AddTool(entry, h); err != nil {
				return nil, err
			}
		}
	}

	// Register Wave 11 CRM DM flow & lead tools behind the same DOUBLE OPT-IN (--enable-ig-dm AND --enable-ig-autodm).
	if err := s.RegisterCRMTools(opts.CRM); err != nil {
		return nil, err
	}

	// Register Wave 12 BYOK external enrichment tool behind DOUBLE OPT-IN
	// (--enable-intel-byok + --intel-byok-ack + --enrichment-provider-url + --enrichment-provider-allow-hosts).
	byokHandlers := s.IntelBYOKHandlers(IntelBYOKDeps{Provider: opts.IntelBYOK})
	for _, entry := range tools.IntelBYOKTools() {
		if !opts.Config.IntelBYOK.Active() {
			s.mu.Lock()
			s.disabled[entry.Name] = disabledTool{
				entry:  entry,
				reason: "flag_disabled",
				hint:   "start the server with --enable-intel-byok, --intel-byok-ack, --enrichment-provider-url, and --enrichment-provider-allow-hosts",
			}
			s.mu.Unlock()
			continue
		}
		if h, ok := byokHandlers[entry.Name]; ok {
			if err := s.AddTool(entry, h); err != nil {
				return nil, err
			}
		}
	}

	s.registerResources()
	if opts.Config.EnableMCPUI {
		s.registerUIResources()
	}
	s.registerPrompts()
	RegisterPromptsV2(s.sdk)

	return s, nil
}

func withDiagWarningDocField(entry tools.Entry) tools.Entry {
	b, err := json.Marshal(entry.OutputSchema)
	if err != nil {
		return entry
	}
	var cloned map[string]any
	if err := json.Unmarshal(b, &cloned); err != nil {
		return entry
	}
	if props, ok := cloned["properties"].(map[string]any); ok {
		if warnings, ok := props["warnings"].(map[string]any); ok {
			if items, ok := warnings["items"].(map[string]any); ok {
				if itemProps, ok := items["properties"].(map[string]any); ok {
					itemProps["doc"] = map[string]any{"type": "string"}
				}
			}
		}
	}
	entry.OutputSchema = cloned
	return entry
}

func (s *Server) catalogHandlers(wave1, wave2 bool) map[string]Handler {
	m := map[string]Handler{
		"server_diagnostics": s.handleServerDiagnostics,
	}
	if !wave1 {
		return m
	}
	m["accounts_connect"] = s.handleAccountsConnect
	m["accounts_disconnect"] = s.handleAccountsDisconnect
	m["accounts_list"] = s.handleAccountsList
	m["accounts_set_default"] = s.handleAccountsSetDefault
	m["ig_business_discovery"] = s.handleIGBusinessDiscovery
	m["ig_delete_comment"] = s.handleIGDeleteComment
	m["ig_delete_media"] = s.handleIGDeleteMedia
	m["ig_get_hashtag_media"] = s.handleIGGetHashtagMedia
	m["ig_get_insights"] = s.handleIGGetInsights
	m["ig_get_media"] = s.handleIGGetMedia
	m["ig_get_quota"] = s.handleIGGetQuota
	m["ig_hide_comment"] = s.handleIGHideComment
	m["ig_list_collab_invites"] = s.handleIGListCollabInvites
	m["ig_list_comments"] = s.handleIGListComments
	m["ig_list_media"] = s.handleIGListMedia
	m["ig_list_mentions"] = s.handleIGListMentions
	m["ig_me"] = s.handleIGMe
	m["ig_publish"] = s.handleIGPublish
	m["ig_reply_comment"] = s.handleIGReplyComment
	m["ig_respond_collab_invite"] = s.handleIGRespondCollabInvite
	m["ig_search_audio"] = s.handleIGSearchAudio
	m["ig_search_hashtag"] = s.handleIGSearchHashtag
	m["ig_toggle_comments"] = s.handleIGToggleComments
	for name, h := range s.IGStoriesHandlers() {
		m[name] = h
	}
	m["operation_cancel"] = s.handleOperationCancel
	m["operation_confirm"] = s.handleOperationConfirm
	m["operation_get"] = s.handleOperationGet
	m["operations_list"] = s.handleOperationsList
	m["threads_get_insights"] = s.handleThreadsGetInsights
	m["threads_get_post"] = s.handleThreadsGetPost
	m["threads_list_mentions"] = s.handleThreadsListMentions
	m["threads_list_posts"] = s.handleThreadsListPosts
	m["threads_list_replies"] = s.handleThreadsListReplies
	m["threads_me"] = s.handleThreadsMe
	m["threads_search"] = s.handleThreadsSearch
	m["media_prepare_video"] = s.handleMediaPrepareVideo
	m["media_extract_cover"] = s.handleMediaExtractCover
	for name, h := range s.IntelHandlers() {
		m[name] = h
	}
	for name, h := range s.IntelV15Handlers(s.intelV15Deps()) {
		m[name] = h
	}
	if !wave2 {
		return m
	}
	m["analytics_best_time"] = s.handleAnalyticsBestTime
	m["analytics_growth_report"] = s.handleAnalyticsGrowthReport
	m["analytics_media_kit"] = s.handleAnalyticsMediaKit
	m["analytics_snapshot"] = s.handleAnalyticsSnapshot
	m["audit_query"] = s.handleAuditQuery
	m["draft_delete"] = s.handleDraftDelete
	m["draft_list"] = s.handleDraftList
	m["draft_promote"] = s.handleDraftPromote
	m["draft_save"] = s.handleDraftSave
	m["ig_batch_comment_actions"] = s.handleIGBatchCommentActions
	m["inbox_list"] = s.handleInboxList
	m["inbox_mark_handled"] = s.handleInboxMarkHandled
	m["media_list"] = s.handleMediaList
	m["media_release"] = s.handleMediaRelease
	m["media_stage"] = s.handleMediaStage
	m["threads_batch_reply_actions"] = s.handleThreadsBatchReplyActions
	m["threads_delete_post"] = s.handleThreadsDeletePost
	m["threads_get_quota"] = s.handleThreadsGetQuota
	m["threads_hide_reply"] = s.handleThreadsHideReply
	m["threads_list_pending_replies"] = s.handleThreadsListPendingReplies
	m["threads_lookup_profile"] = s.handleThreadsLookupProfile
	m["threads_post"] = s.handleThreadsPost
	m["threads_post_chain"] = s.handleThreadsPostChain
	m["threads_reply"] = s.handleThreadsReply
	m["threads_repost"] = s.handleThreadsRepost
	m["threads_review_pending_reply"] = s.handleThreadsReviewPendingReply
	m["threads_search_locations"] = s.handleThreadsSearchLocations
	m["threads_unhide_reply"] = s.handleThreadsUnhideReply
	return m
}

func (s *Server) rememberOpMeta(op domain.Operation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingMeta[op.ID] = confirm.OpMeta{
		ID:        op.ID,
		Digest:    op.PayloadDigest,
		Principal: op.PrincipalID,
		Preview:   op.PreviewText,
		ExpiresAt: op.ExpiresAt,
	}
}

func (s *Server) lookupOpMeta(ctx context.Context, principal, opID string) (confirm.OpMeta, bool) {
	s.mu.RLock()
	meta, ok := s.pendingMeta[opID]
	s.mu.RUnlock()
	if ok && meta.Principal == principal {
		return meta, true
	}
	if s.opts.DB != nil {
		op, err := s.opts.DB.Operations().Get(ctx, opID)
		if err == nil && op.PrincipalID == principal {
			return confirm.OpMeta{
				ID:        op.ID,
				Digest:    op.PayloadDigest,
				Principal: op.PrincipalID,
				Preview:   op.PreviewText,
				ExpiresAt: op.ExpiresAt,
			}, true
		}
	}
	return confirm.OpMeta{}, false
}

func (s *Server) forgetOpMeta(opID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pendingMeta, opID)
}

// SDK returns the underlying go-sdk server for transport wiring.
func (s *Server) SDK() *mcp.Server {
	return s.sdk
}

// AddTool registers an extra tool (used by tests and by later waves). The toolset and
// readonly filters apply to it like to any catalog tool: when filtered out it is absent from
// tools/list and a call returns tool_disabled.
func (s *Server) AddTool(e tools.Entry, h Handler) error {
	reason, err := s.disabledReason(e)
	if err != nil {
		return err
	}
	if reason != "" {
		dt := disabledTool{entry: e, reason: reason}
		if reason == "policy_disabled" {
			dt.code = errs.CodePolicyViolation
			dt.hint = fmt.Sprintf("Remove %s from policy.disabled_actions to enable this tool.", e.Name)
		}
		s.mu.Lock()
		s.disabled[e.Name] = dt
		s.mu.Unlock()
		return nil
	}

	s.mu.Lock()
	delete(s.disabled, e.Name)
	s.mu.Unlock()

	destr := e.Annotations.DestructiveHint
	openW := e.Annotations.OpenWorldHint
	tool := &mcp.Tool{
		Name:        e.Name,
		Description: e.Description,
		InputSchema: e.InputSchema,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    e.Annotations.ReadOnlyHint,
			DestructiveHint: &destr,
			IdempotentHint:  e.Annotations.IdempotentHint,
			OpenWorldHint:   &openW,
		},
	}
	if e.OutputSchema != nil {
		tool.OutputSchema = e.OutputSchema
	}

	s.sdk.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		era := requestEra(req)
		caps, hasURL := extractClientCaps(req, era)
		tp := extractTransport(req)
		principal := s.resolvePrincipal(ctx)

		callCtx := withCallMeta(ctx, callMeta{
			era:               era,
			caps:              caps,
			hasURLElicitation: hasURL,
			transport:         tp,
			principal:         principal,
		})
		if req != nil && req.Params != nil && req.Session != nil {
			if pt := req.Params.GetProgressToken(); pt != nil {
				sess := req.Session
				callCtx = publish.WithProgress(callCtx, func(pCtx context.Context, progress, total float64, message string) {
					_ = sess.NotifyProgress(pCtx, &mcp.ProgressNotificationParams{
						ProgressToken: pt,
						Progress:      progress,
						Total:         total,
						Message:       message,
					})
				})
			}
		}

		var args json.RawMessage
		var state string
		var resp *Responses
		if req.Params != nil {
			args = req.Params.Arguments
			state = req.Params.RequestState
			if len(req.Params.InputResponses) > 0 {
				for _, r := range req.Params.InputResponses {
					if er, ok := r.(*mcp.ElicitResult); ok && er != nil {
						resp = &Responses{
							Action:  er.Action,
							Content: er.Content,
						}
						break
					}
				}
			}
		}

		startAt := s.now()
		reply, callErr := h(callCtx, Call{
			Tool:      e.Name,
			Args:      args,
			Era:       era,
			Responses: resp,
			State:     state,
		})
		if s.opts.Metrics != nil {
			outcome := "ok"
			if callErr != nil {
				outcome = "error"
			}
			dur := s.now().Sub(startAt).Seconds()
			if dur < 0 {
				dur = 0
			}
			s.opts.Metrics.ToolCall(e.Name, outcome, dur)
		}
		if callErr != nil {
			return errorToCallToolResult(callErr), nil
		}

		switch r := reply.(type) {
		case Result:
			res := &mcp.CallToolResult{
				StructuredContent: r.Structured,
			}
			if r.Text != "" {
				res.Content = []mcp.Content{&mcp.TextContent{Text: r.Text}}
			} else if r.Structured != nil {
				if b, err := json.Marshal(r.Structured); err == nil {
					res.Content = []mcp.Content{&mcp.TextContent{Text: string(b)}}
				}
			}
			return res, nil
		case NeedInput:
			if r.Form.URL != "" {
				return &mcp.CallToolResult{
					InputRequests: mcp.InputRequestMap{
						"url": &mcp.ElicitParams{
							Mode:          "url",
							Message:       r.Form.Message,
							URL:           r.Form.URL,
							ElicitationID: r.Form.ElicitationID,
						},
					},
					RequestState: r.State,
				}, nil
			}
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{
					"form": &mcp.ElicitParams{
						Mode:            "form",
						Message:         r.Form.Message,
						RequestedSchema: r.Form.Schema,
					},
				},
				RequestState: r.State,
			}, nil
		default:
			return errorToCallToolResult(errs.New(errs.CodeInternal, "tool handler returned empty reply")), nil
		}
	})
	return nil
}

// Stats returns the current counters.
func (s *Server) Stats() Stats {
	n := 0
	for range s.sdk.Sessions() {
		n++
	}
	return Stats{Sessions: n}
}

// Notify implements domain.Notifier so services (accounts.Registry, ops.Service) can
// forward resource update notifications and local tool_code human prompts through Server.
func (s *Server) Notify(ctx context.Context, n domain.Notification) error {
	switch n.Kind {
	case "resources/updated", ops.NotificationKindResourceUpdated:
		if n.Message != "" {
			s.notifyResourceUpdated(ctx, n.Message)
		}
	case ops.NotificationKindHumanCode:
		// Display confirmation code ONLY on human stderr; never log via slog or return to agent.
		if s.opts.Stderr != nil && n.Message != "" {
			_, _ = fmt.Fprintf(s.opts.Stderr, "Confirmation code for operation %s: %s\n", n.OpID, n.Message)
		}
	}
	return nil
}

// OpsAuditHook returns an ops.AuditHook that appends ActOpTransition entries to opts.Audit
// (or a no-op hook when opts.Audit is nil).
func (s *Server) OpsAuditHook() ops.AuditHook {
	return opsAuditAdapter{srv: s}
}

type opsAuditAdapter struct {
	srv *Server
}

func (a opsAuditAdapter) RecordOpEvent(ctx context.Context, ev ops.AuditEvent) error {
	if a.srv == nil {
		return nil
	}
	if a.srv.opts.Metrics != nil {
		switch ev.ToPhase {
		case domain.PUBLISHING, domain.PUBLISHED, domain.FAILED, domain.CANCELLED, domain.EXPIRED, domain.MISSED, domain.SCHEDULED, domain.OUTCOME_UNKNOWN:
			kind := ""
			if a.srv.opts.DB != nil && ev.OpID != "" {
				if op, err := a.srv.opts.DB.Operations().Get(ctx, ev.OpID); err == nil {
					kind = op.Kind
				}
			}
			if kind == "" {
				kind = "unknown"
			}
			a.srv.opts.Metrics.OperationPhase(kind, string(ev.ToPhase))
		case domain.PREPARED, domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY:
		}
	}
	if a.srv.opts.Audit == nil {
		return nil
	}
	detail := map[string]any{
		"from_phase": string(ev.FromPhase),
		"to_phase":   string(ev.ToPhase),
	}
	if ev.Detail.Channel != "" {
		detail["channel"] = ev.Detail.Channel
	}
	if ev.Detail.Reason != "" {
		detail["reason"] = ev.Detail.Reason
	}
	if ev.Detail.ErrorCode != "" {
		detail["error_code"] = ev.Detail.ErrorCode
	}
	if ev.Detail.MediaID != "" {
		detail["media_id"] = ev.Detail.MediaID
	}
	_, err := a.srv.opts.Audit.Append(ctx, audit.Entry{
		At:          ev.At,
		PrincipalID: ev.PrincipalID,
		Actor:       ev.Actor,
		Action:      audit.ActOpTransition,
		Target:      ev.OpID,
		OpID:        ev.OpID,
		Detail:      detail,
	})
	return err
}

func (s *Server) recordAudit(ctx context.Context, e audit.Entry) {
	if s.opts.Audit == nil {
		return
	}
	if e.At.IsZero() {
		e.At = s.now()
	}
	if _, err := s.opts.Audit.Append(ctx, e); err != nil && s.opts.Logger != nil {
		s.opts.Logger.Warn("audit append failed", "action", e.Action, "error", err)
	}
}

func (s *Server) now() time.Time {
	if s.opts.Clock != nil {
		return s.opts.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Server) resolvePrincipal(ctx context.Context) string {
	if s.opts.PrincipalFromCtx != nil {
		if p := strings.TrimSpace(s.opts.PrincipalFromCtx(ctx)); p != "" {
			return p
		}
	}
	if p := strings.TrimSpace(s.opts.DefaultPrincipal); p != "" {
		return p
	}
	return "local"
}

func requestEra(req *mcp.CallToolRequest) string {
	if req == nil {
		return ""
	}
	if pv := req.ProtocolVersion(); pv != "" {
		return pv
	}
	if req.Session != nil {
		if ip := req.Session.InitializeParams(); ip != nil {
			return ip.ProtocolVersion
		}
	}
	return ""
}

func extractClientCaps(req *mcp.CallToolRequest, era string) (confirm.Caps, bool) {
	if req == nil {
		return confirm.Caps{}, false
	}
	cc := req.ClientCapabilities()
	if cc == nil || cc.Elicitation == nil {
		return confirm.Caps{}, false
	}
	el := cc.Elicitation
	// Per MCP spec and go-sdk docs: if neither Form nor URL is set, Form is assumed.
	hasForm := el.Form != nil || el.URL == nil
	hasURL := el.URL != nil

	var out confirm.Caps
	switch confirm.ParseEra(era) {
	case confirm.EraModern:
		out.MRTRForm = hasForm
	case confirm.EraLegacy:
		out.ElicitationForm = hasForm
	}
	return out, hasURL
}

func extractTransport(req *mcp.CallToolRequest) confirm.Transport {
	if req != nil && req.Extra != nil && len(req.Extra.Header) > 0 {
		if req.Session != nil && req.Session.ID() != "" {
			return confirm.TransportHTTPStateful
		}
		return confirm.TransportHTTPStateless
	}
	return confirm.TransportStdio
}

func (s *Server) getDisabled(name string) (disabledTool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.disabled[name]
	return d, ok
}

func (s *Server) isActionDisabled(name string) bool {
	if s == nil || len(s.policyDisabled) == 0 {
		return false
	}
	return s.policyDisabled[strings.ToLower(strings.TrimSpace(name))]
}

func (s *Server) isDryRun() bool {
	return s != nil && (s.dryRun || s.opts.DryRun || s.opts.Config.DryRun)
}

func (s *Server) disabledReason(e tools.Entry) (string, error) {
	if s.isActionDisabled(e.Name) {
		return "policy_disabled", nil
	}
	cfgNoRO := s.opts.Config
	cfgNoRO.ReadOnly = false
	cfgNoRO.Policy.DisabledActions = nil
	if strings.TrimSpace(cfgNoRO.Tools) != "" {
		cfgNoRO.Tools = ""
		cfgNoRO.Toolsets = s.effectiveToolsets
	}
	enabled, err := tools.Enabled([]tools.Entry{e}, cfgNoRO)
	if err != nil {
		return "", err
	}
	if len(enabled) == 0 {
		return "toolset_disabled", nil
	}
	if s.opts.Config.ReadOnly && (e.Class == tools.ClassWrite || e.Class == tools.ClassDestructive) {
		return "readonly", nil
	}
	return "", nil
}

func disabledToolResult(dis disabledTool) *mcp.CallToolResult {
	if dis.code == errs.CodePolicyViolation || dis.reason == "policy_disabled" {
		opts := []errs.Option{
			errs.WithDetails{
				"tool":    dis.entry.Name,
				"action":  dis.entry.Name,
				"toolset": dis.entry.Toolset,
				"reason":  "action_disabled",
			},
		}
		if dis.hint != "" {
			opts = append(opts, errs.WithHint(dis.hint))
		}
		err := errs.New(
			errs.CodePolicyViolation,
			fmt.Sprintf("tool %q is disabled by policy.disabled_actions", dis.entry.Name),
			opts...,
		)
		return errorToCallToolResult(err)
	}
	opts := []errs.Option{
		errs.WithDetails{
			"tool":    dis.entry.Name,
			"toolset": dis.entry.Toolset,
			"reason":  dis.reason,
		},
	}
	if dis.hint != "" {
		opts = append(opts, errs.WithHint(dis.hint))
	}
	err := errs.New(
		errs.CodeToolDisabled,
		fmt.Sprintf("tool %q is disabled (%s)", dis.entry.Name, dis.reason),
		opts...,
	)
	return errorToCallToolResult(err)
}

func errorToCallToolResult(err error) *mcp.CallToolResult {
	wire := errs.Wire(err)
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: wire.Text}},
		StructuredContent: wire.Structured,
	}
}

func computeEffectiveToolsets(cfg config.Config) ([]string, error) {
	profile := strings.TrimSpace(cfg.Tools)
	var base []string
	if profile != "" {
		resolved, err := tools.ResolveToolsProfile(profile, cfg.IGDM.Enabled)
		if err != nil {
			return nil, err
		}
		base = resolved
	} else if len(cfg.Toolsets) == 0 {
		base = defaultToolsets
	} else {
		base = cfg.Toolsets
	}
	seen := make(map[string]bool, len(base)+1)
	out := make([]string, 0, len(base)+1)
	for _, raw := range base {
		ts := strings.TrimSpace(raw)
		if ts == "" || seen[ts] {
			continue
		}
		if ts == "ig.dm" && !cfg.IGDM.Enabled {
			continue
		}
		if ts == tools.ToolsetIntelBYOK && !cfg.IntelBYOK.Active() {
			continue
		}
		seen[ts] = true
		out = append(out, ts)
	}
	if profile == "" && cfg.IGDM.Enabled && !seen["ig.dm"] {
		out = append(out, "ig.dm")
	}
	if (profile == "" || profile == "all") && cfg.IntelBYOK.Active() && !seen[tools.ToolsetIntelBYOK] {
		out = append(out, tools.ToolsetIntelBYOK)
	}
	sort.Strings(out)
	return out, nil
}

type diagItem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

type diagWarning struct {
	Code    string         `json:"code"`
	Account string         `json:"account,omitempty"`
	Message string         `json:"message"`
	Hint    string         `json:"hint"`
	Doc     string         `json:"doc,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

type diagMedia struct {
	Host      string `json:"host"`
	LastProbe any    `json:"last_probe"`
}

type diagConfirmChannel struct {
	Name    string `json:"name"`
	Warning string `json:"warning"`
}

type diagConfirm struct {
	Channels []diagConfirmChannel `json:"channels"`
}

type diagIGUnavailableTool struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
	Hint   string `json:"hint"`
}

type diagIGAccount struct {
	AccountID        string                  `json:"account_id"`
	Handle           string                  `json:"handle"`
	AuthProfile      string                  `json:"auth_profile"`
	Host             string                  `json:"host"`
	TokenExpiresAt   *string                 `json:"token_expires_at"`
	AvailableTools   []string                `json:"available_tools"`
	UnavailableTools []diagIGUnavailableTool `json:"unavailable_tools"`
}

type diagDMStatus struct {
	Enabled           bool   `json:"enabled"`
	HumanAgentEnabled bool   `json:"human_agent_enabled"`
	SetupDocURL       string `json:"setup_doc_url"`
}

type diagDefaultAccountSummary struct {
	Platform    string `json:"platform"`
	Handle      string `json:"handle"`
	AuthProfile string `json:"auth_profile"`
}

type serverDiagnosticsOutput struct {
	Version               string                     `json:"version"`
	Commit                string                     `json:"commit"`
	Era                   string                     `json:"era"`
	Mode                  string                     `json:"mode"`
	Toolsets              []string                   `json:"toolsets"`
	ReadOnly              bool                       `json:"readonly"`
	DryRun                bool                       `json:"dry_run,omitempty"`
	DisabledActions       []string                   `json:"disabled_actions,omitempty"`
	Media                 diagMedia                  `json:"media"`
	Quotas                []any                      `json:"quotas"`
	Problems              []diagItem                 `json:"problems"`
	Warnings              []diagWarning              `json:"warnings"`
	InstagramAccounts     []diagIGAccount            `json:"instagram_accounts,omitempty"`
	Confirm               *diagConfirm               `json:"confirm,omitempty"`
	DMStatus              *diagDMStatus              `json:"dm_status,omitempty"`
	DefaultAccountSummary *diagDefaultAccountSummary `json:"default_account_summary,omitempty"`
	MediaCapabilities     *transcode.DiagnosticsInfo `json:"media_capabilities,omitempty"`
	IntelStatus           map[string]any             `json:"intel_status,omitempty"`
}

func (s *Server) intelV15Deps() IntelV15Deps {
	return IntelV15Deps{
		AdLibrary: s.opts.AdLibrary,
		Vault:     s.opts.Vault,
		Usage:     s.opts.IntelUsage,
	}
}

func (s *Server) hasToolset(name string) bool {
	for _, ts := range s.effectiveToolsets {
		if ts == name {
			return true
		}
	}
	return false
}

const igDMSetupDocURL = "docs/guides/instagram-dms.md"

func (s *Server) handleServerDiagnostics(ctx context.Context, call Call) (Reply, error) {
	problems := make([]diagItem, 0, 1)
	if s.opts.Config.Mode == "local" {
		problems = append(problems, diagItem{
			Code:    "media_host_unconfigured",
			Message: "no media host (S3 or tunnel) is configured for local mode",
			Hint:    "configure an S3 bucket or tunnel media host before publishing media",
		})
	}

	warnings := make([]diagWarning, 0)
	var igAccounts []diagIGAccount
	var defaultAcctSummary *diagDefaultAccountSummary
	principal := s.resolvePrincipal(ctx)
	if s.opts.Accounts != nil {
		if accts, err := s.opts.Accounts.List(ctx, principal); err == nil {
			for _, w := range accounts.CollectWarnings(accts, s.now()) {
				warnings = append(warnings, diagWarning{
					Code:    w.Code,
					Account: w.Account,
					Message: w.Message,
					Hint:    w.Hint,
					Details: w.Details,
				})
			}
			for _, a := range accts {
				if defaultAcctSummary == nil && a.IsDefault && a.Status != accounts.StatusDisconnected {
					defaultAcctSummary = &diagDefaultAccountSummary{
						Platform:    a.Platform,
						Handle:      a.Handle,
						AuthProfile: a.AuthProfile,
					}
				}
				if a.Platform != accounts.PlatformInstagram {
					continue
				}
				prof, _ := instagram.ProfileFor(domain.AuthProfile(a.AuthProfile))
				availMap := tools.IGAvailability(domain.AuthProfile(a.AuthProfile), a.Scopes)
				diagTools := make([]string, 0, len(instagram.W4Tools)+len(instagram.DMTools)+len(instagram.AutoDMTools))
				diagTools = append(diagTools, instagram.W4Tools...)
				if s.opts.Config.IGDM.Enabled {
					diagTools = append(diagTools, instagram.DMTools...)
					if s.opts.Config.IGDM.AutoDMActive() {
						diagTools = append(diagTools, instagram.AutoDMTools...)
					}
					sort.Strings(diagTools)
				}
				availTools := make([]string, 0, len(diagTools))
				unavailTools := make([]diagIGUnavailableTool, 0)
				unavailNames := make([]string, 0)
				for _, toolName := range diagTools {
					av := availMap[toolName]
					if av.Available {
						availTools = append(availTools, toolName)
					} else {
						unavailTools = append(unavailTools, diagIGUnavailableTool{
							Tool:   toolName,
							Reason: string(av.Reason),
							Hint:   av.Hint,
						})
						unavailNames = append(unavailNames, toolName)
					}
				}
				var expPtr *string
				if !a.TokenExpiresAt.IsZero() {
					formatted := a.TokenExpiresAt.UTC().Format(time.RFC3339)
					expPtr = &formatted
				}
				igAccounts = append(igAccounts, diagIGAccount{
					AccountID:        a.ID,
					Handle:           a.Handle,
					AuthProfile:      a.AuthProfile,
					Host:             prof.Host,
					TokenExpiresAt:   expPtr,
					AvailableTools:   availTools,
					UnavailableTools: unavailTools,
				})
				if len(unavailTools) > 0 {
					warnings = append(warnings, diagWarning{
						Code:    "ig_profile_tools_unavailable",
						Account: a.Handle,
						Message: fmt.Sprintf("Instagram account @%s (%s) has %d unavailable tool(s).", a.Handle, a.AuthProfile, len(unavailTools)),
						Hint:    "Grant the missing Instagram permissions listed in instagram_accounts[].unavailable_tools.",
						Details: map[string]any{
							"account":           a.Handle,
							"auth_profile":      a.AuthProfile,
							"unavailable_tools": unavailNames,
						},
					})
				}
			}
		}
	}
	if s.opts.Config.Mode == "local" && callMetaFrom(ctx).transport == confirm.TransportStdio && s.opts.DB != nil {
		var scheduledCount int
		if err := s.opts.DB.SQL().QueryRowContext(ctx,
			`SELECT COUNT(1) FROM operations WHERE principal_id = ? AND phase = ?`,
			principal, string(domain.SCHEDULED),
		).Scan(&scheduledCount); err == nil && scheduledCount > 0 {
			warnings = append(warnings, diagWarning{
				Code:    "scheduler_stdio_lifetime",
				Message: "Scheduled operations require a running process to publish at their scheduled time, but stdio mode exits when the MCP client disconnects.",
				Hint:    "Run `threads-instagram-mcp serve --mode=daemon` so scheduled posts publish reliably in the background.",
				Details: map[string]any{"scheduled_count": scheduledCount},
			})
		}
	}

	if s.opts.Config.IGDM.Enabled {
		warnings = append(warnings,
			diagWarning{
				Code:    "ig_dm_advanced_access",
				Message: "Instagram Direct Messaging requires Meta App Review with Advanced Access for messaging permissions before non-tester accounts can use it.",
				Hint:    "Complete Meta App Review for instagram_manage_messages / instagram_business_manage_messages before production use.",
				Doc:     "docs/guides/instagram-dms.md#advanced-access",
			},
			diagWarning{
				Code:    "ig_dm_bot_disclosure",
				Message: "Automated Instagram Direct Message replies must clearly disclose to recipients that an automated assistant or bot is involved.",
				Hint:    "Include clear bot disclosure in automated DM replies and review the Instagram DM guide.",
				Doc:     "docs/guides/instagram-dms.md#bot-disclosure",
			},
		)
	}

	var confirmSection *diagConfirm
	if s.opts.ToolCodeEnabled && s.opts.Config.Mode == "local" {
		confirmSection = &diagConfirm{
			Channels: []diagConfirmChannel{
				{
					Name:    string(confirm.ChannelToolCode),
					Warning: confirm.ToolCodeWarning,
				},
			},
		}
	}

	toolsets := make([]string, len(s.effectiveToolsets))
	copy(toolsets, s.effectiveToolsets)

	var disabledActions []string
	if len(s.disabledActions) > 0 {
		disabledActions = make([]string, len(s.disabledActions))
		copy(disabledActions, s.disabledActions)
	}

	var mediaCaps *transcode.DiagnosticsInfo
	if s.hasExplicitTranscoder() {
		info := transcode.DiagnosticsSummary(ctx, s.transcoder(), s.opts.Config.Mode)
		mediaCaps = &info
	}

	var intelStatus map[string]any
	if s.hasToolset(tools.ToolsetIntel) || s.hasToolset(tools.ToolsetIntelBYOK) || s.opts.Config.IntelBYOK.Active() || s.opts.Vault != nil || s.opts.IntelUsage != nil {
		intelStatus = s.IntelStatusDiagnostics(ctx, s.intelV15Deps())
	}

	out := serverDiagnosticsOutput{
		Version:         s.opts.Version,
		Commit:          s.opts.Commit,
		Era:             call.Era,
		Mode:            s.opts.Config.Mode,
		Toolsets:        toolsets,
		ReadOnly:        s.opts.Config.ReadOnly,
		DryRun:          s.isDryRun(),
		DisabledActions: disabledActions,
		Media: diagMedia{
			Host:      "none",
			LastProbe: nil,
		},
		Quotas:            []any{},
		Problems:          problems,
		Warnings:          warnings,
		InstagramAccounts: igAccounts,
		Confirm:           confirmSection,
		DMStatus: &diagDMStatus{
			Enabled:           s.opts.Config.IGDM.Enabled,
			HumanAgentEnabled: s.opts.Config.IGDM.HumanAgentEnabled,
			SetupDocURL:       igDMSetupDocURL,
		},
		DefaultAccountSummary: defaultAcctSummary,
		MediaCapabilities:     mediaCaps,
		IntelStatus:           intelStatus,
	}

	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return Result{
		Text:       string(b),
		Structured: out,
	}, nil
}

func decodeArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errs.InvalidArgument("arguments", fmt.Sprintf("invalid arguments: %v", err))
	}
	return nil
}

func parseRFC3339Arg(field, raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errs.InvalidArgument(field, fmt.Sprintf("%s must be a valid RFC 3339 timestamp", field))
}
