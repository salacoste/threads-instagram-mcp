import { h, render } from "../../vendor/preact.mjs";
import { useEffect, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import {
  formatDateTime,
  shortDigest,
  untrustedText,
} from "../sanitize.mjs";
import { initStudioTheme } from "../theme.mjs";

const html = htm.bind(h);

function extractReviewTokenFromPath() {
  if (typeof window === "undefined") return "";
  const parts = window.location.pathname.split("/").filter(Boolean);
  const idx = parts.indexOf("review");
  if (idx >= 0 && idx + 1 < parts.length) {
    return decodeURIComponent(parts[idx + 1]);
  }
  return "";
}

function readReviewCSRFCookie() {
  if (typeof document === "undefined") return "";
  const pairs = String(document.cookie || "").split(";");
  for (const pair of pairs) {
    const idx = pair.indexOf("=");
    if (idx < 0) continue;
    const key = pair.slice(0, idx).trim();
    if (key === "tim_review_csrf") {
      return decodeURIComponent(pair.slice(idx + 1).trim());
    }
  }
  return "";
}

export function ClientReviewView({ token: propToken } = {}) {
  const token = propToken || extractReviewTokenFromPath();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [meta, setMeta] = useState({
    label: "",
    expires_at: "",
    allow_approve: false,
    allow_request_changes: false,
    csrf_token: "",
  });
  const [items, setItems] = useState([]);
  const [notes, setNotes] = useState({});
  const [busy, setBusy] = useState({});
  const [notice, setNotice] = useState("");

  async function loadReview() {
    if (!token) {
      setError("Invalid review link.");
      setLoading(false);
      return;
    }
    setLoading(true);
    setError("");
    try {
      const res = await fetch(`/api/v1/review/${encodeURIComponent(token)}`, {
        method: "GET",
        credentials: "same-origin",
        headers: { Accept: "application/json" },
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        setError(data.message || `Review link unavailable (${res.status})`);
        setItems([]);
        return;
      }
      setMeta({
        label: data.label || "Content Review",
        expires_at: data.expires_at || "",
        allow_approve: Boolean(data.allow_approve),
        allow_request_changes: Boolean(data.allow_request_changes),
        csrf_token: data.csrf_token || "",
      });
      setItems(Array.isArray(data.items) ? data.items : []);
    } catch {
      setError("Unable to load review items. Please check your connection.");
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    initStudioTheme();
  }, []);

  useEffect(() => {
    loadReview();
  }, [token]);

  async function submitDecision(item, action) {
    const note = String(notes[item.op_id] || "").trim();
    if (action === "request_changes" && !note) {
      setNotice("Please enter a revision note before requesting changes.");
      return;
    }
    setBusy((prev) => ({ ...prev, [item.op_id]: true }));
    setNotice("");
    try {
      const csrf = readReviewCSRFCookie() || meta.csrf_token;
      const body =
        action === "approve"
          ? {
              op_id: item.op_id,
              action: "approve",
              expected_digest: item.payload_digest,
            }
          : {
              op_id: item.op_id,
              action: "request_changes",
              note,
            };
      const res = await fetch(
        `/studio/review/${encodeURIComponent(token)}/decision`,
        {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "Content-Type": "application/json",
            "X-CSRF-Token": csrf,
          },
          body: JSON.stringify(body),
        }
      );
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        setNotice(data.message || `Action failed (${res.status})`);
        return;
      }
      if (action === "approve") {
        setNotice(`Approved ${item.short_id || item.op_id}.`);
      } else {
        setNotice(`Change request recorded for ${item.short_id || item.op_id}.`);
        setNotes((prev) => ({ ...prev, [item.op_id]: "" }));
      }
      await loadReview();
    } catch {
      setNotice("Network error while submitting decision.");
    } finally {
      setBusy((prev) => ({ ...prev, [item.op_id]: false }));
    }
  }

  if (loading) {
    return html`
      <main class="review-shell">
        <section class="panel">
          <h1>Client Review</h1>
          <p class="muted">Loading scoped content previews...</p>
        </section>
      </main>
    `;
  }

  if (error) {
    return html`
      <main class="review-shell">
        <section class="panel">
          <h1>Review Unavailable</h1>
          <p class="muted">${error}</p>
        </section>
      </main>
    `;
  }

  return html`
    <main class="review-shell">
      <header class="panel review-header">
        <h1>${meta.label || "Client Content Review"}</h1>
        <p class="muted">
          Scoped review link${meta.expires_at
            ? ` · Expires ${formatDateTime(meta.expires_at)}`
            : ""}
        </p>
        ${notice ? html`<p class="badge badge-local">${notice}</p>` : null}
      </header>

      ${items.length === 0
        ? html`<section class="panel"><p class="muted">No items available in this review scope.</p></section>`
        : items.map((item) => {
            const preview = untrustedText(item.preview);
            const isPrepared = item.phase === "PREPARED";
            const isBusy = Boolean(busy[item.op_id]);
            const copy =
              item.intent_preview?.caption ||
              item.intent_preview?.text ||
              preview.text;
            const firstComment = item.intent_preview?.first_comment || "";

            return html`
              <article class="panel review-card" key=${item.op_id}>
                <div class="review-card-head">
                  <strong>${item.intent_preview?.platform || "social"} · ${item.kind}</strong>
                  <span
                    class=${`badge ${
                      item.phase === "PREPARED" ? "badge-write" : "badge-local"
                    }`}
                    >${item.phase}</span
                  >
                </div>
                <p class="muted">
                  ID: ${item.short_id || item.op_id} · Digest: ${shortDigest(item.payload_digest)}
                  ${item.scheduled_at
                    ? ` · Scheduled ${formatDateTime(item.scheduled_at)}`
                    : ""}
                </p>

                <div class="untrusted-box" data-untrusted="meta">
                  <p>${copy}</p>
                </div>

                ${firstComment
                  ? html`
                      <div class="untrusted-box" data-untrusted="meta">
                        <strong>First Comment:</strong>
                        <p>${firstComment}</p>
                      </div>
                    `
                  : null}

                <div class="review-actions">
                  ${meta.allow_approve
                    ? html`
                        <button
                          type="button"
                          class="btn btn-primary"
                          disabled=${isBusy || !isPrepared}
                          onClick=${() => submitDecision(item, "approve")}
                        >
                          ${isPrepared ? "Approve" : `Status: ${item.phase}`}
                        </button>
                      `
                    : null}
                </div>

                ${meta.allow_request_changes
                  ? html`
                      <div class="review-feedback">
                        <label>
                          Request Changes
                          <textarea
                            class="textarea"
                            rows="2"
                            placeholder="Add revision notes for the agency..."
                            value=${notes[item.op_id] || ""}
                            onInput=${(e) =>
                              setNotes((prev) => ({
                                ...prev,
                                [item.op_id]: e.target.value,
                              }))}
                          ></textarea>
                        </label>
                        <button
                          type="button"
                          class="btn"
                          disabled=${isBusy}
                          onClick=${() => submitDecision(item, "request_changes")}
                        >
                          Request Changes
                        </button>
                      </div>
                    `
                  : null}
              </article>
            `;
          })}
    </main>
  `;
}

if (typeof document !== "undefined") {
  const root = document.getElementById("review-root");
  if (root) {
    initStudioTheme();
    render(html`<${ClientReviewView} />`, root);
  }
}
