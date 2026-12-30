import { h } from "../../vendor/preact.mjs";
import { useEffect, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import { formatDateTime } from "../sanitize.mjs";

const html = htm.bind(h);

const EMPTY_FORM = {
  id: "",
  platform: "threads",
  account: "",
  status: "idea",
  title: "",
  text: "",
  tags: "",
  notes: "",
  target_schedule_at: "",
  rawPayload: null,
};

export function DraftsView({ refreshToken, onPromoted }) {
  const [drafts, setDrafts] = useState([]);
  const [form, setForm] = useState(EMPTY_FORM);
  const [lint, setLint] = useState(null);
  const [loading, setLoading] = useState(true);

  const readonly = Boolean(sessionState.value.readonly);

  async function loadDrafts() {
    setLoading(true);
    try {
      const res = await apiFetch("/api/v1/drafts");
      setDrafts(Array.isArray(res.drafts) ? res.drafts : []);
    } catch (err) {
      pushToast(err.message || "Failed to load drafts", true);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadDrafts();
  }, [refreshToken]);

  function selectDraft(d) {
    const payload =
      d.payload && typeof d.payload === "object" ? { ...d.payload } : {};
    const bodyText =
      d.platform === "instagram"
        ? payload.caption || payload.text || ""
        : payload.text || payload.caption || "";
    setForm({
      id: d.id,
      platform: d.platform || "threads",
      account: d.account || "",
      status: d.status === "promoted" ? "ready" : d.status || "idea",
      title: d.title || "",
      text: bodyText,
      tags: Array.isArray(d.tags) ? d.tags.join(", ") : "",
      notes: d.notes || "",
      target_schedule_at: d.target_schedule_at || "",
      rawPayload: payload,
    });
    setLint(null);
  }

  function buildPayload() {
    const base =
      form.rawPayload && typeof form.rawPayload === "object"
        ? { ...form.rawPayload }
        : {};
    const payload =
      form.platform === "instagram"
        ? {
            kind: base.kind || "image",
            ...base,
            caption: form.text,
          }
        : {
            ...base,
            text: form.text,
          };
    const tags = form.tags
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    return {
      platform: form.platform,
      account: form.account.trim(),
      status: form.status,
      title: form.title,
      payload,
      tags,
      notes: form.notes,
      target_schedule_at: form.target_schedule_at.trim(),
    };
  }

  async function handleSave(e) {
    e.preventDefault();
    if (readonly) return;
    try {
      const body = buildPayload();
      const res = form.id
        ? await apiFetch(`/api/v1/drafts/${encodeURIComponent(form.id)}`, {
            method: "PUT",
            body,
          })
        : await apiFetch("/api/v1/drafts", { method: "POST", body });
      setLint(res.lint || null);
      const savedPayload =
        res.draft?.payload && typeof res.draft.payload === "object"
          ? { ...res.draft.payload }
          : body.payload;
      setForm({
        ...form,
        id: res.draft?.id || form.id,
        rawPayload: savedPayload,
      });
      pushToast(form.id ? "Draft updated" : "Draft created");
      await loadDrafts();
    } catch (err) {
      pushToast(err.message || "Failed to save draft", true);
    }
  }

  async function handleLint() {
    if (!form.id) {
      pushToast("Save the draft first to lint it", true);
      return;
    }
    try {
      const body = buildPayload();
      const res = await apiFetch(
        `/api/v1/drafts/${encodeURIComponent(form.id)}/lint`,
        {
          method: "POST",
          body: { payload: body.payload },
        }
      );
      setLint(res);
    } catch (err) {
      pushToast(err.message || "Lint failed", true);
    }
  }

  async function handleDelete(id) {
    if (readonly) return;
    try {
      await apiFetch(`/api/v1/drafts/${encodeURIComponent(id)}`, {
        method: "DELETE",
      });
      pushToast(`Deleted draft ${id}`);
      if (form.id === id) {
        setForm(EMPTY_FORM);
        setLint(null);
      }
      await loadDrafts();
    } catch (err) {
      pushToast(err.message || "Delete failed", true);
    }
  }

  async function handlePromote() {
    if (readonly || !form.id) return;
    try {
      const res = await apiFetch(
        `/api/v1/drafts/${encodeURIComponent(form.id)}/promote`,
        {
          method: "POST",
          body: {
            account: form.account.trim(),
            schedule_at: form.target_schedule_at.trim(),
          },
        }
      );
      pushToast(`Prepared operation ${res.op_id} for human approval`);
      await loadDrafts();
      if (onPromoted && res.op_id) {
        onPromoted(
          res.op_id,
          form.target_schedule_at.trim() || res.schedule_at || ""
        );
      }
    } catch (err) {
      pushToast(err.message || "Promote failed", true);
    }
  }

  return html`
    <section class="split-grid">
      <div class="card stack">
        <div class="row-between">
          <strong>Local Drafts (${drafts.length})</strong>
          <button
            type="button"
            class="btn"
            onClick=${() => {
              setForm(EMPTY_FORM);
              setLint(null);
            }}
          >
            New Draft
          </button>
        </div>

        ${loading
          ? html`<div class="muted">Loading drafts…</div>`
          : drafts.length === 0
          ? html`<div class="muted">No drafts yet. Create your first draft.</div>`
          : drafts.map(
              (d) => html`
                <div key=${d.id} class="card stack">
                  <div class="row-between">
                    <div class="row">
                      <span class="badge badge-local">${d.platform}</span>
                      <span class="badge badge-read">${d.status}</span>
                    </div>
                    <span class="muted">${formatDateTime(d.updated_at)}</span>
                  </div>
                  <strong>${d.title || d.id}</strong>
                  <div class="row-between">
                    <button
                      type="button"
                      class="btn"
                      onClick=${() => selectDraft(d)}
                    >
                      Edit
                    </button>
                    <button
                      type="button"
                      class="btn"
                      disabled=${readonly}
                      onClick=${() => handleDelete(d.id)}
                    >
                      Delete
                    </button>
                  </div>
                </div>
              `
            )}
      </div>

      <form class="card stack" onSubmit=${handleSave}>
        <div class="row-between">
          <strong>${form.id ? `Editing ${form.id}` : "New Draft"}</strong>
          ${form.id
            ? html`<button
                type="button"
                class="btn"
                onClick=${handleLint}
              >
                Run Linter
              </button>`
            : null}
        </div>

        <div class="row">
          <div class="field">
            <label>Platform</label>
            <select
              class="select"
              value=${form.platform}
              onChange=${(e) => setForm({ ...form, platform: e.target.value })}
            >
              <option value="threads">Threads</option>
              <option value="instagram">Instagram</option>
            </select>
          </div>
          <div class="field">
            <label>Status</label>
            <select
              class="select"
              value=${form.status}
              onChange=${(e) => setForm({ ...form, status: e.target.value })}
            >
              <option value="idea">Idea</option>
              <option value="ready">Ready</option>
            </select>
          </div>
          <div class="field">
            <label>Account</label>
            <input
              class="input"
              type="text"
              placeholder="@handle or account_id"
              value=${form.account}
              onInput=${(e) => setForm({ ...form, account: e.target.value })}
            />
          </div>
        </div>

        <div class="field">
          <label>Title</label>
          <input
            class="input"
            type="text"
            value=${form.title}
            onInput=${(e) => setForm({ ...form, title: e.target.value })}
          />
        </div>

        <div class="field">
          <label>${form.platform === "instagram" ? "Caption" : "Post Text"}</label>
          <textarea
            class="textarea"
            value=${form.text}
            onInput=${(e) => setForm({ ...form, text: e.target.value })}
          ></textarea>
        </div>

        <div class="row">
          <div class="field">
            <label>Tags (comma separated)</label>
            <input
              class="input"
              type="text"
              value=${form.tags}
              onInput=${(e) => setForm({ ...form, tags: e.target.value })}
            />
          </div>
          <div class="field">
            <label>Target Schedule (RFC3339)</label>
            <input
              class="input mono"
              type="text"
              placeholder="2026-12-30T14:00:00Z"
              value=${form.target_schedule_at}
              onInput=${(e) =>
                setForm({ ...form, target_schedule_at: e.target.value })}
            />
          </div>
        </div>

        <div class="field">
          <label>Notes</label>
          <textarea
            class="textarea"
            value=${form.notes}
            onInput=${(e) => setForm({ ...form, notes: e.target.value })}
          ></textarea>
        </div>

        <div class="row">
          <button
            type="submit"
            class="btn btn-primary"
            disabled=${readonly}
          >
            Save Draft
          </button>
          ${form.id
            ? html`
                <button
                  type="button"
                  class="btn"
                  disabled=${readonly}
                  onClick=${handlePromote}
                >
                  Promote to Approval Queue
                </button>
              `
            : null}
        </div>

        ${lint
          ? html`
              <div class="card stack">
                <div class="row-between">
                  <strong>Lint Report</strong>
                  <span
                    class=${`badge ${
                      lint.ok ? "badge-read" : "badge-destructive"
                    }`}
                  >
                    ${lint.ok ? "OK" : "Errors"} — ${lint.stats?.char_count || 0}/${lint.stats?.char_limit || 0} chars
                  </span>
                </div>
                ${(lint.errors || []).length > 0 ||
                (lint.warnings || []).length > 0
                  ? html`
                      <div class="lint-list">
                        ${(lint.errors || []).map(
                          (e, i) => html`<div
                            key=${`e-${i}`}
                            class="lint-item badge-destructive"
                          >
                            <strong>${e.code}:</strong> ${e.message}
                          </div>`
                        )}
                        ${(lint.warnings || []).map(
                          (w, i) => html`<div
                            key=${`w-${i}`}
                            class="lint-item badge-write"
                          >
                            <strong>${w.code}:</strong> ${w.message}
                          </div>`
                        )}
                      </div>
                    `
                  : null}
              </div>
            `
          : null}
      </form>
    </section>
  `;
}
