// Copy buttons, the theme preview and the install tabs. The page reads fine
// without any of it.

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

// Arrow keys move between tabs, as in a native tab list.
function tabList(list, select) {
  const tabs = [...list.querySelectorAll('[role="tab"]')];
  tabs.forEach((tab, i) => {
    tab.addEventListener("click", () => select(tab));
    tab.addEventListener("keydown", (event) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
      if (!step) return;
      const next = tabs[(i + step + tabs.length) % tabs.length];
      next.focus();
      select(next);
    });
  });
  return tabs;
}

const themeList = document.querySelector(".theme-tabs");
if (themeList) {
  const tabs = tabList(themeList, (tab) => {
    for (const t of tabs) t.setAttribute("aria-selected", String(t === tab));
    for (const pane of document.querySelectorAll(".theme-pane")) {
      pane.classList.toggle("is-active", pane.dataset.theme === tab.dataset.theme);
    }
    const pane = document.querySelector(`.theme-pane[data-theme="${tab.dataset.theme}"] .term`);
    const win = document.querySelector(".theme-window");
    if (pane && win) win.style.setProperty("--term-bg", getComputedStyle(pane).getPropertyValue("--term-bg"));
    document.querySelector(".theme-name").textContent = tab.dataset.theme;
  });
}

const installList = document.querySelector(".install .tabs");
if (installList) {
  const tabs = tabList(installList, (tab) => {
    for (const t of tabs) {
      const selected = t === tab;
      t.setAttribute("aria-selected", String(selected));
      document.getElementById(t.getAttribute("aria-controls")).hidden = !selected;
    }
  });
}

if (matchMedia("(prefers-reduced-motion: no-preference)").matches && "IntersectionObserver" in window) {
  const seen = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      if (entry.isIntersecting) {
        entry.target.classList.add("seen");
        seen.unobserve(entry.target);
      }
    }
  }, { rootMargin: "0px 0px -10% 0px" });
  for (const el of document.querySelectorAll(".section .wrap > *, .cell")) {
    el.classList.add("reveal");
    seen.observe(el);
  }
}
