package crm

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
)

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)

// ValidateEmail checks whether raw is a syntactically valid email address with a dot-separated
// domain and a >= 2-letter alphabetic TLD. Returns the lowercased trimmed address on success.
func ValidateEmail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 5 || len(trimmed) > 254 {
		return "", false
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", false
	}
	if !emailRegex.MatchString(trimmed) {
		return "", false
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 {
		return "", false
	}
	local := trimmed[:at]
	domainPart := trimmed[at+1:]
	if len(local) > 64 || strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return "", false
	}
	dot := strings.LastIndexByte(domainPart, '.')
	if dot <= 0 || dot >= len(domainPart)-2 {
		return "", false
	}
	tld := domainPart[dot+1:]
	if len(tld) < 2 {
		return "", false
	}
	for _, r := range tld {
		if !unicode.IsLetter(r) {
			return "", false
		}
	}
	return strings.ToLower(trimmed), true
}

// MaskEmail returns a privacy-masked view of an email address (e.g. "a***@example.com").
func MaskEmail(email string) string {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return ""
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 {
		return "***"
	}
	local := trimmed[:at]
	domainPart := trimmed[at+1:]
	runes := []rune(local)
	if len(runes) <= 1 {
		return "*@" + domainPart
	}
	return string(runes[0]) + "***@" + domainPart
}

// ValidateTriggerKind checks whether k is one of the 3 supported flow trigger kinds.
func ValidateTriggerKind(k TriggerKind) error {
	switch k {
	case TriggerCommentKeyword, TriggerDMKeyword, TriggerIceBreaker:
		return nil
	default:
		return errs.InvalidArgument("trigger_kind", "trigger_kind must be one of: comment_keyword, dm_keyword, ice_breaker")
	}
}

// ValidateDAG statically lints a DM flow DAG against FR-319 invariants:
//   - 1..50 nodes with unique non-empty IDs
//   - entry_node_id exists
//   - all referenced target node IDs exist
//   - strict acyclicity across all node edges
//   - cumulative delay_in_window along any path <= 23 hours
//   - capture_email requires non-empty consent_notice and max_retries <= 2
//   - quick_reply_wait requires 1..13 buttons, title <= 20 runes, payload prefixed with "tim_qr:", max_retries <= 2
//   - webhook_emit requires HTTPS-only URL syntax (no credentials) and valid preset
//   - handoff_human is terminal (no next_node_id)
//   - comment_keyword trigger entry node must be a plain-text "send" Private Reply
//     (enforcing the comment-trigger -> awaiting_first_reply boundary)
func ValidateDAG(triggerKind TriggerKind, entryNodeID string, dag DAG) error {
	if err := ValidateTriggerKind(triggerKind); err != nil {
		return err
	}
	entryID := strings.TrimSpace(entryNodeID)
	if entryID == "" {
		return errs.InvalidArgument("entry_node_id", "entry_node_id is required")
	}
	if len(dag.Nodes) < 1 || len(dag.Nodes) > MaxDAGNodes {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("dag must contain between 1 and %d nodes", MaxDAGNodes),
			errs.WithDetails{"field": "dag_json", "limit": MaxDAGNodes, "actual": len(dag.Nodes)},
		)
	}

	nodesByID := make(map[string]Node, len(dag.Nodes))
	for i, n := range dag.Nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("nodes[%d].id is required", i))
		}
		if _, dup := nodesByID[id]; dup {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("duplicate node id %q", id))
		}
		nodesByID[id] = n
	}

	entryNode, ok := nodesByID[entryID]
	if !ok {
		return errs.InvalidArgument("entry_node_id", fmt.Sprintf("entry_node_id %q does not exist in dag.nodes", entryID))
	}

	// Enforce comment-trigger -> awaiting_first_reply boundary: Meta's comment Private Reply
	// only permits a single plain-text reply before the user initiates the 24h DM window.
	if triggerKind == TriggerCommentKeyword {
		if entryNode.Type != NodeSend {
			return errs.InvalidArgument(
				"entry_node_id",
				"comment_keyword flows must start with a plain-text 'send' Private Reply node before entering awaiting_first_reply",
			)
		}
		if len(entryNode.QuickReplies) > 0 {
			return errs.InvalidArgument(
				"dag_json",
				"comment_keyword entry 'send' node must not attach quick_replies to the initial Private Reply",
			)
		}
	}

	// Validate each node's semantics and edge targets.
	edges := make(map[string][]string, len(dag.Nodes))
	for _, n := range dag.Nodes {
		var out []string
		checkTarget := func(field, target string) error {
			t := strings.TrimSpace(target)
			if t == "" {
				return nil
			}
			if _, exists := nodesByID[t]; !exists {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q %s references unknown node %q", n.ID, field, t))
			}
			out = append(out, t)
			return nil
		}

		switch n.Type {
		case NodeSend:
			if strings.TrimSpace(n.Text) == "" {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("send node %q requires non-empty text", n.ID))
			}
			if len(n.Text) > MaxMessageBytes {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("send node %q text exceeds %d UTF-8 bytes", n.ID, MaxMessageBytes))
			}
			if len(n.QuickReplies) > 0 {
				if err := validateQuickReplyButtons(n.ID, n.QuickReplies); err != nil {
					return err
				}
			}
			if err := checkTarget("next_node_id", n.NextNodeID); err != nil {
				return err
			}

		case NodeQuickReplyWait:
			if strings.TrimSpace(n.Text) == "" {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("quick_reply_wait node %q requires non-empty text", n.ID))
			}
			if len(n.Text) > MaxMessageBytes {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("quick_reply_wait node %q text exceeds %d UTF-8 bytes", n.ID, MaxMessageBytes))
			}
			if len(n.Buttons) < 1 || len(n.Buttons) > MaxQuickReplyButtons {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("quick_reply_wait node %q must have 1..%d buttons", n.ID, MaxQuickReplyButtons))
			}
			if err := validateQuickReplyButtons(n.ID, n.Buttons); err != nil {
				return err
			}
			if n.MaxRetries < 0 || n.MaxRetries > MaxNodeRetries {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("quick_reply_wait node %q max_retries must be 0..%d", n.ID, MaxNodeRetries))
			}
			for i, b := range n.Buttons {
				if err := checkTarget(fmt.Sprintf("buttons[%d].next_node_id", i), b.NextNodeID); err != nil {
					return err
				}
			}
			if err := checkTarget("fallback_node_id", n.FallbackNodeID); err != nil {
				return err
			}
			if err := checkTarget("next_node_id", n.NextNodeID); err != nil {
				return err
			}

		case NodeCaptureEmail:
			if strings.TrimSpace(n.Prompt) == "" {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("capture_email node %q requires non-empty prompt", n.ID))
			}
			if len(n.Prompt) > MaxMessageBytes {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("capture_email node %q prompt exceeds %d UTF-8 bytes", n.ID, MaxMessageBytes))
			}
			if strings.TrimSpace(n.ConsentNotice) == "" {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("capture_email node %q requires non-empty consent_notice", n.ID))
			}
			if len(n.Prompt)+len(n.ConsentNotice)+2 > MaxMessageBytes {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("capture_email node %q combined prompt and consent_notice exceeds %d UTF-8 bytes", n.ID, MaxMessageBytes))
			}
			if n.MaxRetries < 0 || n.MaxRetries > MaxNodeRetries {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("capture_email node %q max_retries must be 0..%d", n.ID, MaxNodeRetries))
			}
			if err := checkTarget("next_node_id", n.NextNodeID); err != nil {
				return err
			}
			if err := checkTarget("fallback_node_id", n.FallbackNodeID); err != nil {
				return err
			}

		case NodeTag:
			act := strings.ToLower(strings.TrimSpace(n.Action))
			if act != "" && act != "add" && act != "remove" {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("tag node %q action must be add or remove", n.ID))
			}
			if len(n.Tags) == 0 {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("tag node %q requires at least one tag", n.ID))
			}
			for i, tg := range n.Tags {
				clean := strings.TrimSpace(tg)
				if clean == "" || utf8.RuneCountInString(clean) > 64 {
					return errs.InvalidArgument("dag_json", fmt.Sprintf("tag node %q tags[%d] must be 1..64 runes", n.ID, i))
				}
			}
			if err := checkTarget("next_node_id", n.NextNodeID); err != nil {
				return err
			}

		case NodeDelayInWindow:
			if n.DelaySeconds <= 0 || n.DelaySeconds > MaxDelayWindowSeconds {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("delay_in_window node %q delay_seconds must be between 1 and %d (23h)", n.ID, MaxDelayWindowSeconds))
			}
			if err := checkTarget("next_node_id", n.NextNodeID); err != nil {
				return err
			}

		case NodeWebhookEmit:
			if err := validateHTTPSURLSyntax(n.URL); err != nil {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("webhook_emit node %q: %s", n.ID, err.Error()))
			}
			if _, err := NormalizePreset(n.Preset); err != nil {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("webhook_emit node %q: %s", n.ID, err.Error()))
			}
			if err := checkTarget("next_node_id", n.NextNodeID); err != nil {
				return err
			}

		case NodeHandoffHuman:
			if strings.TrimSpace(n.NextNodeID) != "" {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("handoff_human node %q is terminal and must not specify next_node_id", n.ID))
			}
			if len(n.Message) > MaxMessageBytes {
				return errs.InvalidArgument("dag_json", fmt.Sprintf("handoff_human node %q message exceeds %d UTF-8 bytes", n.ID, MaxMessageBytes))
			}

		default:
			return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q has unsupported type %q", n.ID, n.Type))
		}

		edges[n.ID] = out
	}

	// 3-color DFS cycle detection across the entire DAG.
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := make(map[string]int, len(dag.Nodes))
	var checkCycle func(id string) error
	checkCycle = func(id string) error {
		color[id] = visiting
		for _, nxt := range edges[id] {
			switch color[nxt] {
			case visiting:
				return errs.InvalidArgument("dag_json", fmt.Sprintf("dag contains a cycle involving node %q -> %q", id, nxt))
			case unvisited:
				if err := checkCycle(nxt); err != nil {
					return err
				}
			}
		}
		color[id] = visited
		return nil
	}
	for _, n := range dag.Nodes {
		if color[n.ID] == unvisited {
			if err := checkCycle(n.ID); err != nil {
				return err
			}
		}
	}

	// Compute longest cumulative delay_in_window along any path from entry_node_id.
	memo := make(map[string]int, len(dag.Nodes))
	var maxDelay func(id string) int
	maxDelay = func(id string) int {
		if v, done := memo[id]; done {
			return v
		}
		self := 0
		if nodesByID[id].Type == NodeDelayInWindow {
			self = nodesByID[id].DelaySeconds
		}
		bestChild := 0
		for _, nxt := range edges[id] {
			if d := maxDelay(nxt); d > bestChild {
				bestChild = d
			}
		}
		total := self + bestChild
		memo[id] = total
		return total
	}
	if totalDelay := maxDelay(entryID); totalDelay > MaxDelayWindowSeconds {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("cumulative delay_in_window (%ds) exceeds 23h limit (%ds)", totalDelay, MaxDelayWindowSeconds),
			errs.WithDetails{"field": "dag_json", "limit_seconds": MaxDelayWindowSeconds, "actual_seconds": totalDelay},
		)
	}

	return nil
}

func validateQuickReplyButtons(nodeID string, buttons []QuickReplyButton) error {
	if len(buttons) > MaxQuickReplyButtons {
		return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q has %d quick reply buttons (max %d)", nodeID, len(buttons), MaxQuickReplyButtons))
	}
	seenPayload := make(map[string]struct{}, len(buttons))
	for i, b := range buttons {
		title := strings.TrimSpace(b.Title)
		if title == "" {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q buttons[%d].title is required", nodeID, i))
		}
		if utf8.RuneCountInString(title) > MaxQuickReplyTitleRunes {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q buttons[%d].title exceeds %d characters", nodeID, i, MaxQuickReplyTitleRunes))
		}
		payload := strings.TrimSpace(b.Payload)
		if !strings.HasPrefix(payload, QuickReplyPayloadPrefix) || len(payload) <= len(QuickReplyPayloadPrefix) {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q buttons[%d].payload must start with %q", nodeID, i, QuickReplyPayloadPrefix))
		}
		if len(payload) > MaxMessageBytes {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q buttons[%d].payload exceeds %d bytes", nodeID, i, MaxMessageBytes))
		}
		if _, dup := seenPayload[payload]; dup {
			return errs.InvalidArgument("dag_json", fmt.Sprintf("node %q has duplicate button payload %q", nodeID, payload))
		}
		seenPayload[payload] = struct{}{}
	}
	return nil
}

func validateHTTPSURLSyntax(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid url")
	}
	if strings.ToLower(u.Scheme) != "https" {
		return fmt.Errorf("url scheme must be https")
	}
	if u.User != nil {
		return fmt.Errorf("url must not contain credentials")
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("url host is required")
	}
	return nil
}

// MatchTextTrigger deterministically checks whether text satisfies a TriggerConfig's
// match_mode, keywords, and exclude rules.
func MatchTextTrigger(cfg TriggerConfig, text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	lowerText := strings.ToLower(trimmed)

	for _, rawExcl := range cfg.Exclude {
		excl := strings.ToLower(strings.TrimSpace(rawExcl))
		if excl != "" && strings.Contains(lowerText, excl) {
			return false
		}
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.MatchMode))
	if mode == "" {
		mode = "contains"
	}
	switch mode {
	case "any":
		return true
	case "contains":
		for _, rawKW := range cfg.Keywords {
			kw := strings.ToLower(strings.TrimSpace(rawKW))
			if kw != "" && strings.Contains(lowerText, kw) {
				return true
			}
		}
		return false
	case "word":
		for _, rawKW := range cfg.Keywords {
			kw := strings.ToLower(strings.TrimSpace(rawKW))
			if kw != "" && containsWholeWord(lowerText, kw) {
				return true
			}
		}
		return false
	case "exact":
		for _, rawKW := range cfg.Keywords {
			kw := strings.ToLower(strings.TrimSpace(rawKW))
			if kw != "" && lowerText == kw {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func containsWholeWord(lowerText, lowerKeyword string) bool {
	if lowerKeyword == "" || len(lowerKeyword) > len(lowerText) {
		return false
	}
	offset := 0
	for offset <= len(lowerText)-len(lowerKeyword) {
		idx := strings.Index(lowerText[offset:], lowerKeyword)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerKeyword)

		leftOK := start == 0
		if !leftOK {
			prev, _ := utf8.DecodeLastRuneInString(lowerText[:start])
			leftOK = !isWordRune(prev)
		}
		rightOK := end == len(lowerText)
		if !rightOK {
			next, _ := utf8.DecodeRuneInString(lowerText[end:])
			rightOK = !isWordRune(next)
		}
		if leftOK && rightOK {
			return true
		}
		_, size := utf8.DecodeRuneInString(lowerText[start:])
		if size <= 0 {
			size = 1
		}
		offset = start + size
	}
	return false
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// SimulateFlow executes a pure in-memory dry-run of flow + dag over events, returning
// the exact state transitions, policy checks, and rendered webhook payloads with
// 0 database writes, 0 Meta calls, and 0 outbox HTTP calls (FR-319 AC1).
func SimulateFlow(flow Flow, dag DAG, events []SimulationEvent, startAt time.Time) (SimulationResult, error) {
	if err := ValidateDAG(flow.TriggerKind, flow.EntryNodeID, dag); err != nil {
		return SimulationResult{Valid: false}, err
	}
	if startAt.IsZero() {
		startAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	}
	startAt = startAt.UTC()

	nodes := dag.NodeMap()
	res := SimulationResult{
		Valid:           true,
		Transitions:     []SimulationStep{},
		Tags:            []string{},
		WebhookPayloads: []RenderedWebhook{},
		PolicyChecks:    []string{"dag_valid", "tagless_dispatcher_verified"},
	}

	tagSet := make(map[string]struct{})
	var (
		status          SessionStatus
		currentNodeID   string
		retryCount      int
		lastInboundAt   time.Time
		windowExpiresAt time.Time
		capturedEmail   string
		consentAt       string
		started         bool
	)

	addPolicy := func(msg string) {
		res.PolicyChecks = append(res.PolicyChecks, msg)
	}

	runAutoSteps := func(evIdx int, evKind string, now time.Time, offsetSec int) {
		for guard := 0; guard < MaxDAGNodes+5; guard++ {
			if status != SessionActive || currentNodeID == "" {
				return
			}
			node, ok := nodes[currentNodeID]
			if !ok {
				status = SessionCompleted
				currentNodeID = ""
				return
			}

			switch node.Type {
			case NodeSend:
				w := dmwindow.Evaluate(lastInboundAt, now)
				if !w.StandardOpen {
					prev := status
					status = SessionWindowExpired
					res.Transitions = append(res.Transitions, SimulationStep{
						EventIndex:  evIdx,
						EventKind:   evKind,
						NodeID:      node.ID,
						NodeType:    node.Type,
						StatusBefore: prev,
						StatusAfter: status,
						Action:      "window_expired",
						PolicyCheck: "24h_window_closed",
						AtOffsetSec: offsetSec,
					})
					addPolicy("24h_window_closed:0_sends")
					return
				}
				nextID := strings.TrimSpace(node.NextNodeID)
				nextStatus := SessionActive
				if nextID == "" {
					nextStatus = SessionCompleted
				}
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: status,
					StatusAfter:  nextStatus,
					Action:       "send_dm",
					OutboundText: node.Text,
					PolicyCheck:  "24h_window_open",
					AtOffsetSec:  offsetSec,
				})
				status = nextStatus
				currentNodeID = nextID
				if status == SessionCompleted {
					return
				}

			case NodeQuickReplyWait:
				w := dmwindow.Evaluate(lastInboundAt, now)
				if !w.StandardOpen {
					prev := status
					status = SessionWindowExpired
					res.Transitions = append(res.Transitions, SimulationStep{
						EventIndex:   evIdx,
						EventKind:    evKind,
						NodeID:       node.ID,
						NodeType:     node.Type,
						StatusBefore: prev,
						StatusAfter:  status,
						Action:       "window_expired",
						PolicyCheck:  "24h_window_closed",
						AtOffsetSec:  offsetSec,
					})
					addPolicy("24h_window_closed:0_sends")
					return
				}
				titles := make([]string, 0, len(node.Buttons))
				for _, b := range node.Buttons {
					titles = append(titles, b.Title)
				}
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: status,
					StatusAfter:  SessionActive,
					Action:       "prompt_quick_reply",
					OutboundText: node.Text,
					QuickReplies: titles,
					PolicyCheck:  "24h_window_open",
					AtOffsetSec:  offsetSec,
				})
				return // wait for next user reply

			case NodeCaptureEmail:
				w := dmwindow.Evaluate(lastInboundAt, now)
				if !w.StandardOpen {
					prev := status
					status = SessionWindowExpired
					res.Transitions = append(res.Transitions, SimulationStep{
						EventIndex:   evIdx,
						EventKind:    evKind,
						NodeID:       node.ID,
						NodeType:     node.Type,
						StatusBefore: prev,
						StatusAfter:  status,
						Action:       "window_expired",
						PolicyCheck:  "24h_window_closed",
						AtOffsetSec:  offsetSec,
					})
					addPolicy("24h_window_closed:0_sends")
					return
				}
				promptText := strings.TrimSpace(node.Prompt) + "\n" + strings.TrimSpace(node.ConsentNotice)
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: status,
					StatusAfter:  SessionActive,
					Action:       "prompt_capture_email",
					OutboundText: promptText,
					PolicyCheck:  "24h_window_open+consent_notice_present",
					AtOffsetSec:  offsetSec,
				})
				return // wait for user email message

			case NodeTag:
				act := strings.ToLower(strings.TrimSpace(node.Action))
				if act == "" {
					act = "add"
				}
				for _, tg := range node.Tags {
					clean := strings.TrimSpace(tg)
					if clean == "" {
						continue
					}
					if act == "remove" {
						delete(tagSet, clean)
					} else {
						tagSet[clean] = struct{}{}
					}
				}
				nextID := strings.TrimSpace(node.NextNodeID)
				nextStatus := SessionActive
				if nextID == "" {
					nextStatus = SessionCompleted
				}
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: status,
					StatusAfter:  nextStatus,
					Action:       "tag_" + act,
					AtOffsetSec:  offsetSec,
				})
				status = nextStatus
				currentNodeID = nextID
				if status == SessionCompleted {
					return
				}

			case NodeDelayInWindow:
				resumeAt := now.Add(time.Duration(node.DelaySeconds) * time.Second)
				if resumeAt.After(windowExpiresAt.Add(-ResumeWindowBuffer)) {
					prev := status
					status = SessionWindowExpired
					res.Transitions = append(res.Transitions, SimulationStep{
						EventIndex:   evIdx,
						EventKind:    evKind,
						NodeID:       node.ID,
						NodeType:     node.Type,
						StatusBefore: prev,
						StatusAfter:  status,
						Action:       "delay_exceeds_window",
						PolicyCheck:  "resume_past_window_minus_5m",
						AtOffsetSec:  offsetSec,
					})
					addPolicy("delay_window_guard_triggered")
					return
				}
				prev := status
				status = SessionDelayed
				currentNodeID = strings.TrimSpace(node.NextNodeID)
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: prev,
					StatusAfter:  status,
					Action:       "schedule_resume",
					PolicyCheck:  "within_24h_minus_5m",
					AtOffsetSec:  offsetSec,
				})
				return

			case NodeWebhookEmit:
				var currentTags []string
				for tg := range tagSet {
					currentTags = append(currentTags, tg)
				}
				sort.Strings(currentTags)
				rendered, err := RenderWebhookPayload(node.Preset, WebhookEventInput{
					EventID:       fmt.Sprintf("sim_%s_%s_%d", flow.ID, node.ID, evIdx),
					OccurredAt:    now,
					AccountID:     flow.AccountID,
					FlowID:        flow.ID,
					FlowVersion:   max(flow.CurrentVersion, 1),
					SessionID:     "sim_session",
					NodeID:        node.ID,
					ContactID:     "sim_contact",
					IGSID:         "sim_igsid",
					Username:      "sim_user",
					Email:         MaskEmail(capturedEmail),
					Tags:          currentTags,
					ConsentAt:     consentAt,
					ConsentSource: "dm_flow_simulation",
					CustomFields:  node.CustomFields,
				})
				if err == nil {
					presetName, _ := NormalizePreset(node.Preset)
					res.WebhookPayloads = append(res.WebhookPayloads, RenderedWebhook{
						NodeID:  node.ID,
						URL:     node.URL,
						Preset:  presetName,
						Payload: rendered,
					})
				}
				nextID := strings.TrimSpace(node.NextNodeID)
				nextStatus := SessionActive
				if nextID == "" {
					nextStatus = SessionCompleted
				}
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: status,
					StatusAfter:  nextStatus,
					Action:       "enqueue_webhook_outbox",
					PolicyCheck:  "https_url_verified",
					AtOffsetSec:  offsetSec,
				})
				status = nextStatus
				currentNodeID = nextID
				if status == SessionCompleted {
					return
				}

			case NodeHandoffHuman:
				prev := status
				status = SessionHandedOff
				currentNodeID = ""
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   evIdx,
					EventKind:    evKind,
					NodeID:       node.ID,
					NodeType:     node.Type,
					StatusBefore: prev,
					StatusAfter:  status,
					Action:       "handoff_human",
					OutboundText: node.Message,
					PolicyCheck:  "suppress_bot_24h",
					AtOffsetSec:  offsetSec,
				})
				return
			}
		}
	}

	for idx, ev := range events {
		now := startAt.Add(time.Duration(ev.OffsetSeconds) * time.Second)
		kind := strings.ToLower(strings.TrimSpace(ev.Kind))

		if status == SessionHandedOff || status == SessionCompleted || status == SessionWindowExpired || status == SessionCancelled {
			res.Transitions = append(res.Transitions, SimulationStep{
				EventIndex:   idx,
				EventKind:    kind,
				StatusBefore: status,
				StatusAfter:  status,
				Action:       "ignored_terminal_session",
				AtOffsetSec:  ev.OffsetSeconds,
			})
			continue
		}

		if !started {
			switch kind {
			case "comment":
				if flow.TriggerKind != TriggerCommentKeyword {
					continue
				}
				if flow.TriggerConfig.MediaID != "" && flow.TriggerConfig.MediaID != "*" && ev.MediaID != "" && ev.MediaID != flow.TriggerConfig.MediaID {
					continue
				}
				if !MatchTextTrigger(flow.TriggerConfig, ev.Text) {
					continue
				}
				entry := nodes[flow.EntryNodeID]
				started = true
				nextID := strings.TrimSpace(entry.NextNodeID)
				if nextID == "" {
					status = SessionCompleted
					currentNodeID = ""
				} else {
					status = SessionAwaitingFirstReply
					currentNodeID = nextID
				}
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   idx,
					EventKind:    kind,
					NodeID:       entry.ID,
					NodeType:     entry.Type,
					StatusAfter:  status,
					Action:       "send_private_reply",
					OutboundText: entry.Text,
					PolicyCheck:  "7d_private_reply_claim_ok",
					AtOffsetSec:  ev.OffsetSeconds,
				})
				addPolicy("private_reply_7d_window_ok")
			case "dm", "quick_reply", "postback":
				matched := false
				if flow.TriggerKind == TriggerDMKeyword && MatchTextTrigger(flow.TriggerConfig, ev.Text) {
					matched = true
				}
				if flow.TriggerKind == TriggerIceBreaker {
					want := strings.TrimSpace(flow.TriggerConfig.IceBreakerPayload)
					if want == "" || want == strings.TrimSpace(ev.PostbackPayload) || want == strings.TrimSpace(ev.QuickReplyPayload) {
						matched = true
					}
				}
				if !matched {
					continue
				}
				started = true
				lastInboundAt = now
				windowExpiresAt = now.Add(dmwindow.StandardDuration)
				status = SessionActive
				currentNodeID = flow.EntryNodeID
				runAutoSteps(idx, kind, now, ev.OffsetSeconds)
			}
			continue
		}

		switch kind {
		case "resume":
			if status != SessionDelayed {
				continue
			}
			if !dmwindow.Evaluate(lastInboundAt, now).StandardOpen || now.After(windowExpiresAt.Add(-ResumeWindowBuffer)) {
				prev := status
				status = SessionWindowExpired
				res.Transitions = append(res.Transitions, SimulationStep{
					EventIndex:   idx,
					EventKind:    kind,
					NodeID:       currentNodeID,
					StatusBefore: prev,
					StatusAfter:  status,
					Action:       "window_expired",
					PolicyCheck:  "24h_window_closed",
					AtOffsetSec:  ev.OffsetSeconds,
				})
				addPolicy("24h_window_closed:0_sends")
				continue
			}
			status = SessionActive
			runAutoSteps(idx, kind, now, ev.OffsetSeconds)

		case "dm", "quick_reply", "postback":
			lastInboundAt = now
			windowExpiresAt = now.Add(dmwindow.StandardDuration)

			if status == SessionAwaitingFirstReply {
				status = SessionActive
				addPolicy("first_reply_opened_24h_window")
				runAutoSteps(idx, kind, now, ev.OffsetSeconds)
				continue
			}

			if status != SessionActive {
				continue
			}

			node := nodes[currentNodeID]
			switch node.Type {
			case NodeQuickReplyWait:
				matchedBtn, found := matchQuickReplyButton(node.Buttons, ev.QuickReplyPayload, ev.PostbackPayload, ev.Text)
				if found {
					retryCount = 0
					nextID := strings.TrimSpace(matchedBtn.NextNodeID)
					if nextID == "" {
						nextID = strings.TrimSpace(node.NextNodeID)
					}
					nextStatus := SessionActive
					if nextID == "" {
						nextStatus = SessionCompleted
					}
					res.Transitions = append(res.Transitions, SimulationStep{
						EventIndex:   idx,
						EventKind:    kind,
						NodeID:       node.ID,
						NodeType:     node.Type,
						StatusBefore: status,
						StatusAfter:  nextStatus,
						Action:       "quick_reply_matched",
						PolicyCheck:  "24h_window_open",
						AtOffsetSec:  ev.OffsetSeconds,
					})
					status = nextStatus
					currentNodeID = nextID
					if status == SessionActive {
						runAutoSteps(idx, kind, now, ev.OffsetSeconds)
					}
				} else {
					maxRetries := node.MaxRetries
					if maxRetries == 0 {
						maxRetries = MaxNodeRetries
					}
					if retryCount < maxRetries {
						retryCount++
						res.Transitions = append(res.Transitions, SimulationStep{
							EventIndex:   idx,
							EventKind:    kind,
							NodeID:       node.ID,
							NodeType:     node.Type,
							StatusBefore: status,
							StatusAfter:  SessionActive,
							Action:       "quick_reply_retry",
							OutboundText: node.Text,
							PolicyCheck:  "24h_window_open",
							AtOffsetSec:  ev.OffsetSeconds,
						})
					} else {
						retryCount = 0
						nextID := strings.TrimSpace(node.FallbackNodeID)
						nextStatus := SessionActive
						if nextID == "" {
							nextStatus = SessionCompleted
						}
						res.Transitions = append(res.Transitions, SimulationStep{
							EventIndex:   idx,
							EventKind:    kind,
							NodeID:       node.ID,
							NodeType:     node.Type,
							StatusBefore: status,
							StatusAfter:  nextStatus,
							Action:       "quick_reply_fallback",
							AtOffsetSec:  ev.OffsetSeconds,
						})
						status = nextStatus
						currentNodeID = nextID
						if status == SessionActive {
							runAutoSteps(idx, kind, now, ev.OffsetSeconds)
						}
					}
				}

			case NodeCaptureEmail:
				normEmail, valid := ValidateEmail(ev.Text)
				if valid {
					capturedEmail = normEmail
					consentAt = now.Format(time.RFC3339)
					res.CapturedEmailMasked = MaskEmail(normEmail)
					res.ConsentRecorded = true
					retryCount = 0
					nextID := strings.TrimSpace(node.NextNodeID)
					nextStatus := SessionActive
					if nextID == "" {
						nextStatus = SessionCompleted
					}
					res.Transitions = append(res.Transitions, SimulationStep{
						EventIndex:   idx,
						EventKind:    kind,
						NodeID:       node.ID,
						NodeType:     node.Type,
						StatusBefore: status,
						StatusAfter:  nextStatus,
						Action:       "email_captured",
						PolicyCheck:  "email_valid+consent_recorded",
						AtOffsetSec:  ev.OffsetSeconds,
					})
					status = nextStatus
					currentNodeID = nextID
					if status == SessionActive {
						runAutoSteps(idx, kind, now, ev.OffsetSeconds)
					}
				} else {
					maxRetries := node.MaxRetries
					if maxRetries == 0 {
						maxRetries = MaxNodeRetries
					}
					if retryCount < maxRetries {
						retryCount++
						retryMsg := strings.TrimSpace(node.RetryPrompt)
						if retryMsg == "" {
							retryMsg = node.Prompt
						}
						res.Transitions = append(res.Transitions, SimulationStep{
							EventIndex:   idx,
							EventKind:    kind,
							NodeID:       node.ID,
							NodeType:     node.Type,
							StatusBefore: status,
							StatusAfter:  SessionActive,
							Action:       "email_invalid_retry",
							OutboundText: retryMsg,
							AtOffsetSec:  ev.OffsetSeconds,
						})
					} else {
						retryCount = 0
						nextID := strings.TrimSpace(node.FallbackNodeID)
						nextStatus := SessionActive
						if nextID == "" {
							nextStatus = SessionCompleted
						}
						res.Transitions = append(res.Transitions, SimulationStep{
							EventIndex:   idx,
							EventKind:    kind,
							NodeID:       node.ID,
							NodeType:     node.Type,
							StatusBefore: status,
							StatusAfter:  nextStatus,
							Action:       "email_fallback",
							AtOffsetSec:  ev.OffsetSeconds,
						})
						status = nextStatus
						currentNodeID = nextID
						if status == SessionActive {
							runAutoSteps(idx, kind, now, ev.OffsetSeconds)
						}
					}
				}
			case NodeSend, NodeTag, NodeDelayInWindow, NodeWebhookEmit, NodeHandoffHuman:
				// Auto-executed nodes are handled by runAutoSteps.
			}
		}
	}

	for tg := range tagSet {
		res.Tags = append(res.Tags, tg)
	}
	sort.Strings(res.Tags)
	res.FinalStatus = status
	res.CurrentNodeID = currentNodeID
	return res, nil
}

func matchQuickReplyButton(buttons []QuickReplyButton, qrPayload, pbPayload, text string) (QuickReplyButton, bool) {
	p := strings.TrimSpace(qrPayload)
	if p == "" {
		p = strings.TrimSpace(pbPayload)
	}
	if p != "" {
		for _, b := range buttons {
			if strings.TrimSpace(b.Payload) == p {
				return b, true
			}
		}
	}
	t := strings.ToLower(strings.TrimSpace(text))
	if t != "" {
		for _, b := range buttons {
			if strings.ToLower(strings.TrimSpace(b.Title)) == t {
				return b, true
			}
		}
	}
	return QuickReplyButton{}, false
}
