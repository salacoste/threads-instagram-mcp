(function () {
  "use strict";

  var THEME_KEY = "timcp_theme";
  var LANG_KEY = "timcp_lang";

  function applyTheme(theme) {
    var root = document.documentElement;
    if (theme === "light") {
      root.setAttribute("data-theme", "light");
    } else {
      root.removeAttribute("data-theme");
    }
    var btns = document.querySelectorAll("[data-theme-toggle]");
    btns.forEach(function (btn) {
      btn.setAttribute("aria-pressed", theme === "light" ? "true" : "false");
    });
  }

  function initTheme() {
    var saved = null;
    try {
      saved = localStorage.getItem(THEME_KEY);
    } catch (_) {}
    applyTheme(saved === "light" ? "light" : "dark");

    document.querySelectorAll("[data-theme-toggle]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var next = document.documentElement.getAttribute("data-theme") === "light" ? "dark" : "light";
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
          var match = panel.getAttribute("data-panel") === targetId;
          panel.hidden = !match;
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
    initTabs();
    initCopyButtons();
  });
})();
