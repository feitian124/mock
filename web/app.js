(() => {
  "use strict";

  const $ = (sel) => document.querySelector(sel);
  const stateEl = $("#state");
  const cityEl = $("#city");
  const zipEl = $("#zip");
  const countEl = $("#count");
  const seedEl = $("#seed");
  const hintEl = $("#hint");
  const resultEl = $("#result");
  const toastEl = $("#toast");
  const savedListEl = $("#savedList");
  const savedEmptyEl = $("#savedEmpty");
  const clearSavedBtn = $("#clearSaved");
  const defaultHint = hintEl.textContent;
  const STORAGE_KEY = "usaddr.saved.v1";
  let toastTimer = null;

  function toast(msg) {
    toastEl.textContent = msg;
    toastEl.classList.add("show");
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => toastEl.classList.remove("show"), 1800);
  }

  async function api(path) {
    const res = await fetch(path, { headers: { Accept: "application/json" } });
    let data = null;
    try { data = await res.json(); } catch (_) { /* ignore */ }
    if (!res.ok) {
      const msg = data && data.error ? data.error.message : "Request failed (" + res.status + ")";
      throw new Error(msg);
    }
    return data;
  }

  function shorten(s, n) {
    s = String(s);
    return s.length > n ? s.slice(0, n - 1) + "…" : s;
  }

  function copyText(text, okMsg) {
    const done = () => toast(okMsg || "Copied");
    const fallback = () => {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.top = "0";
      ta.style.left = "0";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.focus();
      ta.select();
      try {
        document.execCommand("copy");
        done();
      } catch (_) {
        toast("Copy failed, please select the text manually");
      }
      ta.remove();
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(done).catch(fallback);
    } else {
      fallback();
    }
  }

  function el(tag, cls, text) {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function copyBtn(value, label) {
    const b = el("button", "copy", label || "Copy");
    b.type = "button";
    b.addEventListener("click", () => copyText(value, "Copied: " + shorten(value, 32)));
    return b;
  }

  function linkBtn(label, href) {
    const a = el("a", "link-btn", label);
    a.href = href;
    a.target = "_blank";
    a.rel = "noopener noreferrer";
    return a;
  }

  function fieldRow(label, display, copyVal) {
    const row = el("div", "row");
    row.appendChild(el("span", "k", label));
    row.appendChild(el("span", "v", display));
    row.appendChild(copyBtn(copyVal === undefined ? display : copyVal));
    return row;
  }

  // ---------- state / city cascading ----------

  function syncZipState() {
    zipEl.value = zipEl.value.replace(/\D/g, "").slice(0, 5);
    const full = zipEl.value.length === 5;
    const partial = zipEl.value.length > 0 && !full;
    stateEl.disabled = full;
    cityEl.disabled = full || !stateEl.value;
    if (full) {
      hintEl.textContent = "Filtering by ZIP " + zipEl.value + ".";
    } else if (partial) {
      hintEl.textContent = "ZIP must be 5 digits; complete it to filter by ZIP.";
    } else {
      hintEl.textContent = defaultHint;
    }
  }

  stateEl.addEventListener("change", async () => {
    const code = stateEl.value;
    cityEl.textContent = "";
    const all = el("option", null, "All cities");
    all.value = "";
    cityEl.appendChild(all);
    if (!code) {
      cityEl.disabled = true;
      return;
    }
    cityEl.disabled = true;
    try {
      const data = await api("/api/v1/states/" + encodeURIComponent(code) + "/cities");
      const frag = document.createDocumentFragment();
      for (const c of data.cities) {
        const o = el("option", null, c);
        o.value = c;
        frag.appendChild(o);
      }
      cityEl.appendChild(frag);
      cityEl.disabled = zipEl.value.length === 5;
    } catch (e) {
      toast(e.message);
    }
  });

  zipEl.addEventListener("input", syncZipState);
  seedEl.addEventListener("input", () => {
    seedEl.value = seedEl.value.replace(/[^\d-]/g, "");
  });

  // ---------- generation & rendering ----------

  async function generate() {
    const zip = zipEl.value.trim();
    const seed = seedEl.value.trim();
    const params = new URLSearchParams();
    if (zip.length === 5) {
      params.set("zip", zip);
    } else if (zip.length > 0) {
      toast("ZIP must be 5 digits");
      return;
    } else {
      if (stateEl.value) params.set("state", stateEl.value);
      if (stateEl.value && cityEl.value) params.set("city", cityEl.value);
    }
    params.set("count", countEl.value);
    if (/^-?\d+$/.test(seed)) {
      params.set("seed", seed);
    } else if (seed) {
      toast("Seed must be an integer");
      return;
    }

    const btn = $("#generate");
    btn.disabled = true;
    btn.textContent = "Generating…";
    try {
      const data = await api("/api/v1/random?" + params.toString());
      renderResult(data);
    } catch (e) {
      toast(e.message);
    } finally {
      btn.disabled = false;
      btn.textContent = "Generate address";
    }
  }

  function renderResult(data) {
    resultEl.textContent = "";

    const bar = el("div", "result-bar");
    const ops = el("div", "actions");
    const reuse = el("button", "btn ghost small", "Reproduce with this seed");
    reuse.type = "button";
    reuse.addEventListener("click", () => {
      seedEl.value = String(data.seed);
      generate();
    });
    ops.appendChild(reuse);
    ops.appendChild(copyBtn(String(data.seed), "Copy seed"));
    bar.appendChild(ops);
    resultEl.appendChild(bar);

    for (const a of data.addresses) {
      resultEl.appendChild(createCard(a, data.seed));
    }
  }

  function createCard(a, seed) {
    const card = el("article", "card");

    const head = el("div", "card-full");
    head.appendChild(el("code", "single", a.single_line));
    const actions = el("div", "actions");
    actions.appendChild(copyBtn(a.single_line, "Copy full address"));
    actions.appendChild(copyBtn(a.multiline, "Copy multiline"));
    actions.appendChild(linkBtn("Google Maps", "https://www.google.com/maps/search/?api=1&query=" + encodeURIComponent(a.single_line)));
    actions.appendChild(linkBtn("OpenStreetMap", "https://www.openstreetmap.org/search?query=" + encodeURIComponent(a.single_line)));
    const saveBtn = el("button", "btn ghost small", "Save");
    saveBtn.type = "button";
    saveBtn.addEventListener("click", () => saveAddress(a));
    actions.appendChild(saveBtn);
    head.appendChild(actions);
    card.appendChild(head);

    const fields = el("div", "fields");
    fields.appendChild(fieldRow("AddressLine1", a.address_line1));
    if (a.address_line2) fields.appendChild(fieldRow("AddressLine2", a.address_line2));
    fields.appendChild(fieldRow("City", a.city));
    fields.appendChild(fieldRow("State", a.state + " · " + a.state_name, a.state));
    fields.appendChild(fieldRow("PostalCode", a.postal_code));
    if (a.county) fields.appendChild(fieldRow("County", a.county));
    if (a.latitude !== undefined && a.latitude !== null && a.longitude !== undefined && a.longitude !== null) {
      fields.appendChild(fieldRow("Coordinates", a.latitude.toFixed(5) + ", " + a.longitude.toFixed(5)));
    }
    card.appendChild(fields);

    const foot = el("div", "card-foot");
    foot.appendChild(el("span", "muted small", "id " + a.id + " · seed " + seed));
    card.appendChild(foot);
    return card;
  }

  // ---------- saved addresses (localStorage only) ----------

  function loadSaved() {
    try {
      const arr = JSON.parse(localStorage.getItem(STORAGE_KEY) || "[]");
      return Array.isArray(arr) ? arr : [];
    } catch (_) {
      return [];
    }
  }

  function storeSaved(arr) {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(arr.slice(0, 200)));
    } catch (_) { /* quota or privacy mode */ }
  }

  function saveAddress(a) {
    const arr = loadSaved();
    if (arr.some((x) => x.source_id === a.source_id && x.single_line === a.single_line)) {
      toast("Already saved");
      return;
    }
    arr.unshift({
      id: a.id,
      source_id: a.source_id,
      single_line: a.single_line,
      multiline: a.multiline,
      address: a,
      saved_at: Date.now(),
    });
    storeSaved(arr);
    renderSaved();
    toast("Saved in this browser");
  }

  function renderSaved() {
    const arr = loadSaved();
    savedListEl.textContent = "";
    savedEmptyEl.hidden = arr.length > 0;
    clearSavedBtn.hidden = arr.length === 0;
    arr.forEach((item, idx) => {
      const row = el("div", "saved-row");
      row.appendChild(el("code", "saved-line", item.single_line));
      const ops = el("div", "saved-ops");
      ops.appendChild(copyBtn(item.single_line, "Copy"));
      if (item.address && item.address.multiline) {
        ops.appendChild(copyBtn(item.address.multiline, "Multiline"));
      }
      const del = el("button", "btn ghost small", "Remove");
      del.type = "button";
      del.addEventListener("click", () => {
        const cur = loadSaved();
        cur.splice(idx, 1);
        storeSaved(cur);
        renderSaved();
      });
      ops.appendChild(del);
      row.appendChild(ops);
      savedListEl.appendChild(row);
    });
  }

  clearSavedBtn.addEventListener("click", () => {
    if (!window.confirm("Clear all addresses saved in this browser?")) return;
    storeSaved([]);
    renderSaved();
    toast("Cleared");
  });

  // ---------- boot ----------

  async function init() {
    renderSaved();
    try {
      const data = await api("/api/v1/states");
      for (const s of data.states) {
        const o = el("option", null, s.name + " (" + s.code + ")");
        o.value = s.code;
        stateEl.appendChild(o);
      }
    } catch (e) {
      toast(e.message);
    }
  }

  $("#generate").addEventListener("click", generate);
  syncZipState();
  init();
})();
