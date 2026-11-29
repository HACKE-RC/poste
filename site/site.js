// Copy buttons, theme preview switcher, install method tabs, the launch
// video's player, and the masthead's scroll bar where CSS can't drive it.
// Everything on the page reads cleanly without JavaScript.

// Copy buttons: the icon turns into a check, and a live region says so for
// screen readers.
for (const box of document.querySelectorAll("[data-copy]")) {
  const button = box.querySelector(".copy-btn");
  if (!button) continue;
  const status = document.createElement("span");
  status.className = "sr-only";
  status.setAttribute("aria-live", "polite");
  box.append(status);
  let timer;
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(box.dataset.copy);
      button.classList.add("done");
      status.textContent = "Copied";
    } catch {
      // No clipboard access: select the command so it can be copied by hand.
      getSelection().selectAllChildren(box.querySelector("code"));
      status.textContent = "Selected. Press Ctrl+C to copy.";
    }
    clearTimeout(timer);
    timer = setTimeout(() => {
      button.classList.remove("done");
      status.textContent = "";
    }, 1600);
  });
}

function wireTabs(list, select) {
  const tabs = [...list.querySelectorAll('[role="tab"]')];
  tabs.forEach((tab, i) => {
    tab.addEventListener("click", () => select(tab));
    tab.addEventListener("keydown", (event) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
      if (!step) return;
      event.preventDefault();
      const next = tabs[(i + step + tabs.length) % tabs.length];
      next.focus();
      select(next);
    });
  });
  return tabs;
}

const themeList = document.querySelector(".theme-tabs");
if (themeList) {
  const nameEl = document.querySelector(".theme-name");
  const win = document.querySelector(".theme-window");
  const tabs = wireTabs(themeList, (tab) => {
    const theme = tab.dataset.theme;
    for (const t of tabs) t.setAttribute("aria-selected", String(t === tab));
    for (const pane of document.querySelectorAll(".theme-pane")) {
      pane.classList.toggle("is-active", pane.dataset.theme === theme);
    }
    const term = document.querySelector(`.theme-pane[data-theme="${theme}"] .term`);
    if (term && win) {
      win.style.setProperty("--term-bg", getComputedStyle(term).getPropertyValue("--term-bg"));
      win.classList.toggle("is-light", tab.dataset.light === "true");
    }
    if (nameEl) nameEl.textContent = theme;
  });
}

const installList = document.querySelector(".install-tabs");
if (installList) {
  const tabs = wireTabs(installList, (tab) => {
    for (const t of tabs) {
      const selected = t === tab;
      t.setAttribute("aria-selected", String(selected));
      document.getElementById(t.getAttribute("aria-controls")).hidden = !selected;
    }
  });
}

// The launch video plays in a player over the page. Its link points at the
// file, so without JavaScript the browser plays that instead.
const film = document.getElementById("film");
const filmLink = document.querySelector(".film-link");
if (film && filmLink && film.showModal) {
  const video = film.querySelector("video");
  filmLink.addEventListener("click", (event) => {
    event.preventDefault();
    film.showModal();
    video.play().catch(() => {});
  });
  // Close on a click outside the video, but only one that started there: a
  // drag along the seek bar that ends outside must not close the player.
  let pressedOutside = false;
  film.addEventListener("pointerdown", (event) => {
    pressedOutside = event.target === film;
  });
  film.addEventListener("click", (event) => {
    if (pressedOutside && event.target === film) film.close();
  });
  // ← and → step five seconds, as most players do. They are taken before
  // the video's own controls see them, which step a hundredth of the video.
  film.addEventListener("keydown", (event) => {
    const step = { ArrowLeft: -5, ArrowRight: 5 }[event.key];
    if (!step || event.target.closest("button")) return;
    event.preventDefault();
    event.stopPropagation();
    video.currentTime = Math.max(0, Math.min(video.duration || 0, video.currentTime + step));
  }, true);
  film.addEventListener("close", () => video.pause());
}

// Browsers without scroll-driven animations get the masthead's scroll bar
// from here: --scrolled is how far down the page is, from 0 to 1.
const masthead = document.querySelector(".masthead");
if (masthead && !CSS.supports("animation-timeline: scroll()")) {
  const root = document.documentElement;
  let queued = false;
  const update = () => {
    queued = false;
    const range = root.scrollHeight - root.clientHeight;
    masthead.style.setProperty("--scrolled", Math.min(1, Math.max(0, scrollY / Math.max(1, range))));
  };
  const queue = () => {
    if (!queued) {
      queued = true;
      requestAnimationFrame(update);
    }
  };
  addEventListener("scroll", queue, { passive: true });
  addEventListener("resize", queue);
  update();
}
