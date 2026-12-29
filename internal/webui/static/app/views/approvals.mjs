import { h } from "../../vendor/preact.mjs";
import { useEffect, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import {
  formatDateTime,
  safeHref,
  shortDigest,
  untrustedText,
} from "../sanitize.mjs";

const html = htm.bind(h);

export function ApprovalsView({ refreshToken, focusOpID, onClearFocus }) {
  const [items, setItems] = useState([]);
  const [selected, setSelected] = useState(null);
  const [loading, setLoading] = useState(true);
  const [checked, setChecked] = useState({});
  const [scheduleAt, setScheduleAt] = useState("");
  const [editText, setEditText] = useState("");
  const [editing, setEditing] = useState(false);
  const [destructiveModal, setDestructiveModal] = useState(null);
  const [reauthInput, setReauthInput] = useState("");

  const sess = sessionState.value;
  const readonly = Boolean(sess.readonly);

  async function loadApprovals() {
    setLoading(true);
    try {
      const res = await apiFetch("/api/v1/approvals");
      const list = Array.isArray(res.items) ? res.items : [];
      setItems(list);
      if (focusOpID) {
        await openDetail(focusOpID);
        if (onClearFocus) onClearFocus();
      } else if (selected) {
        const stillThere = list.find((it) => it.op_id === selected.op_id);
        if (stillThere) {
          await openDetail(stillThere.op_id);
        } else {
          setSelected(null);
        }
      }
    } catch (err) {
      pushToast(err.message || "Failed to load approvals", true);
    } finally {
      setLoading(false);
    }
  }

  async function openDetail(opID) {
    try {
      const detail = await apiFetch(
        `/api/v1/approvals/${encodeURIComponent(opID)}`
      );
      setSelected(detail);
      setEditing(false);
      setEditText(detail.intent_preview?.text || detail.intent_preview?.caption || "");
      setScheduleAt(detail.scheduled_at ? detail.scheduled_at.slice(0, 16) : "");
    } catch (err) {
      pushToast(err.message || "Failed to load operation detail", true);
    }
  }

  useEffect(() => {
    loadApprovals();
  }, [refreshToken, focusOpID]);

  async function submitDecision(op, decision, extra = {}) {
    if (readonly) {
      pushToast("Read-only mode: decisions are disabled", true);
      return;
    }
    try {
      await apiFetch(
        `/api/v1/approvals/${encodeURIComponent(op.op_id)}/decision`,
        {
          method: "POST",
          body: {
            decision,
            expected_digest: op.payload_digest,
            ...extra,
          },
        }
      );
      pushToast(`Operation ${op.short_id || op.op_id}: ${decision}d`);
      setDestructiveModal(null);
      setReauthInput("");
      await loadApprovals();
    } catch (err) {
      pushToast(err.message || `Failed to ${decision} operation`, true);
    }
  }

  async function handleBatchApproveSafe() {
    const safeOps = items.filter(
      (it) => checked[it.op_id] && it.safety_class !== "destructive"
    );
    if (safeOps.length === 0) return;
    let okCount = 0;
    for (const op of safeOps) {
      try {
        await apiFetch(
          `/api/v1/approvals/${encodeURIComponent(op.op_id)}/decision`,
          {
            method: "POST",
            body: {
              decision: "approve",
              expected_digest: op.payload_digest,
            },
          }
        );
        okCount++;
      } catch (err) {
        pushToast(`${op.short_id}: ${err.message}`, true);
      }
    }
    setChecked({});
    pushToast(`Approved ${okCount} non-destructive operation(s)`);
    await loadApprovals();
  }

  async function handleEditReprepare() {
    if (!selected) return;
    try {
      const res = await apiFetch(
        `/api/v1/approvals/${encodeURIComponent(selected.op_id)}/decision`,
        {
          method: "POST",
          body: {
            decision: "edit_reprepare",
            expected_digest: selected.payload_digest,
            edited_text: editText,
          },
        }
      );
      pushToast(`Re-prepared fresh operation ${res.op_id}`);
      setEditing(false);
      await loadApprovals();
      if (res.op_id) await openDetail(res.op_id);
    } catch (err) {
      pushToast(err.message || "Edit & Re-Prepare failed", true);
    }
  }

  const selectedSafeCount = items.filter(
    (it) => checked[it.op_id] && it.safety_class !== "destructive"
  ).length;

  return html`
    <section class="stack">
      <div class="card row-between">
        <div class="row">
          <strong>Pending Human Approvals</strong>
          <span class="badge badge-write">${items.length}</span>
        </div>
        <div class="row">
          ${selectedSafeCount > 0
            ? html`
                <button
                  type="button"
                  class="btn btn-primary"
                  disabled=${readonly}
                  onClick=${handleBatchApproveSafe}
                >
                  Approve ${selectedSafeCount} Selected (Safe)
                </button>
              `
            : null}
          <button type="button" class="btn" onClick=${loadApprovals}>
            Refresh
          </button>
        </div>
      </div>

      <div class="split-grid">
        <div class="stack">
          ${loading
            ? html`<div class="card muted">Loading approval queue…</div>`
            : items.length === 0
            ? html`<div class="card muted">No pending operations awaiting confirmation.</div>`
            : items.map((op) => {
                const prev = untrustedText(op.preview);
                const isDestructive = op.safety_class === "destructive";
                return html`
                  <article key=${op.op_id} class="card stack">
                    <div class="row-between">
                      <div class="row">
                        ${!isDestructive
                          ? html`
                              <input
                                type="checkbox"
                                aria-label=${`Select ${op.op_id}`}
                                checked=${Boolean(checked[op.op_id])}
                                onChange=${(e) =>
                                  setChecked({
                                    ...checked,
                                    [op.op_id]: e.target.checked,
                                  })}
                              />
                            `
                          : null}
                        <span
                          class=${`badge ${
                            isDestructive ? "badge-destructive" : "badge-write"
                          }`}
                        >
                          ${op.safety_class}
                        </span>
                        <span class="mono">${op.kind}</span>
                      </div>
                      <span class="mono muted"
                        >sha256:${shortDigest(op.payload_digest)}</span
                      >
                    </div>

                    <div class="preview-box">${prev.text}</div>

                    <div class="row-between">
                      <div class="row">
                        <span
                          class="badge badge-untrusted"
                          data-untrusted="meta"
                          >untrusted:meta</span
                        >
                        <span class="muted"
                          >Expires ${formatDateTime(op.expires_at)}</span
                        >
                      </div>
                      <button
                        type="button"
                        class="btn"
                        onClick=${() => openDetail(op.op_id)}
                      >
                        Inspect
                      </button>
                    </div>
                  </article>
                `;
              })}
        </div>

        <div class="card stack">
          ${!selected
            ? html`<div class="muted">
                Select a pending operation to inspect its digest, preview, media,
                and confirm or reject.
              </div>`
            : html`
                <div class="row-between">
                  <div class="row">
                    <strong>${selected.op_id}</strong>
                    <span
                      class=${`badge ${
                        selected.safety_class === "destructive"
                          ? "badge-destructive"
                          : "badge-write"
                      }`}
                    >
                      ${selected.safety_class}
                    </span>
                  </div>
                  <span class="mono muted"
                    >digest: ${shortDigest(selected.payload_digest)}</span
                  >
                </div>

                <div class="row">
                  <span class="badge badge-local">${selected.kind}</span>
                  <span class="muted">Account: ${selected.account}</span>
                  <span class="badge badge-untrusted" data-untrusted="meta"
                    >untrusted:meta</span
                  >
                </div>

                <div class="preview-box">
                  ${untrustedText(selected.preview).text}
                </div>

                ${selected.intent_preview?.first_comment
                  ? html`
                      <div class="stack">
                        <strong class="muted">Atomic First Comment</strong>
                        <div class="preview-box">
                          ${selected.intent_preview.first_comment}
                        </div>
                      </div>
                    `
                  : null}

                ${Array.isArray(selected.media_refs) &&
                selected.media_refs.length > 0
                  ? html`
                      <div class="stack">
                        <strong class="muted">Media Attachments</strong>
                        ${selected.media_refs.map((m, idx) => {
                          const extHref = safeHref(m.url);
                          return html`
                            <div key=${idx} class="stack">
                              ${m.staged_id
                                ? html`<img
                                    class="media-thumb"
                                    src=${`/api/v1/media/${encodeURIComponent(
                                      m.staged_id
                                    )}`}
                                    alt=${m.alt_text || "Staged media preview"}
                                  />`
                                : extHref
                                ? html`<a
                                    href=${extHref}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    >External Media (${m.kind || "media"})</a
                                  >`
                                : html`<span class="muted"
                                    >Media ref (${m.kind || "media"})</span
                                  >`}
                            </div>
                          `;
                        })}
                      </div>
                    `
                  : null}

                ${editing
                  ? html`
                      <div class="field">
                        <label>Edit Copy &amp; Re-Prepare (mints fresh op_id &amp; digest)</label>
                        <textarea
                          class="textarea"
                          value=${editText}
                          onInput=${(e) => setEditText(e.target.value)}
                        ></textarea>
                        <div class="row">
                          <button
                            type="button"
                            class="btn btn-primary"
                            disabled=${readonly}
                            onClick=${handleEditReprepare}
                          >
                            Cancel Old &amp; Re-Prepare
                          </button>
                          <button
                            type="button"
                            class="btn"
                            onClick=${() => setEditing(false)}
                          >
                            Cancel Edit
                          </button>
                        </div>
                      </div>
                    `
                  : null}

                ${selected.safety_class !== "destructive"
                  ? html`
                      <div class="field">
                        <label>Optional Schedule Time (UTC)</label>
                        <div class="row">
                          <input
                            class="input"
                            type="datetime-local"
                            value=${scheduleAt}
                            onInput=${(e) => setScheduleAt(e.target.value)}
                          />
                          <button
                            type="button"
                            class="btn"
                            disabled=${readonly || !scheduleAt}
                            onClick=${() =>
                              submitDecision(selected, "schedule", {
                                schedule_at: new Date(scheduleAt + "Z").toISOString(),
                              })}
                          >
                            Schedule
                          </button>
                        </div>
                      </div>
                    `
                  : null}

                <div class="row">
                  ${selected.safety_class === "destructive"
                    ? html`
                        <button
                          type="button"
                          class="btn btn-danger"
                          disabled=${readonly}
                          onClick=${() => {
                            setDestructiveModal(selected);
                            setReauthInput("");
                          }}
                        >
                          Confirm Destructive Action…
                        </button>
                      `
                    : html`
                        <button
                          type="button"
                          class="btn btn-primary"
                          disabled=${readonly}
                          onClick=${() => submitDecision(selected, "approve")}
                        >
                          Approve &amp; Queue
                        </button>
                      `}
                  <button
                    type="button"
                    class="btn"
                    disabled=${readonly}
                    onClick=${() => submitDecision(selected, "reject")}
                  >
                    Reject
                  </button>
                  ${selected.safety_class !== "destructive" && !editing
                    ? html`
                        <button
                          type="button"
                          class="btn"
                          disabled=${readonly}
                          onClick=${() => setEditing(true)}
                        >
                          Edit Copy &amp; Re-Prepare
                        </button>
                      `
                    : null}
                </div>
              `}
        </div>
      </div>

      ${destructiveModal
        ? html`
            <div class="modal-backdrop" role="dialog" aria-modal="true">
              <div class="modal-card stack">
                <h3>Confirm Irreversible Destructive Operation</h3>
                <p class="muted">
                  This action cannot be undone and cannot be scheduled. Type the
                  exact confirmation phrase below to authorize execution:
                </p>
                <div class="preview-box mono">
                  ${destructiveModal.reauth_phrase}
                </div>
                <input
                  class="input mono"
                  type="text"
                  placeholder=${destructiveModal.reauth_phrase}
                  value=${reauthInput}
                  onInput=${(e) => setReauthInput(e.target.value)}
                />
                <div class="row-between">
                  <button
                    type="button"
                    class="btn"
                    onClick=${() => setDestructiveModal(null)}
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger"
                    disabled=${reauthInput.trim() !==
                    destructiveModal.reauth_phrase}
                    onClick=${() =>
                      submitDecision(destructiveModal, "approve", {
                        reauth_confirm: reauthInput.trim(),
                      })}
                  >
                    Execute Permanent Action
                  </button>
                </div>
              </div>
            </div>
          `
        : null}
    </section>
  `;
}
