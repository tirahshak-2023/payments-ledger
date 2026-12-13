const $ = (id) => document.getElementById(id);
let lastRequest = null; // { key, body } kept so a retry reuses the same key

function newKey() {
  return (crypto.randomUUID ? crypto.randomUUID() : String(Date.now()) + Math.random().toString(16).slice(2));
}

async function api(path, opts = {}) {
  const res = await fetch(path, { headers: { "Content-Type": "application/json" }, ...opts });
  const data = await res.json().catch(() => ({}));
  return { ok: res.ok, status: res.status, data, replayed: res.headers.get("Idempotent-Replayed") === "true" };
}

function fmt(n) { return Number(n).toLocaleString("en-IN"); }

async function loadAccounts() {
  const { data: accounts } = await api("/accounts");
  accounts.sort((a, b) => (a.id === "system" ? -1 : b.id === "system" ? 1 : a.id.localeCompare(b.id)));
  const balances = await Promise.all(accounts.map(a => api("/accounts/" + encodeURIComponent(a.id))));
  const selects = [$("from"), $("to")];
  const prev = selects.map(s => s.value);
  selects.forEach(s => s.innerHTML = "");
  accounts.forEach(a => selects.forEach(s => s.add(new Option(a.name + " (" + a.id + ")", a.id))));
  if (prev[0]) $("from").value = prev[0];
  if (prev[1]) $("to").value = prev[1];
  if (!prev[1] && accounts.length > 1) $("to").selectedIndex = 1;
  $("accounts").replaceChildren(...accounts.map((a, i) => accountRow(a, balances[i].data.balance)));
}

// Cells are filled with textContent so account names are never parsed as HTML.
function accountRow(account, balance) {
  const row = document.createElement("tr");
  for (const text of [account.id, account.name, fmt(balance)]) {
    row.insertCell().textContent = text;
  }
  row.cells[2].className = "num " + (balance < 0 ? "neg" : "pos");
  return row;
}

function show(el, ok, text) { el.className = "msg " + (ok ? "ok" : "bad"); el.textContent = text; }

async function send(key, body) {
  const buttons = [$("send"), $("retry")];
  buttons.forEach(b => b.disabled = true);
  try {
    const r = await api("/transfers", { method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": key }, body: JSON.stringify(body) });
    if (r.ok) {
      const note = r.replayed ? " (replayed: original result returned, no second transfer)" : "";
      show($("msg"), true, `Transfer ${r.data.id} done: ${fmt(r.data.amount)} paise${note}.`);
    } else {
      show($("msg"), false, r.data.error || ("Failed with status " + r.status));
    }
  } catch {
    // The request may or may not have reached the server.
    show($("msg"), false, "No response from the server. Use \"Retry last request\"; it cannot send the money twice.");
  } finally {
    buttons.forEach(b => b.disabled = false);
  }
  await loadAccounts().catch(() => {});
}

$("transfer").addEventListener("submit", async (e) => {
  e.preventDefault();
  const body = { from: $("from").value, to: $("to").value, amount: Number($("amount").value) };
  lastRequest = { key: newKey(), body };
  await send(lastRequest.key, lastRequest.body);
});

$("retry").addEventListener("click", async () => {
  if (lastRequest) await send(lastRequest.key, lastRequest.body);
});

$("account").addEventListener("submit", async (e) => {
  e.preventDefault();
  const r = await api("/accounts", { method: "POST", body: JSON.stringify({ id: $("acc-id").value.trim(), name: $("acc-name").value.trim() }) });
  if (r.ok) { show($("acc-msg"), true, "Created " + r.data.id + "."); e.target.reset(); await loadAccounts(); }
  else show($("acc-msg"), false, r.data.error || "Failed");
});

loadAccounts();
