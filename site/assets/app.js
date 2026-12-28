(function () {
  "use strict";

  var THEME_KEY = "timcp_theme";
  var LANG_KEY = "timcp_lang";

  function applyTheme(theme) {
    var root = document.documentElement;
    var isDark = theme === "dark";
    if (isDark) {
      root.setAttribute("data-theme", "dark");
    } else {
      root.removeAttribute("data-theme");
    }
    document.querySelectorAll("[data-theme-toggle]").forEach(function (btn) {
      btn.setAttribute("aria-pressed", isDark ? "true" : "false");
    });
  }

  function initTheme() {
    var saved = null;
    try {
      saved = localStorage.getItem(THEME_KEY);
    } catch (_) {}
    applyTheme(saved === "dark" ? "dark" : "light");

    document.querySelectorAll("[data-theme-toggle]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var next = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark";
        applyTheme(next);
        try {
          localStorage.setItem(THEME_KEY, next);
        } catch (_) {}
      });
    });
  }

  function initLangSwitch() {
    var currentLang = document.documentElement.getAttribute("lang");
    if (currentLang) {
      try {
        localStorage.setItem(LANG_KEY, currentLang.toLowerCase().slice(0, 2));
      } catch (_) {}
    }

    document.querySelectorAll("[data-lang]").forEach(function (link) {
      link.addEventListener("click", function () {
        var targetLang = link.getAttribute("data-lang");
        if (targetLang) {
          try {
            localStorage.setItem(LANG_KEY, targetLang);
          } catch (_) {}
        }
      });
    });
  }

  function initHeroSim() {
    var sim = document.querySelector("[data-hero-sim]");
    if (!sim) {
      return;
    }
    var steps = Array.prototype.slice.call(sim.querySelectorAll("[data-sim-step]"));
    var panels = Array.prototype.slice.call(sim.querySelectorAll("[data-sim-panel]"));

    function activate(stepId, focusBtn) {
      steps.forEach(function (btn) {
        var selected = btn.getAttribute("data-sim-step") === stepId;
        btn.setAttribute("aria-selected", selected ? "true" : "false");
        btn.setAttribute("tabindex", selected ? "0" : "-1");
        if (selected && focusBtn) {
          btn.focus();
        }
      });
      panels.forEach(function (panel) {
        panel.hidden = panel.getAttribute("data-sim-panel") !== stepId;
      });
    }

    steps.forEach(function (btn, idx) {
      btn.addEventListener("click", function () {
        activate(btn.getAttribute("data-sim-step"), false);
      });

      btn.addEventListener("keydown", function (ev) {
        var nextIdx = -1;
        if (ev.key === "ArrowRight") {
          nextIdx = (idx + 1) % steps.length;
        } else if (ev.key === "ArrowLeft") {
          nextIdx = (idx - 1 + steps.length) % steps.length;
        } else if (ev.key === "Home") {
          nextIdx = 0;
        } else if (ev.key === "End") {
          nextIdx = steps.length - 1;
        }
        if (nextIdx >= 0) {
          ev.preventDefault();
          activate(steps[nextIdx].getAttribute("data-sim-step"), true);
        }
      });
    });
  }

  function initToolCatalog() {
    var root = document.querySelector("[data-tool-catalog]");
    if (!root) {
      return;
    }

    var surfaceBtns = Array.prototype.slice.call(root.querySelectorAll("[data-filter-surface]"));
    var classBtns = Array.prototype.slice.call(root.querySelectorAll("[data-filter-class]"));
    var searchInput = root.querySelector("[data-tool-search]");
    var countEl = root.querySelector("[data-tool-count]");
    var emptyEl = root.querySelector("[data-tool-empty]");
    var cards = Array.prototype.slice.call(root.querySelectorAll("[data-tool-card]"));

    var activeSurface = "all";
    var activeClass = "all";
    var query = "";
    var total = cards.length;
    var countTemplate = (countEl && countEl.getAttribute("data-count-template")) || "Showing {shown} of {total} tools";

    function render() {
      var shown = 0;
      var q = query.trim().toLowerCase();

      cards.forEach(function (card) {
        var s = card.getAttribute("data-surface") || "";
        var c = card.getAttribute("data-class") || "";
        var hay = (card.getAttribute("data-search") || card.textContent || "").toLowerCase();

        var matchSurface = activeSurface === "all" || s === activeSurface;
        var matchClass = activeClass === "all" || c === activeClass;
        var matchQuery = !q || hay.indexOf(q) !== -1;
        var visible = matchSurface && matchClass && matchQuery;

        card.hidden = !visible;
        if (visible) {
          shown += 1;
        }
      });

      if (countEl) {
        countEl.textContent = countTemplate
          .replace("{shown}", String(shown))
          .replace("{total}", String(total));
      }
      if (emptyEl) {
        emptyEl.hidden = shown > 0;
      }
    }

    function setSurface(surface) {
      activeSurface = surface || "all";
      surfaceBtns.forEach(function (btn) {
        var match = btn.getAttribute("data-filter-surface") === activeSurface;
        btn.setAttribute("aria-pressed", match ? "true" : "false");
      });
      render();
    }

    function setSafetyClass(cls) {
      activeClass = cls || "all";
      classBtns.forEach(function (btn) {
        var match = btn.getAttribute("data-filter-class") === activeClass;
        btn.setAttribute("aria-pressed", match ? "true" : "false");
      });
      render();
    }

    surfaceBtns.forEach(function (btn) {
      btn.addEventListener("click", function () {
        setSurface(btn.getAttribute("data-filter-surface"));
      });
    });

    classBtns.forEach(function (btn) {
      btn.addEventListener("click", function () {
        setSafetyClass(btn.getAttribute("data-filter-class"));
      });
    });

    if (searchInput) {
      searchInput.addEventListener("input", function () {
        query = searchInput.value || "";
        render();
      });
    }

    document.querySelectorAll("[data-jump-surface]").forEach(function (link) {
      link.addEventListener("click", function () {
        var targetSurface = link.getAttribute("data-jump-surface");
        if (targetSurface) {
          setSurface(targetSurface);
        }
      });
    });

    render();
  }

  function initTabs() {
    document.querySelectorAll("[data-tabs]").forEach(function (group) {
      var tabs = Array.prototype.slice.call(group.querySelectorAll('[role="tab"]'));
      var panels = Array.prototype.slice.call(group.querySelectorAll('[role="tabpanel"]'));

      function activate(targetId, focusTab) {
        tabs.forEach(function (tab) {
          var selected = tab.getAttribute("data-tab") === targetId;
          tab.setAttribute("aria-selected", selected ? "true" : "false");
          tab.setAttribute("tabindex", selected ? "0" : "-1");
          tab.classList.toggle("is-active", selected);
          if (selected && focusTab) {
            tab.focus();
          }
        });
        panels.forEach(function (panel) {
          panel.hidden = panel.getAttribute("data-panel") !== targetId;
        });
      }

      tabs.forEach(function (tab, idx) {
        tab.addEventListener("click", function () {
          activate(tab.getAttribute("data-tab"), false);
        });

        tab.addEventListener("keydown", function (ev) {
          var nextIdx = -1;
          if (ev.key === "ArrowRight") {
            nextIdx = (idx + 1) % tabs.length;
          } else if (ev.key === "ArrowLeft") {
            nextIdx = (idx - 1 + tabs.length) % tabs.length;
          } else if (ev.key === "Home") {
            nextIdx = 0;
          } else if (ev.key === "End") {
            nextIdx = tabs.length - 1;
          }
          if (nextIdx >= 0) {
            ev.preventDefault();
            activate(tabs[nextIdx].getAttribute("data-tab"), true);
          }
        });
      });
    });
  }

  var toastTimer = null;
  function showToast(message) {
    var toast = document.getElementById("copy-toast");
    if (!toast) {
      return;
    }
    if (message) {
      toast.textContent = message;
    }
    toast.classList.add("is-visible");
    if (toastTimer) {
      clearTimeout(toastTimer);
    }
    toastTimer = setTimeout(function () {
      toast.classList.remove("is-visible");
    }, 1800);
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      var ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      try {
        var ok = document.execCommand("copy");
        document.body.removeChild(ta);
        if (ok) {
          resolve();
        } else {
          reject(new Error("execCommand failed"));
        }
      } catch (err) {
        document.body.removeChild(ta);
        reject(err);
      }
    });
  }

  function initCopyButtons() {
    document.querySelectorAll(".code-block").forEach(function (block) {
      var btn = block.querySelector(".copy-btn");
      var code = block.querySelector("pre code");
      if (!btn || !code) {
        return;
      }

      var defaultLabel = btn.getAttribute("data-copy-label") || btn.textContent.trim();
      var copiedLabel = btn.getAttribute("data-copied-label") || "Copied!";

      btn.addEventListener("click", function () {
        var text = code.innerText.replace(/\n$/, "");
        copyText(text).then(function () {
          btn.textContent = copiedLabel;
          btn.classList.add("is-copied");
          showToast(copiedLabel);
          setTimeout(function () {
            btn.textContent = defaultLabel;
            btn.classList.remove("is-copied");
          }, 1600);
        });
      });
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    initTheme();
    initLangSwitch();
    initHeroSim();
    initToolCatalog();
    initTabs();
    initCopyButtons();
  });
})();
