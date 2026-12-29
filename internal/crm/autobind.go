package crm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
)

const (
	// ActFlowAutobound is the audit action recorded when a scheduled publish auto-binds a DM flow.
	ActFlowAutobound = "crm.flow_autobound"

	// EventFlowAutobound is the SSE event type emitted when a DM flow is auto-bound to a minted media_id.
	EventFlowAutobound = "flow.autobound"
)

// AutoBindEvent is the SSE payload published after a pending_op_id DM flow is bound and enabled.
type AutoBindEvent struct {
	PrincipalID string `json:"principal_id"`
	FlowID      string `json:"flow_id"`
	FlowName    string `json:"flow_name"`
	AccountID   string `json:"account_id"`
	OpID        string `json:"op_id"`
	MediaID     string `json:"media_id"`
	Enabled     bool   `json:"enabled"`
	BoundAt     string `json:"bound_at"`
}

// AutoBindConfig controls policy gates and optional SSE notifications for AutoBinder.
type AutoBindConfig struct {
	ReadOnly       bool
	EnableIGDM     bool
	EnableIGAutoDM bool
	OnBound        func(principalID, eventType string, data any)
}

// AutoBinder satisfies publish.OnPublishedHook: when a scheduled post transitions to
// PUBLISHED, any pre-confirmed DM flow attached via pending_op_id atomically receives
// the minted media_id in trigger_config, clears pending_op_id, and becomes enabled.
type AutoBinder struct {
	store *Store
	cfg   AutoBindConfig
}

// NewAutoBinder creates an AutoBinder backed by store and policy config cfg.
func NewAutoBinder(store *Store, cfg AutoBindConfig) *AutoBinder {
	return &AutoBinder{
		store: store,
		cfg:   cfg,
	}
}

// OnOperationPublished binds any dm_flows matching (principalID, pending_op_id = opID)
// to mediaID and activates them inside a serialized transaction.
//
// Respects --readonly and double opt-in (EnableIGDM && EnableIGAutoDM).
// Idempotent on replay: once pending_op_id is cleared, subsequent calls are clean no-ops.
func (a *AutoBinder) OnOperationPublished(ctx context.Context, principalID, opID, mediaID string) error {
	if a == nil || a.store == nil || a.store.db == nil || a.store.db.SQL() == nil {
		return nil
	}
	if a.cfg.ReadOnly || !a.cfg.EnableIGDM || !a.cfg.EnableIGAutoDM {
		return nil
	}

	pid := strings.TrimSpace(principalID)
	oid := strings.TrimSpace(opID)
	mid := strings.TrimSpace(mediaID)
	if pid == "" || oid == "" || mid == "" {
		return nil
	}

	now := a.store.now()
	nowStr := formatTime(now)

	tx, err := a.store.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("crm: begin autobind tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := a.store.db.SerializeWrite(ctx, tx, "crm_autobind:"+pid); err != nil {
		return err
	}

	type pendingFlowRow struct {
		id            string
		accountID     string
		name          string
		triggerConfig string
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, account_id, name, trigger_config
		FROM dm_flows
		WHERE principal_id = ? AND pending_op_id = ?
		ORDER BY id ASC
	`, pid, oid)
	if err != nil {
		return fmt.Errorf("crm: query pending_op_id flows: %w", err)
	}

	var matched []pendingFlowRow
	for rows.Next() {
		var r pendingFlowRow
		if scanErr := rows.Scan(&r.id, &r.accountID, &r.name, &r.triggerConfig); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("crm: scan pending_op_id flow: %w", scanErr)
		}
		matched = append(matched, r)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return fmt.Errorf("crm: close pending_op_id rows: %w", closeErr)
	}
	if iterErr := rows.Err(); iterErr != nil {
		return fmt.Errorf("crm: iterate pending_op_id rows: %w", iterErr)
	}

	if len(matched) == 0 {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("crm: commit empty autobind tx: %w", err)
		}
		committed = true
		return nil
	}

	events := make([]AutoBindEvent, 0, len(matched))
	for _, r := range matched {
		var tc TriggerConfig
		if strings.TrimSpace(r.triggerConfig) != "" {
			if unmErr := json.Unmarshal([]byte(r.triggerConfig), &tc); unmErr != nil {
				return fmt.Errorf("crm: decode trigger_config for flow %s: %w", r.id, unmErr)
			}
		}
		tc.MediaID = mid
		updatedTrig, mErr := json.Marshal(tc)
		if mErr != nil {
			return fmt.Errorf("crm: encode trigger_config for flow %s: %w", r.id, mErr)
		}

		res, updErr := tx.ExecContext(ctx, `
			UPDATE dm_flows
			SET trigger_config = ?, pending_op_id = '', enabled = 1, updated_at = ?
			WHERE id = ? AND principal_id = ? AND pending_op_id = ?
		`, string(updatedTrig), nowStr, r.id, pid, oid)
		if updErr != nil {
			return fmt.Errorf("crm: autobind update flow %s: %w", r.id, updErr)
		}
		affected, _ := res.RowsAffected()
		if affected > 0 {
			events = append(events, AutoBindEvent{
				PrincipalID: pid,
				FlowID:      r.id,
				FlowName:    r.name,
				AccountID:   r.accountID,
				OpID:        oid,
				MediaID:     mid,
				Enabled:     true,
				BoundAt:     nowStr,
			})
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("crm: commit autobind tx: %w", err)
	}
	committed = true

	for _, ev := range events {
		if a.store.auditLog != nil {
			_, _ = a.store.auditLog.Append(ctx, audit.Entry{
				At:          now,
				PrincipalID: pid,
				Actor:       "system:autobind",
				Action:      ActFlowAutobound,
				Target:      ev.FlowID,
				OpID:        oid,
				Detail: map[string]any{
					"flow_id":    ev.FlowID,
					"account_id": ev.AccountID,
					"media_id":   ev.MediaID,
					"enabled":    true,
				},
			})
		}
		if a.cfg.OnBound != nil {
			a.cfg.OnBound(pid, EventFlowAutobound, ev)
		}
	}

	return nil
}
