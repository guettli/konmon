"use strict";

// --- main ---

// The colours: as the system says, or as chosen (remembered per browser).
const themeSelect = document.getElementById("theme");
function setTheme(t) {
  if (t) document.documentElement.dataset.theme = t;
  else delete document.documentElement.dataset.theme;
}
try {
  themeSelect.value = localStorage.getItem("konmon-theme") || "";
} catch {
  // No storage: as the system says.
}
setTheme(themeSelect.value);
themeSelect.addEventListener("change", () => {
  setTheme(themeSelect.value);
  try {
    localStorage.setItem("konmon-theme", themeSelect.value);
  } catch {
    // Not remembered.
  }
});

// staleAfter: without a stored change for this long, konmon run is
// probably not running (or the cluster is very quiet).
const staleAfter = 15 * 60000;

async function refreshSummary() {
  try {
    const s = await api("/api/summary");
    logsOnce = Promise.resolve(!!s.logs);
    crashLogsOnce = Promise.resolve(!!s.crashLogs);
    document.getElementById("nav-crashes").hidden = !s.crashLogs;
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
    // The counts stay whole; the rest is cut with … on a narrow screen,
    // the whole of it in the tooltip then.
    const rest = el(
      "span",
      {
        class: "summary-rest",
        onmouseenter: (e) => {
          const r = e.currentTarget;
          r.title = r.scrollWidth > r.clientWidth ? r.textContent.replace(/^ · /, "") : "";
        },
      },
      ` · ${s.objects} objects of ${s.types} types`,
      s.lastSeen ? ` · last evaluation ${ago(s.lastSeen, s.now)}` : "",
      // The file name only: the header stays short; the path in the tooltip.
      el("span", { title: `${s.db}\nkonmon ${s.version}` }, ` · ${s.db.split(/[\\/]/).pop()}`),
    );
    document
      .getElementById("summary")
      .replaceChildren(
        el("span", { class: "badges" }, levels.length ? levels : el("span", {}, "no open findings")),
        rest,
      );
  } catch (e) {
    document.getElementById("summary").replaceChildren(el("span", { class: "error" }, e.message));
  }
}

// The namespace scope: the namespace of the last page which has a
// namespace filter. The nav links carry it to the other such pages, so a
// namespace picked on Pods stays on Events and Changes.
const scopedViews = new Set(["findings", "pods", "crashes", "events", "changes", "resources", "volumes", "objects"]);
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
    else if (view === "crashes") await viewCrashes(params);
    else if (view === "search") await viewSearch(params);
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
// Grown to desktop width (a phone turned): no open menu left behind, and
// the filters folded on the phone are open.
matchMedia("(min-width: 601px)").addEventListener("change", (e) => {
  if (!e.matches) return;
  setMenu(false);
  for (const d of document.querySelectorAll("details.filters")) d.open = true;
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
  // The filters (filterBox) are open on a desktop always: not busy.
  return !!main().querySelector("details[open]:not(.filters), tr.diff-row, .rules, [data-more]");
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
  // The search of the page, else the one in the header.
  const box = main().querySelector('input[type="search"]') || document.getElementById("gsearch");
  if (box) {
    e.preventDefault();
    box.focus();
    box.select();
  }
});
// The header search finds objects by name (namespace, kind) on every
// page: the best 8 objects and 6 open findings, Enter opens the first.
const gsearch = document.getElementById("gsearch");
const gresults = document.getElementById("gsearch-results");
let gtimer = 0,
  gseq = 0,
  // shownFor: the text the list shows results for.
  shownFor = "";
function closeResults() {
  // Also a pending search: it would open the list again.
  clearTimeout(gtimer);
  gseq++;
  shownFor = "";
  gresults.hidden = true;
  gresults.replaceChildren();
}
gsearch.addEventListener("input", () => {
  clearTimeout(gtimer);
  const q = gsearch.value.trim();
  if (q.length < 2) return closeResults();
  gtimer = setTimeout(async () => {
    const mine = ++gseq;
    try {
      // The server ranks: the name itself first, then names starting with it.
      // Objects and open findings (not of ignore rules), the worst first.
      const [r, fr] = await Promise.all([
        api("/api/objects?limit=8&sort=match&q=" + encodeURIComponent(q)),
        api("/api/findings?limit=6&q=" + encodeURIComponent(q)).catch(() => ({ findings: [] })),
      ]);
      if (mine !== gseq) return;
      const findings = fr.findings;

      fill(
        gresults,
        r.objects.length
          ? r.objects.map((o) =>
              el(
                "li",
                {},
                el(
                  "a",
                  { href: hashFor("object", [o.uid], new URLSearchParams()) },
                  el("span", { class: "muted" }, o.kind + " "),
                  o.namespace ? o.namespace + "/" : "",
                  o.name,
                ),
              ),
            )
          : el("li", { class: "muted" }, "No object found."),
        r.total > r.objects.length
          ? el(
              "li",
              {},
              el(
                "a",
                { href: hashFor("objects", [], new URLSearchParams({ q })) },
                `All ${r.totalCapped ? "many" : r.total} on Objects`,
              ),
            )
          : null,
        findings.length ? el("li", { class: "muted gsearch-head" }, "Open findings") : null,
        findings.map((f) =>
          el(
            "li",
            {},
            el(
              "a",
              {
                href: f.uid
                  ? hashFor("object", [f.uid], new URLSearchParams())
                  : hashFor("findings", [], new URLSearchParams({ q, level: "all" })),
                title: f.message,
              },
              levelSpan(f.level),
              ` ${f.check} `,
              el("span", { class: "muted" }, `${f.namespace ? f.namespace + "/" : ""}${f.name}: `),
              f.message,
            ),
          ),
        ),
        findings.length
          ? el(
              "li",
              {},
              el("a", { href: hashFor("findings", [], new URLSearchParams({ q, level: "all" })) }, "All on Findings"),
            )
          : null,
        q.length >= 3
          ? el(
              "li",
              { class: "gsearch-head" },
              el("a", { href: hashFor("search", [], new URLSearchParams({ q })) }, `Full-text search for “${q}”`),
            )
          : null,
      );
      gresults.hidden = false;
      shownFor = q;
    } catch (e) {
      fill(gresults, el("li", { class: "error" }, e.message));
      gresults.hidden = false;
    }
  }, 250);
});
gsearch.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    gsearch.value = "";
    closeResults();
    gsearch.blur();
  } else if (e.key === "Enter") {
    // Results of an older text would open the wrong object: then the
    // full-text search (all matches on Objects for a short text).
    const q = gsearch.value.trim();
    if (!q) return;
    if (shownFor === q && gresults.querySelector("li a")) gresults.querySelector("a").click();
    else {
      closeResults();
      location.hash =
        [...q].length >= 3
          ? hashFor("search", [], new URLSearchParams({ q }))
          : hashFor("objects", [], new URLSearchParams({ q }));
    }
  } else if (e.key === "ArrowDown") {
    e.preventDefault();
    gresults.querySelector("a")?.focus();
  }
});
gresults.addEventListener("keydown", (e) => {
  const links = [...gresults.querySelectorAll("a")];
  const i = links.indexOf(document.activeElement);
  if (e.key === "ArrowDown" && i < links.length - 1) (e.preventDefault(), links[i + 1].focus());
  else if (e.key === "ArrowUp") (e.preventDefault(), i > 0 ? links[i - 1].focus() : gsearch.focus());
  else if (e.key === "Escape") (closeResults(), gsearch.focus());
});
// A chosen object, or a click elsewhere, closes the list.
gresults.addEventListener("click", (e) => {
  if (e.target.closest("a")) {
    gsearch.value = "";
    closeResults();
  }
});
document.addEventListener("click", (e) => {
  if (!e.target.closest(".gsearch")) closeResults();
});
// Tab out of the box and the list: closed.
document.querySelector(".gsearch").addEventListener("focusout", () => {
  // Later: a click on a result (which some browsers do not focus) lands
  // first.
  setTimeout(() => {
    if (!document.querySelector(".gsearch").contains(document.activeElement)) closeResults();
  }, 200);
});

// The skip link: the hash is the route, so it focuses the page itself.
document.getElementById("skip").addEventListener("click", (e) => {
  e.preventDefault();
  main().focus();
});

route();
refreshSummary();
setInterval(refreshSummary, 30000);
