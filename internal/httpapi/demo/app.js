const byId = id => document.getElementById(id);
const editor = byId("editor");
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
const pageLimit = byId("page-limit");
const previousPage = byId("previous-page");
const nextPage = byId("next-page");
let activeFilters = new URLSearchParams();
let offset = 0;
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

async function request(method, path, body) {
  let response;
  let payload = null;
  try {
    response = await fetch(path, {
      method,
      cache: "no-store",
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body)
    });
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
    throw new Error(`${response.status} · ${message}`);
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
  for (const [select, placeholder] of [
    [filters.elements.brand, "All brands"],
    [editor.elements.brand, brands.length ? "Select a brand" : "No brands available"]
  ]) {
    const current = select.value;
    const empty = node("option", placeholder);
    empty.value = "";
    const options = brands.map(({ name }) => {
      const option = node("option", name);
      option.value = name;
      return option;
    });
    select.replaceChildren(empty, ...options);
    if (select === editor.elements.brand) {
      selectEditorBrand(current);
    } else {
      select.value = currentName(current) ?? "";
    }
  }
  const filteredBrand = activeFilters.get("brand");
  const renamedFilter = currentName(filteredBrand);
  if (filteredBrand && filteredBrand !== renamedFilter) {
    if (renamedFilter) activeFilters.set("brand", renamedFilter);
    else activeFilters.delete("brand");
    offset = 0;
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
  if (limit !== 20) query.set("limit", String(limit));
  if (offset !== 0) query.set("offset", String(offset));
  const message = byId("inventory-message");
  previousPage.disabled = true;
  nextPage.disabled = true;
  try {
    const page = await request("GET", "/devices" + (query.size ? "?" + query : ""));
    if (version !== listVersion) return;
    if (page.offset > 0 && page.offset >= page.total) {
      offset = page.total === 0 ? 0 : Math.floor((page.total - 1) / limit) * limit;
      return loadList();
    }
    renderRows(page.items);
    byId("device-count").textContent = page.total;
    message.textContent = activeFilters.size ? "No devices match these filters." : "No devices yet. Create your first device.";
    message.hidden = page.items.length > 0;
    const end = page.offset + page.items.length;
    byId("page-range").textContent = page.total ? `${page.offset + 1}–${end} of ${page.total}` : "0 results";
    previousPage.disabled = page.offset === 0;
    nextPage.disabled = end >= page.total;
  } catch (error) {
    if (version !== listVersion) return;
    rows.replaceChildren();
    byId("device-count").textContent = "—";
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

function connect(refreshOnOpen = true) {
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
    addEvent(JSON.parse(event.data));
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
    if (value) query.set(key, value);
  }
  activeFilters = query;
  offset = 0;
  loadList();
});
filters.addEventListener("reset", () => {
  activeFilters = new URLSearchParams();
  offset = 0;
  loadList();
});
pageLimit.addEventListener("change", () => {
  offset = 0;
  loadList();
});
previousPage.addEventListener("click", () => {
  offset = Math.max(0, offset - Number(pageLimit.value));
  loadList();
});
nextPage.addEventListener("click", () => {
  offset += Number(pageLimit.value);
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
  if (method === "PATCH") {
    for (const field of fields) {
      if (body[field] === selected[field]) delete body[field];
    }
    if (!Object.keys(body).length) {
      feedback("Change a field before saving with PATCH.", "bad");
      return;
    }
  }
  if ("brand" in body && editor.elements.brand.selectedOptions[0]?.hasAttribute("data-unavailable")) {
    feedback("Choose an available brand before saving.", "bad");
    return;
  }
  const path = selected ? devicePath(selected.id) : "/devices";
  deviceAction(async () => {
    const device = await request(method, path, body);
    showEditor(device);
    feedback(method === "POST" ? "Device created." : "Device updated.");
    refreshInventory();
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
      feedback("Choose Load test data or create a brand through the API, then refresh.");
    }
  });
  editor.elements.name.focus();
});
byId("load-test-data").addEventListener("click", () => deviceAction(async () => {
  const brands = ["Acme", "Contoso", "Fabrikam", "Northwind"];
  const names = ["Router", "Switch", "Gateway", "Access Point", "Modem"];
  const states = Object.keys(stateNames);
  let created = 0;
  feedback("Loading test data…");
  try {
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
    offset = 0;
    await refreshInventory();
  }
}));
byId("cancel").addEventListener("click", () => {
  feedback();
  showEditor();
});
byId("check-health").addEventListener("click", checkHealth);
byId("refresh").addEventListener("click", () => refreshInventory(true));
byId("clear-activity").addEventListener("click", () => clearFeed(activity, "Requests and responses appear here."));
byId("stream-toggle").addEventListener("click", () => {
  if (!stream) {
    connect();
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
connect(false);
