/*
 * MokiBox demo helper.
 *
 * Element shows a desktop-notification prompt on first login. This helper
 * clicks that prompt's "Later/Not now" action so it does not cover the room.
 * It deliberately does NOT dismiss device-verification prompts and does NOT
 * hide encryption indicators: those are the user-visible proof that the
 * room is end-to-end encrypted.
 *
 * It also hides the homeserver's built-in admin room from the room list so
 * the demo sidebar contains only the prepared "MokiBox Demo" room.
 */
(function () {
  "use strict";

  var TITLE = /Aktifkan notifikasi desktop|Enable desktop notifications/i;
  var DISMISS = /^(Nanti|Abaikan|Not now|Later|Dismiss)$/i;

  function dismissOptionalToast() {
    var toasts = document.querySelectorAll(".mx_Toast_toast");
    for (var i = 0; i < toasts.length; i++) {
      var toast = toasts[i];
      if (!TITLE.test(toast.textContent || "")) continue;
      var buttons = toast.querySelectorAll("button");
      for (var j = 0; j < buttons.length; j++) {
        if (DISMISS.test((buttons[j].textContent || "").trim())) {
          buttons[j].click();
          return;
        }
      }
    }
  }

  function addDemoStyles() {
    if (document.getElementById("moki-demo-styles")) return;
    var style = document.createElement("style");
    style.id = "moki-demo-styles";
    style.textContent =
      'button.mx_RoomListItemView[aria-label*="Admin Room"]{display:none !important}';
    (document.head || document.documentElement).appendChild(style);
  }

  function tick() {
    addDemoStyles();
    dismissOptionalToast();
  }

  var observer = new MutationObserver(tick);
  observer.observe(document.documentElement, { childList: true, subtree: true });
  setInterval(tick, 1500);
})();
