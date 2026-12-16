"use strict";

// --- main ---

// staleAfter: without a stored change for this long, konmon run is
// probably not running (or the cluster is very quiet).
const staleAfter = 15 * 60000;

async function refreshSummary() {
  try {
    const s = await api("/api/summary");
    const banner = document.getElementById("stale");
    // A sign of life: a stored change, or an evaluation (it updates the
    // open findings).
    const last = [s.lastWrite, s.lastSeen]
      .filter(Boolean)
      .map(Date.parse)
      .reduce((a, b) => Math.max(a, b), 0);
    const age = last ? Date.parse(s.now) - last : 0;
    if (age > staleAfter) {
      banner.hidden = false;
      fill(
        banner,
        `konmon run stored nothing since ${new Date(last).toLocaleString()} (${ago(new Date(last).toISOString(), s.now)}): is it running? The data may be old. (In a quiet cluster without findings this can be normal.)`,
      );
    } else {
      banner.hidden = true;
    }
    const levels = LEVELS.filter((l) => s.levels[l]).map((l) =>
      el(
        "a",
        {
          class: `level level-${l}`,
          href: hashFor("findings", [], new URLSearchParams({ level: "all" })),
          title: "Open findings",
        },
        `${s.levels[l]} ${l}`,
      ),
    );
    document
      .getElementById("summary")
      .replaceChildren(
        el("span", { class: "badges" }, levels.length ? levels : el("span", {}, "no open findings")),
        ` · ${s.objects} objects of ${s.types} types`,
        s.lastSeen ? ` · last evaluation ${ago(s.lastSeen, s.now)}` : "",
        el("span", { title: s.version }, ` · ${s.db}`),
      );
  } catch (e) {
    document.getElementById("summary").replaceChildren(el("span", { class: "error" }, e.message));
  }
}

// The namespace scope: the namespace of the last page which has a
// namespace filter. The nav links carry it to the other such pages, so a
// namespace picked on Pods stays on Events and Changes.
const scopedViews = new Set(["findings", "pods", "events", "changes", "resources", "volumes", "objects"]);
let scope = "";

function updateScope(view, params) {
  if (scopedViews.has(view) || view === "namespace") scope = params.get("namespace") || "";
  for (const a of document.querySelectorAll("nav a")) {
    const v = a.dataset.nav;
    a.href = hashFor(v, [], new URLSearchParams(scope && scopedViews.has(v) ? { namespace: scope } : {}));
  }
  const chip = document.getElementById("scope");
  chip.hidden = !scope;
  fill(
    chip,
    scope
      ? [
          "namespace ",
          el("strong", {}, scope),
          el(
            "button",
            {
              title: "Show all namespaces",
              onclick: () => {
                scope = "";
                const r = parseHash();
                if (scopedViews.has(r.view) && r.params.get("namespace")) {
                  r.params.delete("namespace");
                  location.hash = hashFor(r.view, r.args, r.params);
                } else updateScope(r.view, r.params);
              },
            },
            "×",
          ),
        ]
      : [],
  );
}

let routing = 0;
async function route() {
  const id = ++routing;
  try {
    const { view, args, params } = parseHash();
    for (const a of document.querySelectorAll("nav a, a.help-link"))
      a.classList.toggle(
        "active",
        a.dataset.nav === view ||
          (view === "object" && a.dataset.nav === "objects") ||
          (view === "namespace" && a.dataset.nav === "namespaces"),
      );
    // A namespace page scopes the other pages to it.
    updateScope(view, view === "namespace" ? new URLSearchParams({ namespace: args[0] || "" }) : params);
    if (view === "objects") await viewObjects(params);
    else if (view === "changes") await viewChanges(params);
    else if (view === "resources") await viewResources(params);
    else if (view === "volumes") await viewVolumes(params);
    else if (view === "namespaces") await viewNamespaces(params);
    else if (view === "pods") await viewPods(params);
    else if (view === "nodes") await viewNodes(params);
    else if (view === "overview") await viewOverview();
    else if (view === "events") await viewEvents(params);
    else if (view === "images") await viewImages(params);
    else if (view === "types") await viewTypes(params);
    else if (view === "object") await viewObject(args, params);
    else if (view === "findings") await viewFindings(params);
    else if (view === "help") await viewHelp();
    else if (view === "namespace") await viewNamespace(args, params);
    else show(el("p", { class: "error" }, `No page ${view}.`));
  } catch (e) {
    if (id === routing) show(el("p", { class: "error" }, e.message));
  }
}

window.addEventListener("hashchange", route);

// On a phone the navigation is behind a menu button; a page link closes it.
const menu = document.getElementById("menu");
function setMenu(open) {
  document.body.classList.toggle("menu-open", open);
  menu.setAttribute("aria-expanded", String(open));
}
menu.addEventListener("click", () => setMenu(!document.body.classList.contains("menu-open")));
// Any page link closes it, also one to the page shown; so does Escape.
document.getElementById("nav").addEventListener("click", (e) => {
  if (e.target.closest("a")) setMenu(false);
});
window.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && document.body.classList.contains("menu-open")) {
    setMenu(false);
    menu.focus();
  }
});
// Grown to desktop width: no open menu left behind.
matchMedia("(min-width: 601px)").addEventListener("change", (e) => {
  if (e.matches) setMenu(false);
});

// Auto-refresh: every 30 s the page is loaded again, keeping the URL (its
// filters) and the scroll position; not while the tab is hidden or a time
// in the past is shown, and not on object pages (open diffs would close).
const autoRefresh = document.getElementById("autorefresh");
try {
  autoRefresh.checked = localStorage.getItem("konmon-autorefresh") === "1";
} catch {
  // No storage (a private window): off.
}
autoRefresh.addEventListener("change", () => {
  try {
    localStorage.setItem("konmon-autorefresh", autoRefresh.checked ? "1" : "0");
  } catch {
    // Not remembered.
  }
});

// busy: the user works on the page: types in a field, or opened
// something (an ignore rule, a diff, more rows) which a refresh would
// close.
function busy() {
  const a = document.activeElement;
  if (a && main().contains(a) && a.matches("input, select, textarea")) return true;
  return !!main().querySelector("details[open], tr.diff-row, .rules, [data-more]");
}

setInterval(async () => {
  if (!autoRefresh.checked || document.hidden || busy()) return;
  const { view, params } = parseHash();
  if (view === "object" || params.get("at") || params.get("until")) return;
  const hash = location.hash,
    y = window.scrollY;
  await route();
  // Not if another page was opened meanwhile.
  if (location.hash === hash) window.scrollTo(0, y);
}, 30000);
// "/" jumps to the search box of the page, as on many sites; "?" opens
// the help.
window.addEventListener("keydown", (e) => {
  if ((e.key !== "/" && e.key !== "?") || e.ctrlKey || e.metaKey || e.altKey) return;
  const t = e.target;
  if (t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement || t instanceof HTMLSelectElement) return;
  if (e.key === "?") {
    location.hash = "#/help";
    return;
  }
  const box = main().querySelector('input[type="search"]');
  if (box) {
    e.preventDefault();
    box.focus();
    box.select();
  }
});
route();
refreshSummary();
setInterval(refreshSummary, 30000);
