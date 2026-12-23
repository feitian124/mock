(() => {
  "use strict";

  const $ = (sel) => document.querySelector(sel);
  const $$ = (sel) => Array.from(document.querySelectorAll(sel));
  const toastEl = $("#toast");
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
    if (copyVal !== null) {
      row.appendChild(copyBtn(copyVal === undefined ? display : copyVal));
    } else {
      row.appendChild(el("span"));
    }
    return row;
  }

  function renderSegmentedVIN(v) {
    const wrap = el("div", "vin-code");
    if (!v || v.length !== 17) {
      wrap.appendChild(el("code", "single", v || ""));
      return wrap;
    }
    const segs = [
      [v.slice(0, 3), "seg-wmi", "WMI (Positions 1-3): World Manufacturer Identifier"],
      [v.slice(3, 8), "seg-vds", "VDS (Positions 4-8): Vehicle Descriptor Section"],
      [v.slice(8, 9), "seg-chk", "Check Digit (Position 9): ISO 3779 Mod-11"],
      [v.slice(9, 10), "seg-yr", "Model Year (Position 10)"],
      [v.slice(10, 11), "seg-pl", "Assembly Plant (Position 11)"],
      [v.slice(11, 17), "seg-ser", "Serial Number (Positions 12-17, synthetic)"],
    ];
    for (const [text, cls, title] of segs) {
      const s = el("span", "seg " + cls, text);
      s.title = title;
      wrap.appendChild(s);
    }
    return wrap;
  }

  // ==================== TABS & ROUTING ====================

  const TAB_PATHS = { address: "/", vin: "/vin", decoder: "/vin-decoder" };
  let vinLoaded = false;

  function tabFromPath(pathname) {
    if (pathname === "/vin") return "vin";
    if (pathname === "/vin-decoder") return "decoder";
    return "address";
  }

  function switchTab(name, pushURL) {
    $$(".tab").forEach((btn) => {
      const active = btn.dataset.tab === name;
      btn.classList.toggle("active", active);
      btn.setAttribute("aria-selected", active ? "true" : "false");
    });
    $("#view-address").hidden = name !== "address";
    $("#view-vin").hidden = name !== "vin";
    $("#view-decoder").hidden = name !== "decoder";

    if (pushURL && window.location.pathname !== TAB_PATHS[name]) {
      try { window.history.pushState({ tab: name }, "", TAB_PATHS[name]); } catch (_) { /* ignore */ }
    }
    if (name === "vin" && !vinLoaded) {
      loadVINMeta();
    }
  }

  $$(".tab").forEach((btn) => {
    btn.addEventListener("click", () => switchTab(btn.dataset.tab, true));
  });
  window.addEventListener("popstate", () => {
    switchTab(tabFromPath(window.location.pathname), false);
  });

  // ==================== TAB 1: US ADDRESS ====================

  const stateEl = $("#state");
  const cityEl = $("#city");
  const zipEl = $("#zip");
  const countEl = $("#count");
  const seedEl = $("#seed");
  const hintEl = $("#hint");
  const resultEl = $("#result");
  const savedListEl = $("#savedList");
  const savedEmptyEl = $("#savedEmpty");
  const clearSavedBtn = $("#clearSaved");
  const defaultHint = hintEl.textContent;
  const ADDR_STORAGE_KEY = "usaddr.saved.v1";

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

  async function generateAddress() {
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
      renderAddressResult(data);
    } catch (e) {
      toast(e.message);
    } finally {
      btn.disabled = false;
      btn.textContent = "Generate address";
    }
  }

  function renderAddressResult(data) {
    resultEl.textContent = "";
    const bar = el("div", "result-bar");
    bar.appendChild(el("span", "result-meta", "Pool: " + data.total_matching.toLocaleString() + " addresses"));
    const ops = el("div", "actions");
    const reuse = el("button", "btn ghost small", "Reproduce with this seed");
    reuse.type = "button";
    reuse.addEventListener("click", () => {
      seedEl.value = String(data.seed);
      generateAddress();
    });
    ops.appendChild(reuse);
    ops.appendChild(copyBtn(String(data.seed), "Copy seed"));
    bar.appendChild(ops);
    resultEl.appendChild(bar);

    for (const a of data.addresses) {
      resultEl.appendChild(createAddressCard(a, data.seed));
    }
  }

  function createAddressCard(a, seed) {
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

  function loadStore(key) {
    try {
      const arr = JSON.parse(localStorage.getItem(key) || "[]");
      return Array.isArray(arr) ? arr : [];
    } catch (_) {
      return [];
    }
  }

  function writeStore(key, arr) {
    try { localStorage.setItem(key, JSON.stringify(arr.slice(0, 200))); } catch (_) { /* ignore */ }
  }

  function saveAddress(a) {
    const arr = loadStore(ADDR_STORAGE_KEY);
    if (arr.some((x) => x.source_id === a.source_id && x.single_line === a.single_line)) {
      toast("Already saved");
      return;
    }
    arr.unshift({ id: a.id, source_id: a.source_id, single_line: a.single_line, multiline: a.multiline, address: a, saved_at: Date.now() });
    writeStore(ADDR_STORAGE_KEY, arr);
    renderSavedAddresses();
    toast("Saved in this browser");
  }

  function renderSavedAddresses() {
    const arr = loadStore(ADDR_STORAGE_KEY);
    savedListEl.textContent = "";
    savedEmptyEl.hidden = arr.length > 0;
    clearSavedBtn.hidden = arr.length === 0;
    arr.forEach((item, idx) => {
      const row = el("div", "saved-row");
      row.appendChild(el("code", "saved-line", item.single_line));
      const ops = el("div", "saved-ops");
      ops.appendChild(copyBtn(item.single_line, "Copy"));
      if (item.address && item.address.multiline) ops.appendChild(copyBtn(item.address.multiline, "Multiline"));
      const del = el("button", "btn ghost small", "Remove");
      del.type = "button";
      del.addEventListener("click", () => {
        const cur = loadStore(ADDR_STORAGE_KEY);
        cur.splice(idx, 1);
        writeStore(ADDR_STORAGE_KEY, cur);
        renderSavedAddresses();
      });
      ops.appendChild(del);
      row.appendChild(ops);
      savedListEl.appendChild(row);
    });
  }

  clearSavedBtn.addEventListener("click", () => {
    if (!window.confirm("Clear all addresses saved in this browser?")) return;
    writeStore(ADDR_STORAGE_KEY, []);
    renderSavedAddresses();
    toast("Cleared");
  });

  // ==================== TAB 2: US VIN GENERATOR ====================

  const vinMakeEl = $("#vinMake");
  const vinModelEl = $("#vinModel");
  const vinYearEl = $("#vinYear");
  const vinTypeEl = $("#vinType");
  const vinCountEl = $("#vinCount");
  const vinSeedEl = $("#vinSeed");
  const vinResultEl = $("#vinResult");
  const savedVinListEl = $("#savedVinList");
  const savedVinEmptyEl = $("#savedVinEmpty");
  const clearSavedVinBtn = $("#clearSavedVin");
  const VIN_STORAGE_KEY = "usvin.saved.v1";

  vinSeedEl.addEventListener("input", () => {
    vinSeedEl.value = vinSeedEl.value.replace(/[^\d-]/g, "");
  });

  async function loadVINMeta() {
    vinLoaded = true;
    try {
      const data = await api("/api/v1/vin/makes");
      const mFrag = document.createDocumentFragment();
      for (const m of data.makes) {
        const o = el("option", null, m.name + " (" + m.count.toLocaleString() + ")");
        o.value = m.code;
        mFrag.appendChild(o);
      }
      vinMakeEl.appendChild(mFrag);

      const yFrag = document.createDocumentFragment();
      for (let y = data.max_year; y >= data.min_year; y--) {
        const o = el("option", null, String(y));
        o.value = String(y);
        yFrag.appendChild(o);
      }
      vinYearEl.appendChild(yFrag);

      const tFrag = document.createDocumentFragment();
      for (const vt of data.vehicle_types || []) {
        const o = el("option", null, vt);
        o.value = vt;
        tFrag.appendChild(o);
      }
      vinTypeEl.appendChild(tFrag);
    } catch (e) {
      vinLoaded = false;
      toast(e.message);
    }
  }

  vinMakeEl.addEventListener("change", async () => {
    const mk = vinMakeEl.value;
    vinModelEl.textContent = "";
    const all = el("option", null, "All models");
    all.value = "";
    vinModelEl.appendChild(all);
    if (!mk) {
      vinModelEl.disabled = true;
      return;
    }
    vinModelEl.disabled = true;
    try {
      const data = await api("/api/v1/vin/makes/" + encodeURIComponent(mk) + "/models");
      const frag = document.createDocumentFragment();
      for (const m of data.models) {
        const span = m.min_year === m.max_year ? String(m.min_year) : m.min_year + "–" + m.max_year;
        const o = el("option", null, m.name + " (" + span + ")");
        o.value = m.code;
        frag.appendChild(o);
      }
      vinModelEl.appendChild(frag);
      vinModelEl.disabled = false;
    } catch (e) {
      toast(e.message);
    }
  });

  async function generateVIN() {
    const params = new URLSearchParams();
    if (vinMakeEl.value) params.set("make", vinMakeEl.value);
    if (vinMakeEl.value && vinModelEl.value) params.set("model", vinModelEl.value);
    if (vinYearEl.value) params.set("year", vinYearEl.value);
    if (vinTypeEl.value) params.set("vehicle_type", vinTypeEl.value);
    params.set("count", vinCountEl.value);
    const seed = vinSeedEl.value.trim();
    if (/^-?\d+$/.test(seed)) {
      params.set("seed", seed);
    } else if (seed) {
      toast("Seed must be an integer");
      return;
    }

    const btn = $("#generateVin");
    btn.disabled = true;
    btn.textContent = "Generating…";
    try {
      const data = await api("/api/v1/vin/random?" + params.toString());
      renderVINResult(data);
    } catch (e) {
      toast(e.message);
    } finally {
      btn.disabled = false;
      btn.textContent = "Generate VIN";
    }
  }

  function renderVINResult(data) {
    vinResultEl.textContent = "";
    const bar = el("div", "result-bar");
    bar.appendChild(el("span", "result-meta", "Template pool: " + data.total_matching.toLocaleString() + " NHTSA templates"));
    const ops = el("div", "actions");
    const reuse = el("button", "btn ghost small", "Reproduce with this seed");
    reuse.type = "button";
    reuse.addEventListener("click", () => {
      vinSeedEl.value = String(data.seed);
      generateVIN();
    });
    ops.appendChild(reuse);
    ops.appendChild(copyBtn(String(data.seed), "Copy seed"));
    bar.appendChild(ops);
    vinResultEl.appendChild(bar);

    for (const v of data.vehicles) {
      vinResultEl.appendChild(createVINCard(v, data.seed));
    }
  }

  function createVINCard(v, seed) {
    const card = el("article", "card");
    const head = el("div", "card-full");
    head.appendChild(renderSegmentedVIN(v.vin));

    const actions = el("div", "actions");
    actions.appendChild(copyBtn(v.vin, "Copy VIN"));
    actions.appendChild(copyBtn(JSON.stringify(v, null, 2), "Copy JSON"));
    const decBtn = el("button", "btn ghost small", "Decode");
    decBtn.type = "button";
    decBtn.addEventListener("click", () => {
      decodeInputEl.value = v.vin;
      switchTab("decoder", true);
      runDecode();
    });
    actions.appendChild(decBtn);
    const saveBtn = el("button", "btn ghost small", "Save");
    saveBtn.type = "button";
    saveBtn.addEventListener("click", () => saveVIN(v));
    actions.appendChild(saveBtn);
    head.appendChild(actions);
    card.appendChild(head);

    const fields = el("div", "fields");
    fields.appendChild(fieldRow("Vehicle", v.model_year + " " + v.make + " " + v.model));
    if (v.vehicle_type) fields.appendChild(fieldRow("Vehicle Type", v.vehicle_type));
    if (v.manufacturer) fields.appendChild(fieldRow("Manufacturer", v.manufacturer));
    if (v.country) fields.appendChild(fieldRow("Country", v.country));
    const spec = [v.fuel_type, v.drive_train].filter(Boolean).join(" · ");
    if (spec) fields.appendChild(fieldRow("Fuel / Drive", spec));
    fields.appendChild(fieldRow(
      "Segments",
      "WMI " + v.wmi + " · VDS " + v.vds + " · Check " + v.check_digit + " · Year " + v.year_code + " · Plant " + v.plant_code + " · Serial " + v.serial,
      v.vin
    ));
    card.appendChild(fields);

    const foot = el("div", "card-foot");
    foot.appendChild(el("span", "muted small", "template " + v.template_id + " · seed " + seed + " · ISO 3779 check digit valid"));
    card.appendChild(foot);
    return card;
  }

  function saveVIN(v) {
    const arr = loadStore(VIN_STORAGE_KEY);
    if (arr.some((x) => x.vin === v.vin)) {
      toast("Already saved");
      return;
    }
    arr.unshift({
      vin: v.vin,
      label: v.model_year + " " + v.make + " " + v.model,
      vehicle: v,
      saved_at: Date.now(),
    });
    writeStore(VIN_STORAGE_KEY, arr);
    renderSavedVINs();
    toast("Saved in this browser");
  }

  function renderSavedVINs() {
    const arr = loadStore(VIN_STORAGE_KEY);
    savedVinListEl.textContent = "";
    savedVinEmptyEl.hidden = arr.length > 0;
    clearSavedVinBtn.hidden = arr.length === 0;
    arr.forEach((item, idx) => {
      const row = el("div", "saved-row");
      const left = el("div");
      left.appendChild(el("code", "saved-line", item.vin));
      left.appendChild(el("span", "muted small", "  " + item.label));
      row.appendChild(left);
      const ops = el("div", "saved-ops");
      ops.appendChild(copyBtn(item.vin, "Copy"));
      const dec = el("button", "btn ghost small", "Decode");
      dec.type = "button";
      dec.addEventListener("click", () => {
        decodeInputEl.value = item.vin;
        switchTab("decoder", true);
        runDecode();
      });
      ops.appendChild(dec);
      const del = el("button", "btn ghost small", "Remove");
      del.type = "button";
      del.addEventListener("click", () => {
        const cur = loadStore(VIN_STORAGE_KEY);
        cur.splice(idx, 1);
        writeStore(VIN_STORAGE_KEY, cur);
        renderSavedVINs();
      });
      ops.appendChild(del);
      row.appendChild(ops);
      savedVinListEl.appendChild(row);
    });
  }

  clearSavedVinBtn.addEventListener("click", () => {
    if (!window.confirm("Clear all VINs saved in this browser?")) return;
    writeStore(VIN_STORAGE_KEY, []);
    renderSavedVINs();
    toast("Cleared");
  });

  // ==================== TAB 3: VIN DECODER ====================

  const decodeInputEl = $("#decodeInput");
  const decodeResultEl = $("#decodeResult");

  const MATCH_LABELS = {
    exact_vds_plant: "Exact NHTSA Template (VDS + Year + Plant)",
    exact_vds_year: "NHTSA Template Match (VDS + Year)",
    vds_only: "NHTSA VDS Pattern Match",
    wmi_only: "Official vPIC WMI Match",
    algorithm_only: "ISO 3779 Algorithm Only",
  };

  async function runDecode() {
    const raw = decodeInputEl.value.trim();
    if (!raw) {
      toast("Enter a VIN to decode");
      return;
    }
    const btn = $("#decodeBtn");
    btn.disabled = true;
    btn.textContent = "Decoding…";
    try {
      const data = await api("/api/v1/vin/decode/" + encodeURIComponent(raw));
      renderDecodeResult(data);
    } catch (e) {
      toast(e.message);
    } finally {
      btn.disabled = false;
      btn.textContent = "Decode & Validate";
    }
  }

  function renderDecodeResult(data) {
    decodeResultEl.textContent = "";
    const val = data.validation;
    const veh = data.vehicle;

    const card = el("article", "card");
    const head = el("div", "card-full");
    head.appendChild(renderSegmentedVIN(val.normalized));

    const actions = el("div", "actions");
    actions.appendChild(el("span", "badge " + (val.valid ? "ok" : "err"), val.valid ? "Valid ISO 3779 VIN" : "Invalid VIN"));
    actions.appendChild(el("span", "badge neutral", MATCH_LABELS[data.match_level] || data.match_level));
    if (val.fixed_vin) {
      actions.appendChild(copyBtn(val.fixed_vin, "Copy Fixed VIN (" + val.expected_check_digit + ")"));
    } else if (val.normalized) {
      actions.appendChild(copyBtn(val.normalized, "Copy VIN"));
    }
    head.appendChild(actions);
    card.appendChild(head);

    const fields = el("div", "fields");
    // Validation diagnostics
    const issues = [];
    if (!val.length_ok) issues.push("Length is " + val.normalized.length + " (expected 17 characters).");
    if (!val.charset_ok && val.invalid_chars) {
      for (const ch of val.invalid_chars) {
        issues.push("Position " + ch.position + " ('" + ch.char + "'): " + ch.reason);
      }
    }
    if (val.length_ok && val.charset_ok && !val.check_digit_ok) {
      issues.push("Check digit mismatch at position 9: got '" + val.actual_check_digit + "', expected '" + val.expected_check_digit + "'. Suggested valid VIN: " + val.fixed_vin);
    }
    if (val.normalized.length >= 10 && !val.year_code_valid) {
      issues.push("Position 10 ('" + val.year_code + "') is not a valid ISO 3779 model year code.");
    }

    if (issues.length > 0) {
      const box = el("div", "row");
      box.appendChild(el("span", "k", "Diagnostics"));
      const ul = el("ul", "diag-list");
      for (const msg of issues) ul.appendChild(el("li", null, msg));
      box.appendChild(ul);
      box.appendChild(val.fixed_vin ? copyBtn(val.fixed_vin, "Copy Fixed") : el("span"));
      fields.appendChild(box);
    }

    if (veh) {
      const title = [veh.model_year || "", veh.make || "", veh.model || ""].filter(Boolean).join(" ");
      if (title) fields.appendChild(fieldRow("Vehicle", title));
      if (veh.vehicle_type) fields.appendChild(fieldRow("Vehicle Type", veh.vehicle_type));
      if (veh.manufacturer) fields.appendChild(fieldRow("Manufacturer", veh.manufacturer));
      if (veh.country) fields.appendChild(fieldRow("Country", veh.country));
      const spec = [veh.fuel_type, veh.drive_train].filter(Boolean).join(" · ");
      if (spec) fields.appendChild(fieldRow("Fuel / Drive", spec));
    }

    if (val.wmi) fields.appendChild(fieldRow("WMI", val.wmi + (val.region ? " (" + val.region + ")" : ""), val.wmi));
    if (val.vds) fields.appendChild(fieldRow("VDS", val.vds));
    if (val.expected_check_digit) {
      fields.appendChild(fieldRow(
        "Check Digit",
        val.check_digit_ok
          ? val.actual_check_digit + " (valid)"
          : "Actual " + val.actual_check_digit + " · Expected " + val.expected_check_digit,
        val.expected_check_digit
      ));
    }
    if (val.model_year) {
      const alt = (val.model_year_candidates || []).join(" / ");
      fields.appendChild(fieldRow("Model Year", val.model_year + " (code " + val.year_code + "; cycle " + alt + ")", String(val.model_year)));
    }
    if (val.plant_code) fields.appendChild(fieldRow("Plant Code", val.plant_code));
    if (val.serial) fields.appendChild(fieldRow("Serial", val.serial));

    card.appendChild(fields);
    decodeResultEl.appendChild(card);
  }

  $("#decodeBtn").addEventListener("click", runDecode);
  decodeInputEl.addEventListener("keydown", (e) => {
    if (e.key === "Enter") runDecode();
  });
  $$("[data-sample-vin]").forEach((btn) => {
    btn.addEventListener("click", () => {
      decodeInputEl.value = btn.dataset.sampleVin;
      runDecode();
    });
  });

  // ==================== BOOT ====================

  async function init() {
    renderSavedAddresses();
    renderSavedVINs();
    const initialTab = tabFromPath(window.location.pathname);
    switchTab(initialTab, false);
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

  $("#generate").addEventListener("click", generateAddress);
  $("#generateVin").addEventListener("click", generateVIN);
  syncZipState();
  init();
})();
