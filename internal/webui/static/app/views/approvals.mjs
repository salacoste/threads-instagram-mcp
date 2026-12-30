import { h } from "../../vendor/preact.mjs";
import { useEffect, useRef, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import {
  formatDateTime,
  safeHref,
  shortDigest,
  untrustedText,
} from "../sanitize.mjs";

const html = htm.bind(h);

const DECISION_VERBS = {
  approve: "approved",
  reject: "rejected",
  schedule: "scheduled",
};

const EDITABLE_KINDS = new Set(["post", "quote", "ig_publish"]);

function toDateTimeLocalUTC(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return String(iso).slice(0, 16);
  }
  return d.toISOString().slice(0, 16);
}

export function ApprovalsView({
  refreshToken,
  focusOpID,
  initialScheduleAt,
  onClearFocus,
}) {
  const [items, setItems] = useState([]);
  const [selected, setSelected] = useState(null);
  const [loading, setLoading] = useState(true);
  const [checked, setChecked] = useState({});
  const [scheduleAt, setScheduleAt] = useState("");
  const [editText, setEditText] = useState("");
  const [editing, setEditing] = useState(false);
  const [destructiveModal, setDestructiveModal] = useState(null);
  const [reauthInput, setReauthInput] = useState("");
  const selectedIdRef = useRef("");

  const sess = sessionState.value;
  const readonly = Boolean(sess.readonly);

  async function loadApprovals() {
    setLoading(true);
    try {
      const res = await apiFetch("/api/v1/approvals");
      const list = Array.isArray(res.items) ? res.items : [];
      setItems(list);
      if (focusOpID) {
        await openDetail(focusOpID, {
          preserveLocal: false,
          overrideScheduleAt: initialScheduleAt || "",
        });
        if (onClearFocus) onClearFocus();
      } else if (selectedIdRef.current) {
        const stillThere = list.find(
          (it) => it.op_id === selectedIdRef.current
        );
        if (stillThere) {
          await openDetail(stillThere.op_id, { preserveLocal: true });
        } else {
          selectedIdRef.current = "";
          setSelected(null);
          setEditing(false);
        }
      }
    } catch (err) {
      pushToast(err.message || "Failed to load approvals", true);
    } finally {
      setLoading(false);
    }
  }

  async function openDetail(
    opID,
    { preserveLocal = false, overrideScheduleAt = "" } = {}
  ) {
    try {
      const detail = await apiFetch(
        `/api/v1/approvals/${encodeURIComponent(opID)}`
      );
      const sameOp = selectedIdRef.current === detail.op_id;
      selectedIdRef.current = detail.op_id;
      setSelected(detail);
      if (!preserveLocal || !sameOp) {
        setEditing(false);
        setEditText(
          detail.intent_preview?.text || detail.intent_preview?.caption || ""
        );
        setScheduleAt(
          toDateTimeLocalUTC(overrideScheduleAt || detail.scheduled_at || "")
        );
      }
    } catch (err) {
      pushToast(err.message || "Failed to load operation detail", true);
    }
  }

  useEffect(() => {
    loadApprovals();
  }, [refreshToken, focusOpID, initialScheduleAt]);

  useEffect(() => {
    if (!destructiveModal) return;
    function onKeyDown(e) {
      if (e.key === "Escape") {
        setDestructiveModal(null);
        setReauthInput("");
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [destructiveModal]);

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
      const verb = DECISION_VERBS[decision] || `${decision}d`;
      pushToast(`Operation ${op.op_id}: ${verb}`);
      setDestructiveModal(null);
      setReauthInput("");
      await loadApprovals();
    } catch (err) {
      pushToast(err.message || `Failed to ${decision} operation`, true);
    }
  }

  function handleScheduleSubmit() {
    if (!selected || !scheduleAt) return;
    const raw = scheduleAt.endsWith("Z") ? scheduleAt : `${scheduleAt}Z`;
    const d = new Date(raw);
    if (Number.isNaN(d.getTime())) {
      pushToast("Invalid schedule date/time format", true);
      return;
    }
    submitDecision(selected, "schedule", {
      schedule_at: d.toISOString(),
    });
  }

  async function handleBatchApproveSafe() {
    const safeOps = items.filter(
      (it) => checked[it.op_id] && it.safety_class !== "destructive"
    );
    if (safeOps.length === 0) return;
    let okCount = 0;
    let failCount = 0;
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
        failCount++;
        pushToast(`${op.op_id}: ${err.message}`, true);
      }
    }
    setChecked({});
    if (okCount === 0 && failCount > 0) {
      pushToast(`Failed to approve ${failCount} operation(s)`, true);
    } else if (failCount > 0) {
      pushToast(
        `Approved ${okCount} operation(s); ${failCount} failed`,
        true
      );
    } else {
      pushToast(`Approved ${okCount} non-destructive operation(s)`);
    }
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
      if (res.op_id) await openDetail(res.op_id, { preserveLocal: false });
    } catch (err) {
      pushToast(err.message || "Edit & Re-Prepare failed", true);
    }
  }

  const selectedSafeCount = items.filter(
    (it) => checked[it.op_id] && it.safety_class !== "destructive"
  ).length;
  const canEditSelected = Boolean(
    selected &&
      selected.safety_class !== "destructive" &&
      EDITABLE_KINDS.has(selected.kind)
  );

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
                        onClick=${() =>
                          openDetail(op.op_id, { preserveLocal: false })}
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

                ${editing && canEditSelected
                  ? html`
                      <div class="field">
                        <label>Edit Copy & Re-Prepare (mints fresh op_id & digest)</label>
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
                            Cancel Old & Re-Prepare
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
                            class="input input-datetime"
                            type="datetime-local"
                            value=${scheduleAt}
                            onInput=${(e) => setScheduleAt(e.target.value)}
                          />
                          <button
                            type="button"
                            class="btn"
                            disabled=${readonly || !scheduleAt}
                            onClick=${handleScheduleSubmit}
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
                          Approve & Queue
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
                  ${canEditSelected && !editing
                    ? html`
                        <button
                          type="button"
                          class="btn"
                          disabled=${readonly}
                          onClick=${() => setEditing(true)}
                        >
                          Edit Copy & Re-Prepare
                        </button>
                      `
                    : null}
                </div>

                ${Array.isArray(selected.events) && selected.events.length > 0
                  ? html`
                      <div class="stack">
                        <strong class="muted">Audit & Revision Timeline</strong>
                        ${selected.events.map((ev, idx) => {
                          const detail = ev.detail || {};
                          const note = detail.note || "";
                          const reason = detail.reason || "";
                          const channel = detail.channel || "";
                          const errCode = detail.error_code || "";
                          const isClient = String(ev.actor || "").startsWith(
                            "client_review:"
                          );
                          const transition =
                            ev.from && ev.to && ev.from !== ev.to
                              ? `${ev.from} -> ${ev.to}`
                              : ev.to || ev.from || "event";
                          const metaParts = [
                            channel ? `channel=${channel}` : "",
                            errCode ? `error=${errCode}` : "",
                          ].filter(Boolean);
                          return html`
                            <div
                              key=${`${ev.at || idx}-${idx}`}
                              class="preview-box stack"
                            >
                              <div class="row-between">
                                <div class="row">
                                  <span
                                    class=${`badge ${
                                      isClient ? "badge-write" : "badge-local"
                                    }`}
                                  >
                                    ${transition}
                                  </span>
                                  <span class="mono muted"
                                    >${ev.actor || "system"}</span
                                  >
                                </div>
                                <span class="muted"
                                  >${formatDateTime(ev.at)}</span
                                >
                              </div>
                              ${note
                                ? html`<div data-untrusted="client">
                                    ${note}
                                  </div>`
                                : null}
                              ${reason
                                ? html`<div class="muted">
                                    Reason: ${reason}
                                  </div>`
                                : null}
                              ${metaParts.length > 0
                                ? html`<div class="mono muted">
                                    ${metaParts.join(" · ")}
                                  </div>`
                                : null}
                            </div>
                          `;
                        })}
                      </div>
                    `
                  : null}
              `}
        </div>
      </div>

      ${destructiveModal
        ? html`
            <div
              class="modal-backdrop"
              role="dialog"
              aria-modal="true"
              onClick=${(e) => {
                if (e.target === e.currentTarget) {
                  setDestructiveModal(null);
                  setReauthInput("");
                }
              }}
            >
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
                    onClick=${() => {
                      setDestructiveModal(null);
                      setReauthInput("");
                    }}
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
