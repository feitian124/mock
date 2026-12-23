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

  const TAB_PATHS = { address: "/", vin: "/vin", decoder: "/vin-decoder", zip: "/zip" };
  let vinLoaded = false;
  let zipInitDone = false;

  function tabFromPath(pathname) {
    if (pathname === "/vin") return "vin";
    if (pathname === "/vin-decoder") return "decoder";
    if (pathname === "/zip" || pathname.startsWith("/zip/") || pathname.startsWith("/areacode/")) return "zip";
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
    $("#view-zip").hidden = name !== "zip";

    if (pushURL && window.location.pathname !== TAB_PATHS[name]) {
      try { window.history.pushState({ tab: name }, "", TAB_PATHS[name]); } catch (_) { /* ignore */ }
    }
    if (name === "vin" && !vinLoaded) {
      loadVINMeta();
    }
    if (name === "zip" && !zipInitDone) {
      initZipTab();
    }
  }

  $$(".tab").forEach((btn) => {
    btn.addEventListener("click", () => switchTab(btn.dataset.tab, true));
  });
  window.addEventListener("popstate", () => {
    const p = window.location.pathname;
    switchTab(tabFromPath(p), false);
    if (p.startsWith("/zip/") || p.startsWith("/areacode/")) {
      loadZipFromPath(p);
    }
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
    const zipInfoBtn = el("button", "btn ghost small", "ZIP Info");
    zipInfoBtn.type = "button";
    zipInfoBtn.addEventListener("click", () => {
      switchTab("zip", false);
      lookupZipOrArea(a.postal_code, "", true);
    });
    actions.appendChild(zipInfoBtn);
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

  // ==================== TAB 4: ZIP / TIMEZONE / AREA CODE ====================

  const zipQueryEl = $("#zipQuery");
  const zipStateEl = $("#zipState");
  const zipResultEl = $("#zipResult");
  const usTzStripEl = $("#usTzStrip");

  const FEATURED_TZS = [
    { label: "Eastern", tz: "America/New_York", note: "NYC · DC" },
    { label: "Central", tz: "America/Chicago", note: "CHI · AUS" },
    { label: "Mountain", tz: "America/Denver", note: "DEN · SLC" },
    { label: "Arizona", tz: "America/Phoenix", note: "No DST" },
    { label: "Pacific", tz: "America/Los_Angeles", note: "LA · SF" },
    { label: "Alaska", tz: "America/Anchorage", note: "ANC" },
    { label: "Hawaii", tz: "Pacific/Honolulu", note: "No DST" },
  ];
  let clockTimer = null;

  function formatLiveClock(tz, date) {
    try {
      const parts = new Intl.DateTimeFormat("en-US", {
        timeZone: tz,
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: true,
        timeZoneName: "short",
      }).formatToParts(date);
      let timeStr = "";
      let abbr = "";
      for (const p of parts) {
        if (p.type === "timeZoneName") abbr = p.value;
        else timeStr += p.value;
      }
      const dateStr = new Intl.DateTimeFormat("en-CA", {
        timeZone: tz,
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
      }).format(date);
      return { clock: timeStr.trim(), abbr: abbr.trim(), date: dateStr };
    } catch (_) {
      return null;
    }
  }

  function renderTZStrip() {
    usTzStripEl.textContent = "";
    const now = new Date();
    for (const item of FEATURED_TZS) {
      const tile = el("div", "tz-tile");
      const top = el("div", "tz-tile-name");
      top.appendChild(el("span", null, item.label));
      const abbrEl = el("span", "tz-abbr", "");
      abbrEl.dataset.liveTzAbbr = item.tz;
      top.appendChild(abbrEl);
      tile.appendChild(top);

      const clk = el("div", "tz-tile-clock", "--:--:--");
      clk.dataset.liveTzClock = item.tz;
      tile.appendChild(clk);

      const meta = el("div", "tz-tile-meta");
      meta.appendChild(el("span", null, item.note));
      const dt = el("span", null, "");
      dt.dataset.liveTzDate = item.tz;
      meta.appendChild(dt);
      tile.appendChild(meta);

      usTzStripEl.appendChild(tile);
    }
    tickLiveClocks(now);
    if (!clockTimer) {
      clockTimer = setInterval(() => {
        if (!$("#view-zip").hidden) tickLiveClocks(new Date());
      }, 1000);
    }
  }

  function tickLiveClocks(now) {
    const cache = {};
    const getInfo = (tz) => {
      if (!cache[tz]) cache[tz] = formatLiveClock(tz, now);
      return cache[tz];
    };
    $$("[data-live-tz-clock]").forEach((node) => {
      const info = getInfo(node.dataset.liveTzClock);
      if (info) node.textContent = info.clock;
    });
    $$("[data-live-tz-abbr]").forEach((node) => {
      const info = getInfo(node.dataset.liveTzAbbr);
      if (info) node.textContent = info.abbr;
    });
    $$("[data-live-tz-date]").forEach((node) => {
      const info = getInfo(node.dataset.liveTzDate);
      if (info) node.textContent = info.date;
    });
    $$("[data-live-tz-full]").forEach((node) => {
      const info = getInfo(node.dataset.liveTzFull);
      if (info) node.textContent = info.clock + " · " + info.date + " (" + info.abbr + ")";
    });
  }

  function initZipTab() {
    zipInitDone = true;
    renderTZStrip();
    const p = window.location.pathname;
    if (p.startsWith("/zip/") || p.startsWith("/areacode/")) {
      loadZipFromPath(p);
    } else if (!zipResultEl.childNodes.length) {
      lookupZipOrArea("90210", "", false);
    }
  }

  function loadZipFromPath(pathname) {
    if (pathname.startsWith("/zip/")) {
      const z = decodeURIComponent(pathname.slice(5)).replace(/\/+$/, "");
      if (z) {
        zipQueryEl.value = z;
        zipStateEl.value = "";
        lookupZipOrArea(z, "", false);
      }
    } else if (pathname.startsWith("/areacode/")) {
      const ac = decodeURIComponent(pathname.slice(10)).replace(/\/+$/, "");
      if (ac) {
        zipQueryEl.value = ac;
        zipStateEl.value = "";
        lookupZipOrArea(ac, "", false);
      }
    }
  }

  async function lookupZipOrArea(q, state, pushURL) {
    const query = (q !== undefined ? q : zipQueryEl.value).trim();
    const st = (state !== undefined ? state : zipStateEl.value).trim();
    if (q !== undefined) zipQueryEl.value = query;
    if (state !== undefined) zipStateEl.value = st;
    if (!query && !st) {
      toast("Enter a ZIP code, 3-digit area code, or city");
      return;
    }

    const btn = $("#zipLookupBtn");
    btn.disabled = true;
    btn.textContent = "Looking up…";
    try {
      const qs = new URLSearchParams();
      if (query) qs.set("q", query);
      if (st) qs.set("state", st);
      qs.set("limit", "30");
      const data = await api("/api/v1/zip/lookup?" + qs.toString());
      if (data.mode === "zip" && data.zip) {
        renderZipDetailCard(data.zip);
        if (pushURL) {
          try { window.history.pushState({ tab: "zip" }, "", "/zip/" + encodeURIComponent(data.zip.zip)); } catch (_) {}
        }
      } else if (data.mode === "area_code" && data.area_code) {
        renderAreaCodeCard(data.area_code);
        if (pushURL) {
          try { window.history.pushState({ tab: "zip" }, "", "/areacode/" + encodeURIComponent(data.area_code.area_code)); } catch (_) {}
        }
      } else {
        renderZipSearchResults(data);
        if (pushURL && window.location.pathname !== "/zip") {
          try { window.history.pushState({ tab: "zip" }, "", "/zip"); } catch (_) {}
        }
      }
      tickLiveClocks(new Date());
    } catch (e) {
      toast(e.message);
    } finally {
      btn.disabled = false;
      btn.textContent = "Lookup";
    }
  }

  function renderZipDetailCard(z) {
    zipResultEl.textContent = "";
    const card = el("article", "card");

    const head = el("div", "card-full");
    const hero = el("div", "zip-hero");
    hero.appendChild(el("span", "zip-big", z.zip));
    hero.appendChild(el("span", "zip-place", (z.city || "") + (z.state ? ", " + z.state : "")));
    if (z.zip_type) hero.appendChild(el("span", "badge neutral", z.zip_type));
    head.appendChild(hero);

    const actions = el("div", "actions");
    const summary = [
      z.zip + " — " + z.city + ", " + z.state + (z.county ? " (" + z.county + ")" : ""),
      z.time ? "Timezone: " + z.time.timezone + " (" + z.time.abbreviation + ", " + z.time.utc_offset + ")" : "",
      z.area_codes && z.area_codes.length ? "Area Codes: " + z.area_codes.join(", ") : "",
    ].filter(Boolean).join(" | ");
    actions.appendChild(copyBtn(summary, "Copy summary"));
    actions.appendChild(copyBtn(JSON.stringify(z, null, 2), "Copy JSON"));
    if (z.address_count > 0) {
      const genBtn = el("button", "btn ghost small", "Generate addresses (" + z.address_count.toLocaleString() + ")");
      genBtn.type = "button";
      genBtn.addEventListener("click", () => {
        switchTab("address", true);
        zipEl.value = z.zip;
        syncZipState();
        generateAddress();
      });
      actions.appendChild(genBtn);
    }
    head.appendChild(actions);
    card.appendChild(head);

    const fields = el("div", "fields");
    fields.appendChild(fieldRow("ZIP Code", z.zip));
    fields.appendChild(fieldRow("City / State", (z.city || "") + ", " + (z.state_name || z.state) + " (" + z.state + ")"));
    if (z.acceptable_cities && z.acceptable_cities.length) {
      fields.appendChild(fieldRow("Also Known As", z.acceptable_cities.join(", ")));
    }
    if (z.county) fields.appendChild(fieldRow("County", z.county));

    if (z.time) {
      const clkRow = el("div", "row");
      clkRow.appendChild(el("span", "k", "Local Time"));
      const clkSpan = el("span", "v live-clock-val", z.time.local_clock + " · " + z.time.local_date + " (" + z.time.abbreviation + ")");
      clkSpan.dataset.liveTzFull = z.time.timezone;
      clkRow.appendChild(clkSpan);
      clkRow.appendChild(copyBtn(z.time.local_time, "Copy ISO"));
      fields.appendChild(clkRow);

      const dstLabel = z.time.observes_dst
        ? (z.time.is_dst ? "DST Active" : "Standard Time (Observes DST)")
        : "No DST Observed";
      fields.appendChild(fieldRow(
        "Timezone",
        z.time.timezone + " · " + z.time.utc_offset + " · " + dstLabel,
        z.time.timezone
      ));
    }

    if (z.area_codes && z.area_codes.length) {
      const acRow = el("div", "row");
      acRow.appendChild(el("span", "k", "Area Codes"));
      const pills = el("div", "pill-list");
      for (const code of z.area_codes) {
        const b = el("button", "pill-btn", "(" + code + ")");
        b.type = "button";
        b.title = "Reverse lookup area code " + code;
        b.addEventListener("click", () => lookupZipOrArea(code, "", true));
        pills.appendChild(b);
      }
      acRow.appendChild(pills);
      acRow.appendChild(copyBtn(z.area_codes.join(", ")));
      fields.appendChild(acRow);
    }

    if (z.latitude != null && z.longitude != null) {
      const coord = z.latitude.toFixed(4) + ", " + z.longitude.toFixed(4);
      const row = el("div", "row");
      row.appendChild(el("span", "k", "Coordinates"));
      const valWrap = el("span", "v");
      valWrap.appendChild(document.createTextNode(coord + " "));
      valWrap.appendChild(linkBtn("Maps", "https://www.google.com/maps/search/?api=1&query=" + encodeURIComponent(coord)));
      row.appendChild(valWrap);
      row.appendChild(copyBtn(coord));
      fields.appendChild(row);
    }

    card.appendChild(fields);

    if (z.addresses && z.addresses.length) {
      const sec = el("div", "zip-samples");
      sec.appendChild(el("h3", null, "Sample Real Street Addresses in " + z.zip + " (" + z.address_count.toLocaleString() + " total in DB)"));
      for (const a of z.addresses) {
        const r = el("div", "saved-item");
        r.appendChild(el("span", "saved-line", a.single_line));
        const ops = el("div", "saved-ops");
        ops.appendChild(copyBtn(a.single_line, "Copy"));
        r.appendChild(ops);
        sec.appendChild(r);
      }
      card.appendChild(sec);
    }

    zipResultEl.appendChild(card);
  }

  function renderAreaCodeCard(ac) {
    zipResultEl.textContent = "";
    const card = el("article", "card");

    const head = el("div", "card-full");
    const hero = el("div", "zip-hero");
    hero.appendChild(el("span", "zip-big", "(" + ac.area_code + ")"));
    hero.appendChild(el("span", "zip-place", (ac.primary_city ? ac.primary_city + ", " : "") + (ac.primary_state_name || ac.primary_state)));
    hero.appendChild(el("span", "badge neutral", ac.zip_count.toLocaleString() + " ZIP codes"));
    head.appendChild(hero);

    const actions = el("div", "actions");
    actions.appendChild(copyBtn(ac.area_code, "Copy Area Code"));
    actions.appendChild(copyBtn(JSON.stringify(ac, null, 2), "Copy JSON"));
    head.appendChild(actions);
    card.appendChild(head);

    const fields = el("div", "fields");
    fields.appendChild(fieldRow("Area Code", ac.area_code));
    fields.appendChild(fieldRow("States", (ac.states || []).join(", ") + (ac.primary_state_name ? " (Primary: " + ac.primary_state_name + ")" : ""), (ac.states || []).join(", ")));
    if (ac.top_cities && ac.top_cities.length) {
      fields.appendChild(fieldRow("Major Cities", ac.top_cities.join(" · "), ac.top_cities.join(", ")));
    }
    if (ac.time) {
      const clkRow = el("div", "row");
      clkRow.appendChild(el("span", "k", "Local Time"));
      const clkSpan = el("span", "v live-clock-val", ac.time.local_clock + " · " + ac.time.local_date + " (" + ac.time.abbreviation + ")");
      clkSpan.dataset.liveTzFull = ac.time.timezone;
      clkRow.appendChild(clkSpan);
      clkRow.appendChild(copyBtn(ac.time.local_time, "Copy ISO"));
      fields.appendChild(clkRow);

      const dstLabel = ac.time.observes_dst
        ? (ac.time.is_dst ? "DST Active" : "Standard Time (Observes DST)")
        : "No DST Observed";
      fields.appendChild(fieldRow(
        "Timezone",
        ac.time.timezone + " · " + ac.time.utc_offset + " · " + dstLabel,
        ac.time.timezone
      ));
    }
    card.appendChild(fields);

    if (ac.zips && ac.zips.length) {
      const sec = el("div", "zip-samples");
      sec.appendChild(el("h3", null, "ZIP Codes in Area Code " + ac.area_code + " (showing top " + ac.zips.length + " of " + ac.zip_count.toLocaleString() + " — click any ZIP)"));
      const pills = el("div", "pill-list");
      for (const z of ac.zips) {
        const b = el("button", "pill-btn zip-pill", z.zip + " · " + z.city);
        b.type = "button";
        b.addEventListener("click", () => lookupZipOrArea(z.zip, "", true));
        pills.appendChild(b);
      }
      sec.appendChild(pills);
      card.appendChild(sec);
    }

    zipResultEl.appendChild(card);
  }

  function renderZipSearchResults(data) {
    zipResultEl.textContent = "";
    const bar = el("div", "result-bar");
    bar.appendChild(el("span", "result-meta", "Found " + data.count + " matching ZIP code" + (data.count === 1 ? "" : "s") + " for \"" + (data.query || data.state) + "\""));
    zipResultEl.appendChild(bar);

    const card = el("article", "card");
    for (const z of data.results || []) {
      const row = el("div", "zip-search-row");
      const zBtn = el("button", "pill-btn zip-pill", z.zip);
      zBtn.type = "button";
      zBtn.addEventListener("click", () => lookupZipOrArea(z.zip, "", true));
      row.appendChild(zBtn);

      row.appendChild(el("span", null, z.city + ", " + z.state));
      row.appendChild(el("span", "muted hide-md", z.county || ""));
      row.appendChild(el("span", "muted hide-md", z.time ? z.time.abbreviation + " (" + z.time.utc_offset + ")" : (z.timezone || "")));

      const acWrap = el("div", "pill-list");
      for (const code of (z.area_codes || []).slice(0, 3)) {
        const ab = el("button", "pill-btn", code);
        ab.type = "button";
        ab.addEventListener("click", () => lookupZipOrArea(code, "", true));
        acWrap.appendChild(ab);
      }
      row.appendChild(acWrap);
      card.appendChild(row);
    }
    zipResultEl.appendChild(card);
  }

  $("#zipLookupBtn").addEventListener("click", () => lookupZipOrArea(undefined, undefined, true));
  zipQueryEl.addEventListener("keydown", (e) => {
    if (e.key === "Enter") lookupZipOrArea(undefined, undefined, true);
  });
  zipStateEl.addEventListener("change", () => {
    if (zipQueryEl.value.trim() || zipStateEl.value) lookupZipOrArea(undefined, undefined, true);
  });
  $$("[data-sample-zip]").forEach((btn) => {
    btn.addEventListener("click", () => {
      zipStateEl.value = "";
      lookupZipOrArea(btn.dataset.sampleZip, "", true);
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
        const o2 = el("option", null, s.name + " (" + s.code + ")");
        o2.value = s.code;
        zipStateEl.appendChild(o2);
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
