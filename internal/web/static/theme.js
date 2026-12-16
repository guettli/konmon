"use strict";

// The chosen colours before the page is drawn (main.js keeps the select):
// no flash of the system colours. Loaded in <head>.
try {
  const t = localStorage.getItem("konmon-theme");
  if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
} catch {
  // No storage: as the system says.
}
