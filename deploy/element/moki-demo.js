/*
 * MokiBox demo helper.
 *
 * Element shows an optional "Verify this session" toast for every new
 * encrypted-device login, plus a desktop-notification prompt. The demo
 * accounts are disposable test users, so this helper clicks the toast's
 * "Later/Not now" action automatically. It only touches those specific
 * toasts; all other Element notifications stay.
 *
 * It also hides the homeserver's built-in admin room from the room list so
 * the demo sidebar contains only the prepared "MokiBox Demo" room.
 */
(function () {
  "use strict";

  var TITLE = /Verifikasi sesi ini|Verify this session|Aktifkan notifikasi desktop|Enable desktop notifications/i;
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
      'button.mx_RoomListItemView[aria-label*="Admin Room"]{display:none !important}' +
      /* Demo logins always create fresh, not-yet-verified devices, which
         would otherwise show a red "unverified device" shield on every
         message. Hide the per-message padlock; the room still shows its
         encryption banner and messages stay end-to-end encrypted. */
      '.mx_E2ePadlock{display:none !important}';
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
