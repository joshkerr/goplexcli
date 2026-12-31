/* Prism shared helpers — strict CSP safe (no inline styles, no innerHTML). */
(function () {
  "use strict";

  function el(tag, attrs) {
    var node = document.createElement(tag);
    if (attrs) {
      var keys = Object.keys(attrs);
      for (var i = 0; i < keys.length; i++) {
        var k = keys[i];
        var v = attrs[k];
        if (v === undefined || v === null || v === false) continue;
        if (k === "className") {
          node.className = String(v);
        } else if (k === "text") {
          node.textContent = String(v);
        } else if (k === "dataset" && typeof v === "object") {
          var dkeys = Object.keys(v);
          for (var j = 0; j < dkeys.length; j++) {
            if (v[dkeys[j]] !== undefined && v[dkeys[j]] !== null) {
              node.dataset[dkeys[j]] = String(v[dkeys[j]]);
            }
          }
        } else if (k.slice(0, 2) === "on" && typeof v === "function") {
          node.addEventListener(k.slice(2).toLowerCase(), v);
        } else if (v === true) {
          node.setAttribute(k, "");
        } else {
          node.setAttribute(k, String(v));
        }
      }
    }
    for (var c = 2; c < arguments.length; c++) {
      appendChildSafe(node, arguments[c]);
    }
    return node;
  }

  function appendChildSafe(parent, child) {
    if (child === null || child === undefined || child === false) return;
    if (Array.isArray(child)) {
      for (var i = 0; i < child.length; i++) appendChildSafe(parent, child[i]);
      return;
    }
    if (child instanceof Node) {
      parent.appendChild(child);
    } else {
      parent.appendChild(document.createTextNode(String(child)));
    }
  }

  function clearNode(node) {
    while (node && node.firstChild) node.removeChild(node.firstChild);
  }

  async function apiFetch(path, opts) {
    var options = Object.assign({ credentials: "same-origin" }, opts || {});
    var headers = Object.assign({}, options.headers || {});
    if (options.json !== undefined) {
      headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(options.json);
      delete options.json;
    }
    options.headers = headers;
    var res = await fetch(path, options);
    var ct = res.headers.get("content-type") || "";
    var payload = null;
    if (ct.indexOf("application/json") !== -1) {
      try {
        payload = await res.json();
      } catch (_) {
        payload = null;
      }
    } else {
      try {
        payload = await res.text();
      } catch (_) {
        payload = "";
      }
    }
    if (!res.ok) {
      var msg = (payload && payload.error) ? payload.error : ("HTTP " + res.status);
      var err = new Error(msg);
      err.status = res.status;
      throw err;
    }
    return payload;
  }

  function photoURL(thumbPath, width, height) {
    if (!thumbPath) return "";
    var w = width || 342;
    var h = height || 513;
    return "/photo/:/transcode?width=" + encodeURIComponent(w) +
      "&height=" + encodeURIComponent(h) +
      "&url=" + encodeURIComponent(thumbPath);
  }

  function idFromKey(key) {
    if (!key || typeof key !== "string") return "";
    var prefix = "/local/metadata/";
    if (key.indexOf(prefix) === 0) {
      return key.slice(prefix.length);
    }
    return "";
  }

  function fmtDurationMs(ms) {
    if (!ms || ms <= 0) return "";
    var mins = Math.round(ms / 60000);
    if (mins < 60) return mins + "m";
    var h = Math.floor(mins / 60);
    var m = mins % 60;
    return m > 0 ? (h + "h " + m + "m") : (h + "h");
  }

  function fmtClock(sec) {
    if (!isFinite(sec) || sec < 0) sec = 0;
    var total = Math.floor(sec);
    var h = Math.floor(total / 3600);
    var m = Math.floor((total % 3600) / 60);
    var s = total % 60;
    var mm = m < 10 ? "0" + m : String(m);
    var ss = s < 10 ? "0" + s : String(s);
    if (h > 0) return h + ":" + mm + ":" + ss;
    return m + ":" + ss;
  }

  function fmtBytes(bytes) {
    if (!bytes || bytes <= 0) return "";
    var units = ["B", "KB", "MB", "GB", "TB", "PB"];
    var idx = 0;
    var val = bytes;
    while (val >= 1024 && idx < units.length - 1) {
      val /= 1024;
      idx++;
    }
    return (val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(1)) + " " + units[idx];
  }

  function fmtSpeed(bps) {
    if (!bps || bps <= 0) return "";
    return fmtBytes(bps) + "/s";
  }

  function showToast(message, kind) {
    var host = document.getElementById("toast-host");
    if (!host) return;
    var toast = el("div", { className: "toast" + (kind ? " toast-" + kind : ""), text: message });
    host.appendChild(toast);
    setTimeout(function () {
      toast.classList.add("toast-out");
      setTimeout(function () {
        if (toast.parentNode) toast.parentNode.removeChild(toast);
      }, 260);
    }, 3400);
  }

  window.Prism = {
    el: el,
    clearNode: clearNode,
    apiFetch: apiFetch,
    photoURL: photoURL,
    idFromKey: idFromKey,
    fmtDurationMs: fmtDurationMs,
    fmtClock: fmtClock,
    fmtBytes: fmtBytes,
    fmtSpeed: fmtSpeed,
    showToast: showToast
  };
})();
