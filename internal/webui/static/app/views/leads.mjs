import { h } from "../../vendor/preact.mjs";
import { useEffect, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import { formatDateTime, untrustedText } from "../sanitize.mjs";

const html = htm.bind(h);

export function LeadsView({ refreshToken }) {
  const [leads, setLeads] = useState([]);
  const [loading, setLoading] = useState(true);
  const [filters, setFilters] = useState({
    account: "",
    tag: "",
    has_email: false,
    consent_only: false,
  });
  const [tagDrafts, setTagDrafts] = useState({});
  const [selectedLead, setSelectedLead] = useState(null);
  const [eraseTarget, setEraseTarget] = useState(null);
  const [erasePhrase, setErasePhrase] = useState("");
  const [dlqOpen, setDlqOpen] = useState(false);
  const [dlqItems, setDlqItems] = useState([]);

  const readonly = Boolean(sessionState.value.readonly);

  function buildQuery() {
    const qs = new URLSearchParams();
    if (filters.account.trim()) qs.set("account", filters.account.trim());
    if (filters.tag.trim()) qs.set("tag", filters.tag.trim());
    if (filters.has_email) qs.set("has_email", "true");
    if (filters.consent_only) qs.set("consent_only", "true");
    const s = qs.toString();
    return s ? `?${s}` : "";
  }

  async function loadLeads() {
    setLoading(true);
    try {
      const res = await apiFetch(`/api/v1/leads${buildQuery()}`);
      setLeads(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      pushToast(err.message || "Failed to load CRM leads", true);
    } finally {
      setLoading(false);
    }
  }

  async function loadDLQ() {
    try {
      const res = await apiFetch("/api/v1/outbox/dlq");
      setDlqItems(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      pushToast(err.message || "Failed to load outbox DLQ", true);
    }
  }

  useEffect(() => {
    loadLeads();
    loadDLQ();
  }, [refreshToken]);

  async function handleAddTag(contactID) {
    if (readonly) return;
    const tag = (tagDrafts[contactID] || "").trim();
    if (!tag) return;
    try {
      const updated = await apiFetch(`/api/v1/leads/${encodeURIComponent(contactID)}/tags`, {
        method: "POST",
        body: { tag },
      });
      setTagDrafts({ ...tagDrafts, [contactID]: "" });
      setLeads(leads.map((l) => (l.contact_id === contactID ? updated : l)));
      if (selectedLead?.contact_id === contactID) setSelectedLead(updated);
      pushToast(`Added tag "${tag}"`);
    } catch (err) {
      pushToast(err.message || "Failed to add tag", true);
    }
  }

  async function handleRemoveTag(contactID, tag) {
    if (readonly) return;
    try {
      const updated = await apiFetch(`/api/v1/leads/${encodeURIComponent(contactID)}/tags`, {
        method: "DELETE",
        body: { tag },
      });
      setLeads(leads.map((l) => (l.contact_id === contactID ? updated : l)));
      if (selectedLead?.contact_id === contactID) setSelectedLead(updated);
      pushToast(`Removed tag "${tag}"`);
    } catch (err) {
      pushToast(err.message || "Failed to remove tag", true);
    }
  }

  async function confirmEraseGDPR() {
    if (readonly || !eraseTarget) return;
    try {
      await apiFetch(`/api/v1/leads/${encodeURIComponent(eraseTarget.contact_id)}`, {
        method: "DELETE",
        body: { confirm_phrase: erasePhrase.trim() },
      });
      pushToast(`GDPR erased contact ${eraseTarget.contact_id}`);
      if (selectedLead?.contact_id === eraseTarget.contact_id) setSelectedLead(null);
      setEraseTarget(null);
      setErasePhrase("");
      await loadLeads();
    } catch (err) {
      pushToast(err.message || "GDPR erase failed", true);
    }
  }

  async function handleReplayDLQ(itemID) {
    if (readonly) return;
    try {
      await apiFetch(`/api/v1/outbox/dlq/${encodeURIComponent(itemID)}/replay`, {
        method: "POST",
      });
      pushToast(`Queued DLQ item ${itemID} for replay`);
      await loadDLQ();
    } catch (err) {
      pushToast(err.message || "DLQ replay failed", true);
    }
  }

  const csvExportHref = `/api/v1/leads/export.csv${buildQuery()}`;

  return html`
    <section class="stack">
      <div class="card stack">
        <div class="row-between">
          <strong>CRM Leads (${leads.length})</strong>
          <div class="row">
            <a class="btn" href=${csvExportHref} download="crm-leads.csv">Export CSV</a>
            <button
              type="button"
              class="btn"
              onClick=${() => {
                setDlqOpen(true);
                loadDLQ();
              }}
            >
              Webhook DLQ (${dlqItems.length})
            </button>
          </div>
        </div>

        <div class="row">
          <div class="field">
            <label>Account</label>
            <input
              class="input"
              type="text"
              placeholder="account_id"
              value=${filters.account}
              onInput=${(e) => setFilters({ ...filters, account: e.target.value })}
            />
          </div>
          <div class="field">
            <label>Tag</label>
            <input
              class="input"
              type="text"
              placeholder="guide-lead"
              value=${filters.tag}
              onInput=${(e) => setFilters({ ...filters, tag: e.target.value })}
            />
          </div>
          <label class="row muted">
            <input
              type="checkbox"
              checked=${filters.has_email}
              onChange=${(e) => setFilters({ ...filters, has_email: e.target.checked })}
            />
            Has Email
          </label>
          <label class="row muted">
            <input
              type="checkbox"
              checked=${filters.consent_only}
              onChange=${(e) => setFilters({ ...filters, consent_only: e.target.checked })}
            />
            Consented Only
          </label>
          <button type="button" class="btn btn-primary" onClick=${loadLeads}>Apply Filters</button>
        </div>
      </div>

      <div class="card">
        ${loading
          ? html`<div class="muted">Loading leads…</div>`
          : leads.length === 0
          ? html`<div class="muted">No CRM leads match the current filters.</div>`
          : html`
              <table class="data-table">
                <thead>
                  <tr>
                    <th>Contact</th>
                    <th>Account</th>
                    <th>Masked Email</th>
                    <th>Consent</th>
                    <th>Tags</th>
                    <th>Actions</th>
                  </tr>
                </thead>
                <tbody>
                  ${leads.map((lead) => {
                    const handle = untrustedText(lead.handle);
                    return html`
                      <tr key=${lead.contact_id}>
                        <td>
                          <div class="row">
                            <span class="badge badge-untrusted" data-untrusted="meta">Meta</span>
                            <strong data-untrusted="meta">${handle.text || lead.contact_id}</strong>
                          </div>
                          <div class="mono muted">${lead.contact_id}</div>
                        </td>
                        <td class="mono">${lead.account_id}</td>
                        <td class="mono">${lead.masked_email || "—"}</td>
                        <td>
                          ${lead.consent_at
                            ? html`<span class="badge badge-read">Consented</span>
                                <div class="muted">${formatDateTime(lead.consent_at)}</div>`
                            : html`<span class="badge badge-local">None</span>`}
                        </td>
                        <td>
                          <div class="crm-pill-row">
                            ${(lead.tags || []).map(
                              (t) => html`
                                <span key=${t} class="crm-pill">
                                  ${t}
                                  <button
                                    type="button"
                                    class="crm-pill-x"
                                    disabled=${readonly}
                                    aria-label=${`Remove tag ${t}`}
                                    onClick=${() => handleRemoveTag(lead.contact_id, t)}
                                  >
                                    ×
                                  </button>
                                </span>
                              `
                            )}
                            <span class="crm-tag-add">
                              <input
                                class="input crm-tag-input"
                                type="text"
                                placeholder="+ tag"
                                disabled=${readonly}
                                value=${tagDrafts[lead.contact_id] || ""}
                                onInput=${(e) => setTagDrafts({ ...tagDrafts, [lead.contact_id]: e.target.value })}
                                onKeyDown=${(e) => {
                                  if (e.key === "Enter") {
                                    e.preventDefault();
                                    handleAddTag(lead.contact_id);
                                  }
                                }}
                              />
                              <button
                                type="button"
                                class="btn"
                                disabled=${readonly}
                                onClick=${() => handleAddTag(lead.contact_id)}
                              >
                                Add
                              </button>
                            </span>
                          </div>
                        </td>
                        <td>
                          <div class="row">
                            <button type="button" class="btn" onClick=${() => setSelectedLead(lead)}>Inspect</button>
                            <button
                              type="button"
                              class="btn btn-danger"
                              disabled=${readonly}
                              onClick=${() => {
                                setEraseTarget(lead);
                                setErasePhrase("");
                              }}
                            >
                              GDPR Erase
                            </button>
                          </div>
                        </td>
                      </tr>
                    `;
                  })}
                </tbody>
              </table>
            `}
      </div>

      ${selectedLead
        ? html`
            <div class="card stack">
              <div class="row-between">
                <strong>Contact Provenance: ${selectedLead.contact_id}</strong>
                <button type="button" class="btn" onClick=${() => setSelectedLead(null)}>Close</button>
              </div>
              <div class="row">
                <span class="badge badge-untrusted" data-untrusted="meta">Meta Handle</span>
                <span data-untrusted="meta">${untrustedText(selectedLead.handle).text || "—"}</span>
                <span class="mono muted">Email: ${selectedLead.masked_email || "—"}</span>
              </div>
              <div class="muted">
                Consent: ${selectedLead.consent_at || "none"} · Source: ${selectedLead.consent_source || "—"} · Flow: ${selectedLead.consent_flow_id || "—"}
              </div>
            </div>
          `
        : null}

      ${dlqOpen
        ? html`
            <div class="crm-drawer card stack">
              <div class="row-between">
                <strong>Webhook Outbox Dead-Letter Queue (${dlqItems.length})</strong>
                <div class="row">
                  <button type="button" class="btn" onClick=${loadDLQ}>Refresh</button>
                  <button type="button" class="btn" onClick=${() => setDlqOpen(false)}>Close</button>
                </div>
              </div>
              ${dlqItems.length === 0
                ? html`<div class="muted">No dead-lettered webhooks.</div>`
                : dlqItems.map(
                    (it) => html`
                      <div key=${it.id} class="crm-dlq-item card stack">
                        <div class="row-between">
                          <span class="mono"><strong>${it.id}</strong> · ${it.event_type}</span>
                          <span class="badge badge-destructive">${it.status} (${it.attempts}/${it.max_attempts})</span>
                        </div>
                        <div class="mono muted">${it.target_url}</div>
                        ${it.last_error ? html`<div class="muted">${it.last_error}</div>` : null}
                        <div class="row-between">
                          <span class="muted">${formatDateTime(it.updated_at)}</span>
                          <button
                            type="button"
                            class="btn btn-primary"
                            disabled=${readonly}
                            onClick=${() => handleReplayDLQ(it.id)}
                          >
                            Replay
                          </button>
                        </div>
                      </div>
                    `
                  )}
            </div>
          `
        : null}

      ${eraseTarget
        ? html`
            <div class="modal-backdrop">
              <div class="modal-card stack">
                <strong>GDPR Right-to-Erasure</strong>
                <p class="muted">
                  This permanently erases contact <code class="mono">${eraseTarget.contact_id}</code>,
                  cascades tags, nullifies session variables, cancels pending webhooks, and writes a PII-free audit entry.
                </p>
                <p class="muted">
                  Type <code class="mono">DELETE</code> or <code class="mono">${eraseTarget.contact_id}</code> to confirm.
                </p>
                <input
                  class="input mono"
                  type="text"
                  placeholder="Type DELETE"
                  value=${erasePhrase}
                  onInput=${(e) => setErasePhrase(e.target.value)}
                />
                <div class="row-between">
                  <button type="button" class="btn" onClick=${() => setEraseTarget(null)}>Cancel</button>
                  <button
                    type="button"
                    class="btn btn-danger"
                    disabled=${erasePhrase.trim() !== "DELETE" && erasePhrase.trim() !== eraseTarget.contact_id}
                    onClick=${confirmEraseGDPR}
                  >
                    Erase Contact Permanently
                  </button>
                </div>
              </div>
            </div>
          `
        : null}
    </section>
  `;
}
