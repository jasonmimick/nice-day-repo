// Nice Day Repo dashboard: sends approve, deny, pause and resume as JSON. A request
// carries only a node name and a proposal ID; the node decides what that ID means.
"use strict";
document.addEventListener("click", async (ev) => {
  const b = ev.target.closest("button[data-act]");
  if (!b) return;
  const node = encodeURIComponent(b.dataset.node);
  let url, body;
  if (b.dataset.act === "approve" || b.dataset.act === "deny") {
    url = "/v1/nodes/" + node + "/proposals/" + encodeURIComponent(b.dataset.id);
    body = { decision: b.dataset.act };
  } else {
    url = "/v1/nodes/" + node + "/pause";
    body = { paused: b.dataset.act === "pause" };
  }
  b.closest("[data-row]").querySelectorAll("button").forEach((x) => (x.disabled = true));
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
    credentials: "same-origin",
  });
  if (!res.ok) {
    const msg = b.closest("[data-row]").querySelector(".msg");
    if (msg) msg.textContent = res.status + " " + (await res.text());
    b.closest("[data-row]").querySelectorAll("button").forEach((x) => (x.disabled = false));
    return;
  }
  location.reload();
});
