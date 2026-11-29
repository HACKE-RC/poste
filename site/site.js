// Copy buttons, interactive screenshot switchers, install tabs, and scroll reveal.
// Every section remains readable without JavaScript.

for (const box of document.querySelectorAll("[data-copy]")) {
  const button = box.querySelector(".copy");
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(box.dataset.copy);
      button.textContent = "Copied";
      button.classList.add("done");
    } catch {
      button.textContent = "Select it";
    }
    setTimeout(() => {
      button.textContent = "Copy";
      button.classList.remove("done");
    }, 1600);
  });
}

function wireTabList(list, select, orientation) {
  const tabs = [...list.querySelectorAll('[role="tab"]')];
  const prevKey = orientation === "vertical" ? "ArrowUp" : "ArrowLeft";
  const nextKey = orientation === "vertical" ? "ArrowDown" : "ArrowRight";
  tabs.forEach((tab, i) => {
    tab.addEventListener("click", () => select(tab));
    tab.addEventListener("keydown", (event) => {
      let step = 0;
      if (event.key === nextKey || event.key === "ArrowRight") step = 1;
      if (event.key === prevKey || event.key === "ArrowLeft") step = -1;
      if (!step) return;
      event.preventDefault();
      const next = tabs[(i + step + tabs.length) % tabs.length];
      next.focus();
      select(next);
    });
  });
  return tabs;
}

// Reading views switcher
const stageList = document.querySelector(".stage-tabs");
if (stageList) {
  const labelEl = document.querySelector(".stage-label");
  const keysEl = document.querySelector(".stage-keys");
  const tabs = wireTabList(stageList, (tab) => {
    const view = tab.dataset.view;
    for (const t of tabs) t.setAttribute("aria-selected", String(t === tab));
    for (const pane of document.querySelectorAll(".stage-window .pane")) {
      const active = pane.dataset.view === view;
      pane.classList.toggle("is-active", active);
      if (active) {
        if (labelEl) labelEl.textContent = pane.dataset.label || "";
        if (keysEl) keysEl.textContent = pane.dataset.keys || "";
      }
    }
  }, "vertical");
}

// Theme preview switcher
const themeList = document.querySelector(".theme-tabs");
if (themeList) {
  const nameEl = document.querySelector(".theme-name");
  const win = document.querySelector(".theme-window");
  const tabs = wireTabList(themeList, (tab) => {
    const theme = tab.dataset.theme;
    for (const t of tabs) t.setAttribute("aria-selected", String(t === tab));
    for (const pane of document.querySelectorAll(".theme-pane")) {
      pane.classList.toggle("is-active", pane.dataset.theme === theme);
    }
    const term = document.querySelector(`.theme-pane[data-theme="${theme}"] .term`);
    if (term && win) {
      win.style.setProperty("--term-bg", getComputedStyle(term).getPropertyValue("--term-bg"));
    }
    if (nameEl) nameEl.textContent = theme;
  }, "horizontal");
}

// Install method switcher
const installList = document.querySelector(".install .tabs");
if (installList) {
  const tabs = wireTabList(installList, (tab) => {
    for (const t of tabs) {
      const selected = t === tab;
      t.setAttribute("aria-selected", String(selected));
      document.getElementById(t.getAttribute("aria-controls")).hidden = !selected;
    }
  }, "horizontal");
}

// Subtle scroll reveal
if (matchMedia("(prefers-reduced-motion: no-preference)").matches && "IntersectionObserver" in window) {
  const seen = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      if (entry.isIntersecting) {
        entry.target.classList.add("seen");
        seen.unobserve(entry.target);
      }
    }
  }, { rootMargin: "0px 0px -8% 0px" });
  for (const el of document.querySelectorAll(".section .wrap > *, .why-grid")) {
    el.classList.add("reveal");
    seen.observe(el);
  }
}
