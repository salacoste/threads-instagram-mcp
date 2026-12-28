package store

import (
	"context"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

// redactJSONString applies obs.RedactJSON to non-empty JSON strings before writing them to SQLite.
func redactJSONString(raw string) string {
	if raw == "" {
		return ""
	}
	return string(obs.RedactJSON([]byte(raw)))
}

// insertOperationEvent writes one operation_events row, redacting detail_json on write.
func insertOperationEvent(ctx context.Context, qe queryExecer, opID, at, fromPhase, toPhase, actor, detailJSON string) error {
	if detailJSON == "" {
		detailJSON = "{}"
	} else {
		detailJSON = redactJSONString(detailJSON)
	}
	const q = `
INSERT INTO operation_events (op_id, at, from_phase, to_phase, actor, detail_json)
VALUES (?, ?, ?, ?, ?, ?)`
	_, err := qe.ExecContext(ctx, q, opID, at, fromPhase, toPhase, actor, detailJSON)
	return err
}

// insertAuditLog writes one audit_log row, redacting detail_json on write.
func insertAuditLog(ctx context.Context, qe queryExecer, at, principalID, actor, action, target, opID, detailJSON, prevHash, hash string) error {
	detailJSON = redactJSONString(detailJSON)
	const q = `
INSERT INTO audit_log (at, principal_id, actor, action, target, op_id, detail_json, prev_hash, hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := qe.ExecContext(ctx, q, at, principalID, actor, action, target, opID, detailJSON, prevHash, hash)
	return err
}
