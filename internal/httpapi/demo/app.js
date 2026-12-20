const byId = id => document.getElementById(id);
const editor = byId("editor");
const brandForm = byId("brand-form");
const brandSelect = brandForm.elements.brandId;
const brandName = brandForm.elements.name;
const brandSave = byId("brand-save");
const brandDelete = byId("brand-delete");
const brandActionStatus = byId("brand-action-feedback");
const lookup = byId("lookup");
const filters = byId("filters");
const rows = byId("devices");
const events = byId("events");
const activity = byId("activity");
const stateNames = { available: "Available", "in-use": "In use", inactive: "Inactive" };
const fields = ["name", "brand", "state"];
let selected = null;
let busy = false;
let stream = null;
let streamDeviceId = null;
const pageLimit = byId("page-limit");
const previousPage = byId("previous-page");
const nextPage = byId("next-page");
let activeFilters = new URLSearchParams();
let pageCursors = ["start"];
let nextCursor;
let listVersion = 0;
let brandVersion = 0;
let brandCatalog = new Map();
let editorRefreshPending = false;
let editorRefreshVersion = 0;
let refreshTimer;

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  if (className) element.className = className;
  return element;
}

function stateBadge(state, element = node("span", undefined, "state")) {
  element.dataset.state = state;
  element.textContent = stateNames[state] ?? state;
  return element;
}

function signal(id, message, tone) {
  const element = byId(id);
  element.dataset.tone = tone;
  element.querySelector("strong").textContent = message;
}

function feedback(message = "", tone = "ok") {
  const element = byId("feedback");
  element.hidden = !message;
  element.dataset.tone = tone;
  element.textContent = message;
}

function clearFeed(feed, message) {
  feed.replaceChildren();
  if (message) feed.append(node("p", message, "empty"));
}

function prependEntry(feed, entry, limit) {
  feed.querySelector(".empty")?.remove();
  feed.prepend(entry);
  while (feed.childElementCount > limit) feed.lastElementChild.remove();
}

function logRequest(method, path, body, response, payload) {
  const details = node("details");
  const summary = node("summary");
  const status = node("span", response ? String(response.status) : "Network error", "status-code");
  status.dataset.tone = response?.ok ? "ok" : "bad";
  summary.append(status, " ", node("code", `${method} ${path}`));
  details.append(summary);
  const requestId = response?.headers.get("X-Request-ID");
  const location = response?.headers.get("Location");
  if (requestId || location) {
    const headers = [requestId && `X-Request-ID: ${requestId}`, location && `Location: ${location}`].filter(Boolean);
    details.append(node("pre", headers.join("\n")));
  }
  if (body !== undefined) details.append(node("h3", "Request body"), node("pre", JSON.stringify(body, null, 2)));
  const content = payload === null ? "No response body" : JSON.stringify(payload, null, 2);
  details.append(node("h3", "Response body"), node("pre", content));
  prependEntry(activity, details, 30);
}

async function request(method, path, body, onResponse) {
  let response;
  let payload = null;
  try {
    response = await fetch(path, {
      method,
      cache: "no-store",
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body)
    });
    onResponse?.(response);
    const text = await response.text();
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = text;
      }
    }
  } catch {
    const error = "Could not reach the API.";
    logRequest(method, path, body, undefined, { error });
    throw new Error(error);
  }
  logRequest(method, path, body, response, payload);
  if (!response.ok) {
    const message = payload?.error?.message || response.statusText || "Request failed";
    const error = new Error(`${response.status} · ${message}`);
    error.code = payload?.error?.code;
    error.status = response.status;
    throw error;
  }
  return payload;
}

async function loadBrands() {
  const version = ++brandVersion;
  const status = byId("brand-feedback");
  let brands;
  try {
    brands = await request("GET", "/brands");
  } catch (error) {
    if (version !== brandVersion) return;
    status.textContent = `Could not load brands. ${error.message}`;
    status.hidden = false;
    const select = editor.elements.brand;
    if (select.options.length === 1) select.options[0].textContent = "Brands unavailable";
    return;
  }
  if (version !== brandVersion) return;
  status.hidden = true;
  const previousCatalog = brandCatalog;
  brandCatalog = new Map(brands.map(({ id, name }) => [name, id]));
  const namesById = new Map(brands.map(({ id, name }) => [id, name]));
  const currentName = name => brandCatalog.has(name) ? name : namesById.get(previousCatalog.get(name));
  const filterSelect = filters.elements.brand;
  const editorSelect = editor.elements.brand;
  const selectedBrandId = brandSelect.value;
  const previousBrandName = brandSelect.selectedOptions[0]?.textContent;
  brandSelect.replaceChildren(node("option", "New brand"), ...brands.map(({ id, name }) => {
    const option = node("option", name);
    option.value = id;
    return option;
  }));
  brandSelect.options[0].value = "";
  brandSelect.value = namesById.has(Number(selectedBrandId)) ? selectedBrandId : "";
  if (selectedBrandId && (!brandSelect.value || brandName.value === previousBrandName)) {
    brandName.value = namesById.get(Number(brandSelect.value)) ?? "";
  }
  updateBrandButtons();

  const pendingBrands = new Set(Array.from(filterSelect.selectedOptions, option => currentName(option.value)));
  const editorBrand = editorSelect.value;
  const brandOption = ({ name }) => {
    const option = node("option", name);
    option.value = name;
    return option;
  };
  filterSelect.replaceChildren(...brands.map(brand => {
    const option = brandOption(brand);
    option.selected = pendingBrands.has(brand.name);
    return option;
  }));
  const placeholder = node("option", brands.length ? "Select a brand" : "No brands available");
  placeholder.value = "";
  editorSelect.replaceChildren(placeholder, ...brands.map(brandOption));
  selectEditorBrand(editorBrand);

  const filteredBrands = activeFilters.getAll("brand");
  const currentBrands = filteredBrands.map(currentName);
  if (currentBrands.some((name, index) => name !== filteredBrands[index])) {
    activeFilters.delete("brand");
    for (const name of new Set(currentBrands.filter(Boolean))) {
      activeFilters.append("brand", name);
    }
    pageCursors = ["start"];
  }
}

function selectEditorBrand(name) {
  const select = editor.elements.brand;
  select.querySelector("[data-unavailable]")?.remove();
  if (name && !brandCatalog.has(name)) {
    const option = node("option", `${name} (unavailable)`);
    option.value = name;
    option.dataset.unavailable = "";
    select.append(option);
  }
  select.value = name;
}

async function refreshInventory(refreshEditor = false) {
  await loadBrands();
  await Promise.all([loadList(), refreshEditor ? refreshSelectedDevice() : undefined]);
}

async function refreshSelectedDevice() {
  if (!selected) return;
  if (busy) {
    editorRefreshPending = true;
    return;
  }

  const previous = selected;
  const version = ++editorRefreshVersion;
  let latest;
  try {
    latest = await request("GET", devicePath(previous.id));
  } catch (error) {
    if (selected === previous && version === editorRefreshVersion) feedback(`Could not refresh the open device. ${error.message}`, "bad");
    return;
  }
  if (selected !== previous || version !== editorRefreshVersion) return;
  if (busy) {
    editorRefreshPending = true;
    return;
  }

  const draft = fields
    .map(field => [field, editor.elements[field].value])
    .filter(([field, value]) => value !== previous[field]);
  showEditor(latest);
  for (const [field, value] of draft) {
    if (field === "brand") selectEditorBrand(value);
    else editor.elements[field].value = value;
  }
  if (draft.length) feedback("Device data refreshed. Your unsaved edits were kept.");
}

function highlightSelection() {
  for (const row of rows.children) row.classList.toggle("selected", row.dataset.id === selected?.id);
}

function renderRows(devices) {
  const fragment = document.createDocumentFragment();
  for (const device of devices) {
    const row = node("tr");
    row.dataset.id = device.id;
    const name = node("button", device.name, "device-link");
    name.type = "button";
    name.addEventListener("click", () => loadDevice(device.id));
    const identity = node("td");
    const shortID = node("code", device.id.slice(0, 8), "device-id");
    shortID.title = device.id;
    identity.append(name, shortID);
    const state = node("td");
    state.append(stateBadge(device.state));
    const created = node("time", device.createdAt.slice(0, 10));
    created.dateTime = device.createdAt;
    created.title = device.createdAt;
    const timestamp = node("td");
    timestamp.append(created);
    row.append(identity, node("td", device.brand), state, timestamp);
    fragment.append(row);
  }
  rows.replaceChildren(fragment);
  highlightSelection();
}

async function loadList() {
  const version = ++listVersion;
  const query = new URLSearchParams(activeFilters);
  const limit = Number(pageLimit.value);
  query.set("limit", String(limit));
  query.set("cursor", pageCursors.at(-1));
  const message = byId("inventory-message");
  previousPage.disabled = true;
  nextPage.disabled = true;
  try {
    const page = await request("GET", "/devices" + (query.size ? "?" + query : ""));
    if (version !== listVersion) return;
    if (pageCursors.length > 1 && page.items.length === 0) {
      pageCursors.pop();
      return loadList();
    }
    nextCursor = page.nextCursor;
    renderRows(page.items);
    message.textContent = activeFilters.size ? "No devices match these filters." : "No devices yet. Create your first device.";
    message.hidden = page.items.length > 0;
    byId("page-range").textContent = page.items.length
      ? `Page ${pageCursors.length} · ${page.items.length} shown`
      : "0 results";
    previousPage.disabled = pageCursors.length === 1;
    nextPage.disabled = !nextCursor;
  } catch (error) {
    if (version !== listVersion) return;
    rows.replaceChildren();
    previousPage.disabled = pageCursors.length === 1;
    byId("page-range").textContent = "";
    message.textContent = error.message;
    message.hidden = false;
  }
}

function showEditor(device = null, create = false) {
  selected = device;
  const editing = Boolean(device) || create;
  editor.hidden = !editing;
  byId("detail-empty").hidden = editing;
  byId("detail-heading").textContent = create ? "New device" : "Device details";
  byId("metadata").hidden = !device;
  byId("save").textContent = create ? "Create device" : "Save (PATCH)";
  for (const id of ["put", "delete"]) byId(id).hidden = !device;
  editor.reset();
  // POST /devices creates a missing brand; PUT and PATCH require an existing one.
  byId("new-brand-label").hidden = !create;
  editor.elements.brand.required = !create;
  selectEditorBrand(device?.brand ?? "");
  if (device) {
    editor.elements.name.value = device.name;
    editor.elements.state.value = device.state;
    stateBadge(device.state, byId("selected-state"));
    byId("selected-id").textContent = device.id;
    byId("selected-created").textContent = device.createdAt;
    byId("rule").hidden = device.state !== "in-use";
    lookup.elements.id.value = device.id;
  }
  highlightSelection();
}

function setBusy(value) {
  busy = value;
  const controls = [byId("new-device"), byId("load-test-data"), ...editor.elements, ...lookup.elements];
  for (const control of controls) control.disabled = value;
}

async function deviceAction(action) {
  if (busy) return;
  feedback();
  setBusy(true);
  try {
    await action();
  } catch (error) {
    feedback(error.message, "bad");
  } finally {
    setBusy(false);
    if (editorRefreshPending) {
      editorRefreshPending = false;
      await refreshSelectedDevice();
    }
  }
}

function devicePath(id) {
  return "/devices/" + encodeURIComponent(id);
}

function loadDevice(id) {
  return deviceAction(async () => {
    const [device] = await Promise.all([request("GET", devicePath(id)), loadBrands()]);
    showEditor(device);
  });
}

async function checkHealth() {
  const button = byId("check-health");
  button.disabled = true;
  async function check(path, id, healthy) {
    signal(id, "Checking", "idle");
    try {
      await request("GET", path);
      signal(id, healthy, "ok");
    } catch (error) {
      signal(id, "Unavailable", "bad");
      byId(id).title = error.message;
      return;
    }
    byId(id).removeAttribute("title");
  }
  await Promise.all([check("/health/live", "live-status", "Up"), check("/health/ready", "ready-status", "Ready")]);
  button.disabled = false;
}

function addEvent(change) {
  const entry = node("li");
  const line = node("div", undefined, "event-line");
  const now = new Date();
  const timestamp = node("time", now.toLocaleTimeString());
  timestamp.dateTime = now.toISOString();
  const arrow = node("span", "→");
  line.append(stateBadge(change.previousState), arrow, stateBadge(change.newState), timestamp);
  const device = node("button", change.deviceId, "device-link");
  device.type = "button";
  device.addEventListener("click", () => loadDevice(change.deviceId));
  entry.append(line, node("span", "Device ", "event-device"), device);
  byId("events-empty").hidden = true;
  prependEntry(events, entry, 40);
}

function connect(deviceId = null, refreshOnOpen = true) {
  stream?.close();
  clearTimeout(refreshTimer);
  if (streamDeviceId !== deviceId) {
    events.replaceChildren();
    byId("events-empty").hidden = false;
  }
  streamDeviceId = deviceId;
  byId("stream-scope").textContent = deviceId ?? "All devices";
  byId("stream-all").hidden = deviceId === null;

  const source = new EventSource("/devices/events");
  stream = source;
  signal("stream-status", "Connecting", "idle");
  byId("stream-toggle").textContent = "Disconnect";
  source.addEventListener("open", () => {
    if (stream !== source) return;
    signal("stream-status", "Live", "ok");
    if (refreshOnOpen) refreshInventory(true);
    refreshOnOpen = true;
  });
  source.addEventListener("error", () => {
    if (stream !== source) return;
    if (source.readyState === EventSource.CLOSED) {
      stream = null;
      signal("stream-status", "Unavailable", "bad");
      byId("stream-toggle").textContent = "Connect";
    } else {
      signal("stream-status", "Reconnecting", "bad");
    }
  });
  source.addEventListener("device.state.changed", event => {
    if (stream !== source) return;
    const change = JSON.parse(event.data);
    if (deviceId === null || change.deviceId === deviceId) addEvent(change);
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => refreshInventory(true), 150);
  });
  source.addEventListener("brands.changed", () => {
    if (stream !== source) return;
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => refreshInventory(true), 150);
  });
}

filters.addEventListener("submit", event => {
  event.preventDefault();
  const query = new URLSearchParams();
  for (const [key, value] of new FormData(filters)) {
    const filter = key === "q" ? value.trim() : value;
    if (filter) query.append(key, filter);
  }
  activeFilters = query;
  pageCursors = ["start"];
  loadList();
});
filters.addEventListener("reset", () => {
  activeFilters = new URLSearchParams();
  pageCursors = ["start"];
  loadList();
});
pageLimit.addEventListener("change", () => {
  pageCursors = ["start"];
  loadList();
});
previousPage.addEventListener("click", () => {
  if (pageCursors.length === 1) return;
  pageCursors.pop();
  loadList();
});
nextPage.addEventListener("click", () => {
  if (!nextCursor) return;
  pageCursors.push(nextCursor);
  loadList();
});
lookup.addEventListener("submit", event => {
  event.preventDefault();
  loadDevice(lookup.elements.id.value.trim());
});
editor.addEventListener("submit", event => {
  event.preventDefault();
  if (busy || editor.hidden) return;
  const method = selected ? (event.submitter?.value || "PATCH") : "POST";
  const body = Object.fromEntries(fields.map(field => [field, editor.elements[field].value]));
  const newBrand = editor.elements.newBrand.value.trim();
  if (!selected && newBrand) body.brand = newBrand;
  if (!selected && !body.brand) {
    feedback("Choose a brand or enter a new brand name.", "bad");
    return;
  }
  if (method === "PATCH") {
    for (const field of fields) {
      if (body[field] === selected[field]) delete body[field];
    }
    if (!Object.keys(body).length) {
      feedback("Change a field before saving with PATCH.", "bad");
      return;
    }
  }
  if ("brand" in body && !(newBrand && !selected) && editor.elements.brand.selectedOptions[0]?.hasAttribute("data-unavailable")) {
    feedback("Choose an available brand before saving.", "bad");
    return;
  }
  const path = selected ? devicePath(selected.id) : "/devices";
  deviceAction(async () => {
    const device = await request(method, path, body);
    showEditor(device);
    feedback(method === "POST" ? "Device created." : "Device updated.");
    refreshInventory(true);
  });
});
byId("delete").addEventListener("click", () => {
  if (busy || !selected || !window.confirm(`Delete “${selected.name}”?`)) return;
  deviceAction(async () => {
    await request("DELETE", devicePath(selected.id));
    lookup.reset();
    showEditor();
    feedback("Device deleted.");
    loadList();
  });
});
byId("new-device").addEventListener("click", async () => {
  await deviceAction(async () => {
    await loadBrands();
    showEditor(null, true);
    if (editor.elements.brand.options.length === 1) {
      feedback("No brands yet. Enter a new brand name to create one with the device.");
    }
  });
  editor.elements.name.focus();
});
function updateBrandButtons() {
  brandSave.textContent = brandSelect.value ? "Save brand" : "Create brand";
  brandDelete.hidden = !brandSelect.value;
}

async function brandAction(action) {
  if (brandSave.disabled) return;
  const controls = Array.from(brandForm.elements);
  brandActionStatus.hidden = true;
  for (const control of controls) control.disabled = true;
  try {
    brandActionStatus.textContent = await action();
    brandActionStatus.dataset.tone = "ok";
  } catch (error) {
    brandActionStatus.textContent = error.message;
    brandActionStatus.dataset.tone = "bad";
  } finally {
    brandActionStatus.hidden = false;
    for (const control of controls) control.disabled = false;
  }
}

brandSelect.addEventListener("change", () => {
  brandName.value = brandSelect.value ? brandSelect.selectedOptions[0].textContent : "";
  brandActionStatus.hidden = true;
  updateBrandButtons();
});
brandForm.addEventListener("submit", event => {
  event.preventDefault();
  brandAction(async () => {
    const id = brandSelect.value;
    const body = { name: brandName.value };
    if (id) {
      const brand = await request("PATCH", `/brands/${id}`, body);
      if (brand === null) return "Brand name is unchanged.";
      brandName.value = brand.name;
      await refreshInventory(true);
      return `Brand “${brand.name}” updated.`;
    }
    const brand = await request("POST", "/brands", body);
    brandForm.reset();
    await loadBrands();
    return `Brand “${brand.name}” created.`;
  });
});
brandDelete.addEventListener("click", () => {
  const id = brandSelect.value;
  if (!id) return;
  const name = brandSelect.selectedOptions[0].textContent;
  if (!window.confirm(`Delete brand “${name}”?`)) return;
  brandAction(async () => {
    await request("DELETE", `/brands/${id}`);
    await refreshInventory(true);
    return `Brand “${name}” deleted.`;
  });
});
byId("load-test-data").addEventListener("click", () => deviceAction(async () => {
  const brands = ["Acme", "Contoso", "Fabrikam", "Northwind"];
  const names = ["Router", "Switch", "Gateway", "Access Point", "Modem"];
  const states = Object.keys(stateNames);
  let created = 0;
  feedback("Loading test data…");
  try {
    // POST /devices creates each missing brand, so no separate brand requests are needed.
    for (const brand of brands) {
      for (const [index, name] of names.entries()) {
        await request("POST", "/devices", {
          name: `${brand} ${name}`,
          brand,
          state: states[index % states.length]
        });
        created++;
      }
    }
    feedback(`Created ${created} devices across ${brands.length} brands.`);
  } catch (error) {
    throw new Error(`Created ${created} of 20 devices. ${error.message}`);
  } finally {
    pageCursors = ["start"];
    await refreshInventory();
  }
}));
async function observeConcurrencyRequest(results, label, method, path, body) {
  const start = performance.now();
  let status;
  let value;
  let error;
  try {
    value = await request(method, path, body, response => { status = response.status; });
  } catch (reason) {
    error = reason;
  }

  const elapsed = (performance.now() - start).toFixed(1);
  const entry = node("li", undefined, "concurrency-result");
  const code = node("span", status === undefined ? "No response" : String(status), "status-code");
  code.dataset.tone = error ? "bad" : "ok";
  entry.append(node("strong", label), code, node("span", `${elapsed} ms`));
  const detail = error
    ? error.message.replace(/^\d{3} · /, "")
    : [value?.name, value?.state, value?.brand, value?.id].filter(Boolean).join(" · ");
  if (detail) entry.append(node("p", detail));
  results.append(entry);
  return { status, value, error };
}

async function testBrandDeleteRace(brand, observe) {
  const brandPath = `/brands/${brand.id}`;
  // Either the device wins (the brand stays and the delete gets 409), or the delete wins and
  // POST /devices recreates the brand name as a new record. Both outcomes keep the data consistent.
  const [creation, deletion] = await Promise.all([
    observe("POST device", "POST", "/devices", { name: "Concurrency test device", brand: brand.name, state: "available" }),
    observe("DELETE brand", "DELETE", brandPath)
  ]);
  const finalBrand = await observe("GET final brand", "GET", brandPath);
  if (creation.status !== 201 || !creation.value?.id) return false;
  const finalDevice = await observe("GET final device", "GET", devicePath(creation.value.id));
  if (finalDevice.status !== 200 || finalDevice.value?.brand !== brand.name) return false;
  if (deletion.status === 409) {
    return deletion.error?.code === "brand_referenced" && finalBrand.status === 200 && finalBrand.value?.id === brand.id;
  }
  const brands = await observe("GET brands", "GET", "/brands");
  const recreated = brands.value?.find(({ name }) => name === brand.name);
  return deletion.status === 204 && finalBrand.status === 404 && Boolean(recreated) && recreated.id !== brand.id;
}

const concurrencyForm = byId("concurrency-form");
concurrencyForm.addEventListener("submit", async event => {
  event.preventDefault();
  const button = concurrencyForm.querySelector("button");
  if (button.disabled) return;
  button.disabled = true;

  const status = byId("concurrency-status");
  const results = byId("concurrency-results");
  const scenario = concurrencyForm.elements.scenario.value;
  const observe = (label, method, path, body) => observeConcurrencyRequest(results, label, method, path, body);
  status.hidden = false;
  status.dataset.tone = "ok";
  status.textContent = "Creating test records…";
  results.replaceChildren();

  try {
    const brandResult = await observe("POST test brand", "POST", "/brands", { name: `Concurrency ${crypto.randomUUID()}` });
    if (brandResult.error) throw brandResult.error;
    const brand = brandResult.value;

    let passed;
    if (scenario === "brand-delete") {
      status.textContent = "Sending concurrent requests…";
      passed = await testBrandDeleteRace(brand, observe);
    } else {
      const fixture = await observe("POST test device", "POST", "/devices", {
        name: "Concurrency test device",
        brand: brand.name,
        state: "available"
      });
      if (fixture.error) throw fixture.error;
      const path = devicePath(fixture.value.id);
      status.textContent = "Sending concurrent requests…";

      const rename = scenario === "merge";
      const [stateResult, otherResult] = await Promise.all([
        observe("PATCH state", "PATCH", path, { state: rename ? "inactive" : "in-use" }),
        rename
          ? observe("PATCH name", "PATCH", path, { name: "Concurrency renamed" })
          : observe("DELETE device", "DELETE", path)
      ]);
      const final = await observe("GET final device", "GET", path);
      const merged = stateResult.status === 200 && otherResult.status === 200 &&
        final.value?.name === "Concurrency renamed" && final.value.state === "inactive";
      const stateWon = stateResult.status === 200 && otherResult.status === 409 && final.value?.state === "in-use";
      const deleteWon = stateResult.status === 404 && otherResult.status === 204 && final.status === 404;
      passed = rename ? merged : stateWon || deleteWon;
    }
    status.textContent = passed ? "Passed · final state matches a valid request order." : "Failed · unexpected result.";
    status.dataset.tone = passed ? "ok" : "bad";
  } catch (error) {
    status.textContent = error.message;
    status.dataset.tone = "bad";
  } finally {
    button.disabled = false;
    await refreshInventory();
  }
});
byId("cancel").addEventListener("click", () => {
  feedback();
  showEditor();
});
byId("check-health").addEventListener("click", checkHealth);
byId("refresh").addEventListener("click", () => refreshInventory(true));
byId("clear-activity").addEventListener("click", () => clearFeed(activity, "Requests and responses appear here."));
byId("device-stream-connect").addEventListener("click", () => {
  if (selected && (!stream || selected.id !== streamDeviceId)) connect(selected.id);
});
byId("stream-all").addEventListener("click", () => connect());
byId("stream-toggle").addEventListener("click", () => {
  if (!stream) {
    connect(streamDeviceId);
  } else {
    stream.close();
    stream = null;
    clearTimeout(refreshTimer);
    signal("stream-status", "Disconnected", "idle");
    byId("stream-toggle").textContent = "Connect";
  }
});

refreshInventory();
checkHealth();
connect(null, false);
