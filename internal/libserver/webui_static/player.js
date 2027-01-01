/* Prism Cinema Web Player — Direct Play, fMP4 MKV Remux, Safari HLS, Live Transcode. */
(function () {
  "use strict";

  var el = Prism.el;
  var clearNode = Prism.clearNode;
  var apiFetch = Prism.apiFetch;
  var idFromKey = Prism.idFromKey;
  var fmtClock = Prism.fmtClock;
  var showToast = Prism.showToast;

  var stageEl = document.getElementById("player-stage");
  var videoEl = document.getElementById("player-video");
  var unmuteBtn = document.getElementById("btn-unmute");
  var spinnerEl = document.getElementById("player-spinner");
  var titleEl = document.getElementById("osd-title");
  var subEl = document.getElementById("osd-sub");
  var modeBadgeEl = document.getElementById("mode-badge");
  var scrubEl = document.getElementById("scrub-slider");
  var timeCurEl = document.getElementById("time-cur");
  var timeRemEl = document.getElementById("time-rem");
  var playBtn = document.getElementById("btn-play");
  var back10Btn = document.getElementById("btn-back10");
  var fwd30Btn = document.getElementById("btn-fwd30");
  var muteBtn = document.getElementById("btn-mute");
  var volEl = document.getElementById("vol-slider");
  var chapSel = document.getElementById("sel-chapters");
  var audioSel = document.getElementById("sel-audio");
  var subsSel = document.getElementById("sel-subs");
  var subMinusBtn = document.getElementById("btn-sub-minus");
  var subPlusBtn = document.getElementById("btn-sub-plus");
  var qualSel = document.getElementById("sel-quality");
  var bufSel = document.getElementById("sel-buffer");
  var statsBtn = document.getElementById("btn-stats");
  var nextEpBtn = document.getElementById("btn-next-ep");
  var fsBtn = document.getElementById("btn-fs");
  var subCueEl = document.getElementById("sub-cue");
  var upNextCard = document.getElementById("upnext-card");

  var statsHudEl = document.getElementById("stats-hud");
  var hudCloseBtn = document.getElementById("hud-close");
  var hudDotEl = document.getElementById("hud-dot");
  var hudStateEl = document.getElementById("hud-state");
  var hudBufMainEl = document.getElementById("hud-buf-main");
  var hudBufTargetEl = document.getElementById("hud-buf-target");
  var hudMeterEl = document.getElementById("hud-meter");
  var hudRateEl = document.getElementById("hud-rate");
  var hudRatioEl = document.getElementById("hud-ratio");
  var hudClientMemEl = document.getElementById("hud-client-mem");
  var hudServerMemEl = document.getElementById("hud-server-mem");
  var hudCodecEl = document.getElementById("hud-codec");
  var hudFramesEl = document.getElementById("hud-frames");
  var hudRouteEl = document.getElementById("hud-route");
  var hudLanLinkEl = document.getElementById("hud-lan-link");
  var hudPresetsEl = document.getElementById("hud-presets");

  var BUFFER_PRESETS = {
    30:  { sec: 30,  capBytes: 96 * 1024 * 1024 },
    90:  { sec: 90,  capBytes: 224 * 1024 * 1024 },
    180: { sec: 180, capBytes: 384 * 1024 * 1024 }
  };
  var SB_MAX_AHEAD_SEC = 48;
  var SB_MAX_AHEAD_BYTES = 64 * 1024 * 1024;
  var SB_KEEP_BEHIND_SEC = 20;
  var SB_MIN_KEEP_BEHIND_SEC = 14;
  var SB_APPEND_BATCH_BYTES = 1024 * 1024;

  var ua = navigator.userAgent || "";
  var isAppleSafari = /Safari/i.test(ua) && !/Chrome|Chromium|CriOS|Edg|OPR|Firefox|FxiOS/i.test(ua);

  var pState = {
    id: "",
    media: null,
    info: null,
    ticket: "",
    durationSec: 0,
    baseOffsetSec: 0,
    isDirectRaw: false,
    hlsSessionId: "",
    quality: "remux", // "remux" | "1080" | "720" | "480"
    audioOrd: 0,
    activeModeLabel: "",
    triedTranscodeFallback: false,
    scrubbing: false,
    subCues: [],
    subOffsetSec: 0,
    nextEpisode: null,
    upNextDismissed: false,
    idleTimer: null,
    timelineTimer: null,
    seekSeq: 0,
    bufferTargetSec: 90,
    activeStreamSid: "",
    mse: null,
    statsVisible: false,
    statsTimer: null,
    serverStatsTimer: null,
    serverStats: null,
    rateSamples: [],
    smoothedRateBps: 0,
    totalDownloadedBytes: 0,
    prevRawBufEnd: 0,
    stallCount: 0,
    stallStartedAt: 0,
    isBufferingWait: false,
    waitOverlayTimer: null,
    waitStartMediaTime: -1,
    wantAutoPlay: true,
    sessionDecodedFrames: false,
    mseReconnectTries: 0,
    netErrorRetries: 0,
    lastReconnectPos: -1,
    reconnectTimer: null
  };

  function ticketExpiringSoon(ticket) {
    if (!ticket) return false;
    var dot = String(ticket).indexOf(".");
    if (dot <= 0) return false;
    var exp = parseInt(String(ticket).slice(0, dot), 10);
    return isFinite(exp) && exp > 0 && (Date.now() / 1000 > exp - 600);
  }

  async function refreshTicketIfNeeded() {
    if (!pState.ticket || !ticketExpiringSoon(pState.ticket)) return;
    try {
      var fresh = await apiFetch("/api/v1/stream/info?id=" + encodeURIComponent(pState.id));
      if (fresh && fresh.ticket) {
        pState.ticket = fresh.ticket;
        if (pState.info) pState.info.ticket = fresh.ticket;
      }
    } catch (_) {}
  }

  function scheduleStreamReconnect(resumePos, isMSE) {
    if (pState.reconnectTimer) clearTimeout(pState.reconnectTimer);
    var attempt = isMSE ? ++pState.mseReconnectTries : ++pState.netErrorRetries;
    var delayMs = attempt <= 1 ? 0 : Math.min(6000, 750 * Math.pow(2, attempt - 2));
    pState.lastReconnectPos = resumePos;
    pState.reconnectTimer = setTimeout(async function () {
      pState.reconnectTimer = null;
      await refreshTicketIfNeeded();
      startStreamAt(resumePos);
    }, delayMs);
  }

  function parseQuery() {
    var params = new URLSearchParams(window.location.search);
    var id = params.get("id") || idFromKey(params.get("key") || "");
    var start = parseFloat(params.get("t") || "0");
    if (!isFinite(start) || start < 0) start = -1;
    return { id: id, start: start };
  }

  function currentMediaTime() {
    var vt = videoEl.currentTime || 0;
    return pState.isDirectRaw ? vt : (pState.baseOffsetSec + vt);
  }

  function totalDuration() {
    if (pState.isDirectRaw && isFinite(videoEl.duration) && videoEl.duration > 0) {
      return videoEl.duration;
    }
    return pState.durationSec || (isFinite(videoEl.duration) ? videoEl.duration : 0) || 0;
  }

  function browserSupportsVideoRemux(videoInfo) {
    if (!videoInfo || !videoInfo.mimeCodecs) return false;
    if (isAppleSafari) {
      return videoInfo.codec === "h264" || videoInfo.codec === "hevc";
    }
    if (window.MediaSource && typeof MediaSource.isTypeSupported === "function") {
      if (MediaSource.isTypeSupported(videoInfo.mimeCodecs)) return true;
    }
    var can = videoEl.canPlayType(videoInfo.mimeCodecs);
    return can === "probably" || can === "maybe";
  }

  async function init() {
    var q = parseQuery();
    if (!q.id) {
      spinnerEl.textContent = "Missing media id.";
      return;
    }
    pState.id = q.id;
    bindControls();
    pokeActivity();

    try {
      var results = await Promise.all([
        apiFetch("/api/v1/stream/info?id=" + encodeURIComponent(q.id)),
        apiFetch("/api/v1/item?key=" + encodeURIComponent("/local/metadata/" + q.id)).catch(function () { return null; })
      ]);
      pState.info = results[0];
      pState.media = results[1];
      pState.ticket = pState.info.ticket || "";
      pState.durationSec = pState.info.duration || ((pState.media && pState.media.duration) ? pState.media.duration / 1000 : 0);

      renderMetadataHeader();
      populateTracks();
      loadNextEpisodeIfShow();

      var initialStart = 0;
      if (q.start >= 0) {
        initialStart = q.start;
      } else if (pState.media && pState.media.viewOffset > 0 && pState.media.progressPct < 95) {
        initialStart = Math.floor(pState.media.viewOffset / 1000);
      }

      if (pState.info.video && !browserSupportsVideoRemux(pState.info.video)) {
        pState.quality = "1080";
        qualSel.value = "1080";
      }

      await startStreamAt(initialStart);

      pState.timelineTimer = setInterval(function () {
        if (!videoEl.paused && !videoEl.ended) {
          reportTimeline("playing");
        }
      }, 10000);
    } catch (err) {
      spinnerEl.textContent = "Playback error: " + err.message;
      showToast(err.message, "error");
    }
  }

  function renderMetadataHeader() {
    var m = pState.media;
    var info = pState.info;
    if (m && m.type === "episode" && m.parentTitle) {
      titleEl.textContent = m.parentTitle + " — S" + m.parentIndex + "E" + m.index + " · " + m.title;
      document.title = m.parentTitle + " S" + m.parentIndex + "E" + m.index + " — Prism";
    } else {
      var t = (m && m.title) || (info && info.title) || "Prism Player";
      titleEl.textContent = t;
      document.title = t + " — Prism";
    }
    var bits = [];
    if (info && info.container) bits.push(info.container.toUpperCase());
    if (info && info.video) {
      if (info.video.width && info.video.height) bits.push(info.video.width + "×" + info.video.height);
      if (info.video.codec) bits.push(info.video.codec.toUpperCase());
      if (info.video.hdr) bits.push("HDR");
    }
    subEl.textContent = bits.join(" · ");
  }

  function populateTracks() {
    var info = pState.info;
    // Audio tracks
    clearNode(audioSel);
    var audios = (info && info.audioTracks) || [];
    var defAudio = 0;
    for (var i = 0; i < audios.length; i++) {
      if (audios[i].default) {
        defAudio = audios[i].ordinal;
        break;
      }
    }
    pState.audioOrd = defAudio;
    if (audios.length > 1) {
      for (var a = 0; a < audios.length; a++) {
        audioSel.appendChild(el("option", { value: String(audios[a].ordinal), text: "Audio: " + audios[a].label }));
      }
      audioSel.value = String(defAudio);
      audioSel.classList.remove("hidden");
    } else {
      audioSel.classList.add("hidden");
    }

    // Subtitles
    clearNode(subsSel);
    subsSel.appendChild(el("option", { value: "off", text: "Subtitles: Off" }));
    var subs = (info && info.subtitles) || [];
    var defaultSubId = "off";
    for (var s = 0; s < subs.length; s++) {
      subsSel.appendChild(el("option", { value: subs[s].id, text: "CC: " + subs[s].label }));
      if (subs[s].default && defaultSubId === "off") {
        defaultSubId = subs[s].id;
      }
    }
    subsSel.value = defaultSubId;
    if (defaultSubId !== "off") {
      selectSubtitleTrack(defaultSubId);
    }

    // Chapters
    clearNode(chapSel);
    var chaps = (info && info.chapters) || [];
    if (chaps.length > 1) {
      chapSel.appendChild(el("option", { value: "", text: "Chapters (" + chaps.length + ")" }));
      for (var c = 0; c < chaps.length; c++) {
        chapSel.appendChild(el("option", {
          value: String(chaps[c].start),
          text: fmtClock(chaps[c].start) + " · " + chaps[c].title
        }));
      }
      chapSel.classList.remove("hidden");
    } else {
      chapSel.classList.add("hidden");
    }
  }

  async function loadNextEpisodeIfShow() {
    var m = pState.media;
    if (!m || m.type !== "episode" || !m.parentTitle) return;
    try {
      var res = await apiFetch("/api/v1/episodes?show=" + encodeURIComponent(m.parentTitle) + "&season=" + encodeURIComponent(m.parentIndex));
      var eps = (res && res.items) || [];
      for (var i = 0; i < eps.length; i++) {
        if (eps[i].key === m.key && i + 1 < eps.length) {
          pState.nextEpisode = eps[i + 1];
          nextEpBtn.classList.remove("hidden");
          nextEpBtn.addEventListener("click", function () {
            goToEpisode(pState.nextEpisode);
          });
          break;
        }
      }
    } catch (_) {
      // Optional enhancement
    }
  }

  function goToEpisode(ep) {
    if (!ep) return;
    var nid = ep.id || idFromKey(ep.key);
    if (!nid) return;
    reportTimeline("stopped");
    cleanupMSE();
    cleanupHLS();
    window.location.href = "/player?id=" + encodeURIComponent(nid);
  }

  function makeStreamSid() {
    return "ps" + Date.now().toString(36) + Math.random().toString(36).slice(2, 10);
  }

  function estimatedMediaBytesPerSec() {
    if (pState.mse && pState.mse.active && pState.mse.appendedMediaSec > 1.5 && pState.mse.appendedBytesTotal > 0) {
      return pState.mse.appendedBytesTotal / pState.mse.appendedMediaSec;
    }
    if (pState.quality !== "remux") {
      var qh = parseInt(pState.quality, 10) || 1080;
      if (qh <= 480) return 250000;
      if (qh <= 720) return 562500;
      return 1000000;
    }
    if (pState.info && pState.info.bitrateBps > 0) {
      return pState.info.bitrateBps / 8;
    }
    var dur = totalDuration();
    if (pState.info && pState.info.size > 0 && dur > 0) {
      return pState.info.size / dur;
    }
    return 1500000;
  }

  function recordRateBytes(nBytes) {
    if (!(nBytes > 0)) return;
    var now = performance.now();
    pState.totalDownloadedBytes += nBytes;
    pState.rateSamples.push({ t: now, bytes: nBytes });
    var cutoff = now - 3000;
    while (pState.rateSamples.length > 0 && pState.rateSamples[0].t < cutoff) {
      pState.rateSamples.shift();
    }
    var sum = 0;
    for (var i = 0; i < pState.rateSamples.length; i++) sum += pState.rateSamples[i].bytes;
    var spanSec = pState.rateSamples.length > 1 ? Math.max(0.25, (now - pState.rateSamples[0].t) / 1000) : 0.35;
    var instBps = (sum * 8) / spanSec;
    pState.smoothedRateBps = pState.smoothedRateBps > 0 ? (pState.smoothedRateBps * 0.45 + instBps * 0.55) : instBps;
  }

  function currentFillRateBps() {
    var now = performance.now();
    var cutoff = now - 2500;
    while (pState.rateSamples.length > 0 && pState.rateSamples[0].t < cutoff) {
      pState.rateSamples.shift();
    }
    if (!pState.rateSamples.length) {
      pState.smoothedRateBps *= 0.5;
      if (pState.smoothedRateBps < 40000) pState.smoothedRateBps = 0;
    }
    return pState.smoothedRateBps;
  }

  function resetStreamTelemetry() {
    pState.rateSamples = [];
    pState.smoothedRateBps = 0;
    pState.totalDownloadedBytes = 0;
    pState.prevRawBufEnd = 0;
    pState.serverStats = null;
  }

  function getBufferedAheadInfo() {
    var vt = isFinite(videoEl.currentTime) ? Math.max(0, videoEl.currentTime) : 0;
    var sbAheadSec = 0;
    var rawEnd = vt;
    var b = videoEl.buffered;
    if (b && b.length > 0) {
      var matched = false;
      for (var i = 0; i < b.length; i++) {
        var s = b.start(i), e = b.end(i);
        if (vt + 0.3 >= s && vt <= e + 0.5) {
          sbAheadSec = Math.max(0, e - vt);
          rawEnd = e;
          matched = true;
          break;
        }
      }
      if (!matched) {
        rawEnd = b.end(b.length - 1);
        if (rawEnd > vt) sbAheadSec = rawEnd - vt;
      }
    }
    var bpsBytes = Math.max(64000, estimatedMediaBytesPerSec());
    var sbAheadBytes = sbAheadSec * bpsBytes;
    var sbTotalBytes = sbAheadBytes;
    if (pState.mse && pState.mse.active && pState.mse.appendLog && pState.mse.appendLog.length > 0) {
      var sum = 0;
      for (var li = 0; li < pState.mse.appendLog.length; li++) sum += pState.mse.appendLog[li].bytes;
      sbTotalBytes = Math.max(sum, sbAheadBytes);
      if (b && b.length > 0) {
        var span = Math.max(0.5, b.end(b.length - 1) - b.start(0));
        var aheadFrac = Math.max(0, Math.min(1, sbAheadSec / span));
        sbAheadBytes = Math.max(sbAheadBytes, sum * aheadFrac);
      }
    }
    var queueBytes = (pState.mse && pState.mse.active) ? pState.mse.queuedBytes : 0;
    var queueSec = queueBytes / bpsBytes;
    return {
      sbAheadSec: sbAheadSec,
      sbAheadBytes: sbAheadBytes,
      sbTotalBytes: sbTotalBytes,
      queueBytes: queueBytes,
      queueSec: queueSec,
      totalAheadSec: sbAheadSec + queueSec,
      totalAheadBytes: sbAheadBytes + queueBytes,
      rawEnd: rawEnd,
      bpsBytes: bpsBytes
    };
  }

  function tryJumpBufferedGap(v, maxEdgeDist) {
    var b = v && v.buffered;
    if (!b || b.length === 0 || !isFinite(v.currentTime)) return false;
    var vt = v.currentTime;
    if (vt < b.start(0) && (b.start(0) - vt) <= 1.5 && (b.end(0) - b.start(0)) >= 0.2) {
      try { v.currentTime = b.start(0) + 0.02; return true; } catch (_) { return false; }
    }
    var edge = maxEdgeDist !== undefined ? maxEdgeDist : 0.35;
    for (var i = 0; i < b.length - 1; i++) {
      var curEnd = b.end(i);
      var nextStart = b.start(i + 1);
      var nextEnd = b.end(i + 1);
      if (vt >= curEnd - edge && vt < nextStart && (nextStart - vt) <= 1.5 && (nextEnd - nextStart) >= 0.2) {
        try { v.currentTime = nextStart + 0.02; return true; } catch (_) { return false; }
      }
    }
    return false;
  }

  function clearWaitOverlay() {
    if (pState.waitOverlayTimer) {
      clearTimeout(pState.waitOverlayTimer);
      pState.waitOverlayTimer = null;
    }
    pState.isBufferingWait = false;
    pState.waitStartMediaTime = -1;
  }

  function ascii4(u8, off) {
    return String.fromCharCode(u8[off], u8[off + 1], u8[off + 2], u8[off + 3]);
  }

  function hex2(n) {
    return (n & 0xff).toString(16).padStart(2, "0");
  }

  function inspectMP4InitCodecs(u8, fallbackVideoMime) {
    var view = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
    var pos = 0;
    var moovStart = -1, moovEnd = -1;
    while (pos + 8 <= u8.byteLength) {
      var size = view.getUint32(pos);
      var type = ascii4(u8, pos + 4);
      var hdr = 8;
      if (size === 1) {
        if (pos + 16 > u8.byteLength) return { ready: false };
        size = Number(view.getBigUint64(pos + 8));
        hdr = 16;
      } else if (size === 0) {
        return { ready: true, mime: "" };
      }
      if (size < hdr) return { ready: true, mime: "" };
      if (type === "moov") {
        if (pos + size > u8.byteLength) {
          return u8.byteLength < 2 * 1024 * 1024 ? { ready: false } : { ready: true, mime: "" };
        }
        moovStart = pos + hdr;
        moovEnd = pos + size;
        break;
      }
      if (type === "moof" || type === "mdat") break;
      if (pos + size > u8.byteLength) {
        return u8.byteLength < 512 * 1024 ? { ready: false } : { ready: true, mime: "" };
      }
      pos += size;
    }
    if (moovStart < 0) {
      return u8.byteLength < 256 * 1024 ? { ready: false } : { ready: true, mime: "" };
    }

    var videoCodec = "";
    var audioCodec = "";
    var fbToken = "";
    if (fallbackVideoMime) {
      var m = /codecs="([^",]+)/.exec(fallbackVideoMime);
      if (m) fbToken = m[1].trim();
    }

    function scanBoxes(start, end) {
      var p = start;
      while (p + 8 <= end) {
        var sz = view.getUint32(p);
        var tp = ascii4(u8, p + 4);
        var hd = 8;
        if (sz === 1) {
          if (p + 16 > end) break;
          sz = Number(view.getBigUint64(p + 8));
          hd = 16;
        } else if (sz === 0) {
          sz = end - p;
        }
        if (sz < hd || p + sz > end) break;
        var boxEnd = p + sz;
        if (tp === "trak" || tp === "mdia" || tp === "minf" || tp === "stbl") {
          scanBoxes(p + hd, boxEnd);
        } else if (tp === "stsd" && p + hd + 8 <= boxEnd) {
          scanSampleEntries(p + hd + 8, boxEnd);
        }
        p = boxEnd;
      }
    }

    function scanSampleEntries(start, end) {
      var p = start;
      while (p + 8 <= end) {
        var sz = view.getUint32(p);
        var tp = ascii4(u8, p + 4);
        if (sz < 16 || p + sz > end) break;
        var entryEnd = p + sz;
        if (tp === "avc1" || tp === "avc3") {
          var cp = p + 86;
          while (cp + 8 <= entryEnd) {
            var csz = view.getUint32(cp);
            var ctp = ascii4(u8, cp + 4);
            if (csz < 8 || cp + csz > entryEnd) break;
            if (ctp === "avcC" && csz >= 12) {
              videoCodec = tp + "." + hex2(u8[cp + 9]) + hex2(u8[cp + 10]) + hex2(u8[cp + 11]);
              break;
            }
            cp += csz;
          }
          if (!videoCodec) videoCodec = "avc1.640028";
        } else if (tp === "hvc1" || tp === "hev1" || tp === "dvh1" || tp === "dvhe") {
          if (fbToken && (fbToken.indexOf("hvc1") === 0 || fbToken.indexOf("hev1") === 0 || fbToken.indexOf("dvh1") === 0)) {
            videoCodec = tp + fbToken.slice(4);
          } else {
            videoCodec = tp + ".1.6.L120.90";
          }
        } else if (tp === "av01") {
          videoCodec = (fbToken && fbToken.indexOf("av01") === 0) ? fbToken : "av01.0.08M.08";
        } else if (tp === "vp09") {
          videoCodec = (fbToken && fbToken.indexOf("vp09") === 0) ? fbToken : "vp09.00.41.08";
        } else if (tp === "mp4a") {
          audioCodec = "mp4a.40.2";
        }
        p = entryEnd;
      }
    }

    scanBoxes(moovStart, moovEnd);
    if (!videoCodec) return { ready: true, mime: "" };
    var list = audioCodec ? (videoCodec + "," + audioCodec) : videoCodec;
    return { ready: true, mime: 'video/mp4; codecs="' + list + '"' };
  }

  function concatChunks(chunks, totalLen) {
    var out = new Uint8Array(totalLen);
    var off = 0;
    for (var i = 0; i < chunks.length; i++) {
      out.set(chunks[i], off);
      off += chunks[i].byteLength;
    }
    return out;
  }

  function cleanupMSE() {
    if (!pState.mse) return;
    var cur = pState.mse;
    pState.mse = null;
    cur.active = false;
    cur.aborted = true;
    try { cur.abortCtrl.abort(); } catch (_) {}
    if (cur.pumpTimer) clearInterval(cur.pumpTimer);
    if (cur.objectUrl) {
      try { URL.revokeObjectURL(cur.objectUrl); } catch (_) {}
    }
  }

  function runMSEReaderLoop(state, reader, seq) {
    var lastReadAt = Date.now();
    (async function () {
      while (!state.aborted && seq === pState.seekSeq && !state.fetchEOF) {
        var preset = BUFFER_PRESETS[pState.bufferTargetSec] || BUFFER_PRESETS[90];
        var bInfo = getBufferedAheadInfo();
        if (bInfo.totalAheadSec >= preset.sec || bInfo.totalAheadBytes >= preset.capBytes) {
          var needKeepalive = (Date.now() - lastReadAt > 15000) && (bInfo.totalAheadBytes < preset.capBytes + 32 * 1024 * 1024);
          if (!needKeepalive) {
            await new Promise(function (r) { setTimeout(r, 220); });
            continue;
          }
        }
        var step;
        try {
          step = await reader.read();
        } catch (_) {
          if (!state.aborted && seq === pState.seekSeq) {
            state.readError = true;
            state.readerDone = true;
            pumpMSE(state);
          }
          break;
        }
        if (state.aborted || seq !== pState.seekSeq) return;
        lastReadAt = Date.now();
        if (step.done) {
          state.readerDone = true;
          pumpMSE(state);
          break;
        }
        if (step.value && step.value.byteLength > 0) {
          recordRateBytes(step.value.byteLength);
          state.queue.push(step.value);
          state.queuedBytes += step.value.byteLength;
          pumpMSE(state);
        }
      }
    })();
  }

  async function continueMSEPipe(state) {
    if (!state || !state.active || state.aborted || state.continuing || !state.useMediaTime) return;
    var seq = state.seq;
    var attempt = ++state.contTries;
    state.continuing = true;
    state.readerDone = false;
    state.readError = false;
    state.streamDropped = false;

    var delayMs = attempt <= 1 ? 0 : Math.min(4000, 500 * Math.pow(2, attempt - 2));
    if (delayMs > 0) {
      await new Promise(function (r) { setTimeout(r, delayMs); });
      if (state.aborted || seq !== pState.seekSeq) return;
    }

    await refreshTicketIfNeeded();
    if (state.aborted || seq !== pState.seekSeq) return;

    var vt = isFinite(videoEl.currentTime) ? Math.max(0, videoEl.currentTime) : 0;
    var b = videoEl.buffered;
    var localEnd = (b && b.length > 0) ? b.end(b.length - 1) : state.lastBufferedEnd;
    var resumeSec = Math.max(0, localEnd - 4.0);
    if (vt > 0 && localEnd - vt > 6.0) {
      resumeSec = Math.max(vt + 1.0, resumeSec);
    }
    state.lastSpliceSec = localEnd;

    var newSid = makeStreamSid();
    var url = buildPipeStreamURL(resumeSec, state.mode, state.reqHeight, newSid, true);
    var resp;
    try {
      resp = await fetch(url, { credentials: "same-origin", signal: state.abortCtrl.signal });
    } catch (_) {
      if (state.aborted || seq !== pState.seekSeq) return;
      state.continuing = false;
      state.readError = true;
      state.readerDone = true;
      pumpMSE(state);
      return;
    }
    if (state.aborted || seq !== pState.seekSeq) return;
    if (!resp.ok || !resp.body || resp.headers.get("X-Stream-Timebase") !== "copy") {
      state.continuing = false;
      state.readError = true;
      state.readerDone = true;
      pumpMSE(state);
      return;
    }

    var reader = resp.body.getReader();
    var initChunks = [];
    var initLen = 0;
    var ready = false;
    var fallbackVideoMime = state.mode === "transcode"
      ? 'video/mp4; codecs="avc1.640028"'
      : ((pState.info && pState.info.video && pState.info.video.mimeCodecs) || 'video/mp4; codecs="avc1.640028"');

    while (!state.aborted && seq === pState.seekSeq) {
      var step;
      try {
        step = await reader.read();
      } catch (_) {
        if (state.aborted || seq !== pState.seekSeq) return;
        state.continuing = false;
        state.readError = true;
        state.readerDone = true;
        pumpMSE(state);
        return;
      }
      if (step.done) break;
      if (step.value && step.value.byteLength > 0) {
        recordRateBytes(step.value.byteLength);
        initChunks.push(step.value);
        initLen += step.value.byteLength;
        var joined = initChunks.length === 1 ? initChunks[0] : concatChunks(initChunks, initLen);
        var check = inspectMP4InitCodecs(joined, fallbackVideoMime);
        if (check.ready && check.mime) {
          initChunks.length = 0;
          initChunks.push(joined);
          ready = true;
          break;
        }
      }
    }

    if (state.aborted || seq !== pState.seekSeq) return;
    if (!ready) {
      state.continuing = false;
      state.readError = true;
      state.readerDone = true;
      pumpMSE(state);
      return;
    }

    pState.activeStreamSid = newSid;
    state.sid = newSid;
    state.pendingAbort = true;
    state.continuing = false;
    for (var i = 0; i < initChunks.length; i++) {
      state.queue.push(initChunks[i]);
      state.queuedBytes += initChunks[i].byteLength;
    }
    pumpMSE(state);
    runMSEReaderLoop(state, reader, seq);
  }

  function pumpMSE(state) {
    if (!state || !state.active || state.aborted || !state.sb) return;
    var ms = state.ms;
    var sb = state.sb;
    if (ms.readyState !== "open" || sb.updating) return;

    var vt = isFinite(videoEl.currentTime) ? Math.max(0, videoEl.currentTime) : 0;
    if (videoEl.buffered && videoEl.buffered.length > 0) {
      var bStart = videoEl.buffered.start(0);
      var keepBehind = state.quotaHit ? SB_MIN_KEEP_BEHIND_SEC : SB_KEEP_BEHIND_SEC;
      var evictTo = vt - keepBehind;
      var canEvictAgain = state.lastEvictStart < 0 ||
        Math.abs(bStart - state.lastEvictStart) > 0.5 ||
        evictTo >= state.lastEvictTo + 8;
      if (evictTo > bStart + 6 && canEvictAgain) {
        state.lastEvictStart = bStart;
        state.lastEvictTo = evictTo;
        try {
          sb.remove(bStart, evictTo);
          return;
        } catch (_) {}
      }
    }

    if (state.pendingAbort) {
      state.pendingAbort = false;
      try { sb.abort(); } catch (_) {}
      if (sb.updating) return;
    }

    if (!state.queue.length) {
      if (state.readerDone && !state.continuing && ms.readyState === "open" && !sb.updating && !state.endedStream) {
        var b = videoEl.buffered;
        var localEnd = (b && b.length > 0) ? b.end(b.length - 1) : state.lastBufferedEnd;
        var exactEndSec = (state.useMediaTime ? 0 : pState.baseOffsetSec) + localEnd;
        var dur = totalDuration();
        var hitTrueEnd = (dur > 0 && exactEndSec >= dur - 5) ||
          (!state.readError && !(dur > 0)) ||
          (!state.readError && state.contTries > 0 && state.lastSpliceSec >= 0 && localEnd <= state.lastSpliceSec + 1.0) ||
          (!state.readError && pState.lastReconnectPos >= 0 && exactEndSec <= pState.lastReconnectPos + 3 && state.appendedMediaSec < 4);
        if (hitTrueEnd) {
          state.fetchEOF = true;
          state.endedStream = true;
          try { ms.endOfStream(); } catch (_) {}
        } else {
          if (state.useMediaTime && state.contTries < 6 && localEnd > 0.5) {
            if (!videoEl.paused) {
              continueMSEPipe(state);
            }
            return;
          }
          state.streamDropped = true;
          var ahead = getBufferedAheadInfo();
          if (!videoEl.paused && (ahead.sbAheadSec <= 2.5 || pState.isBufferingWait) && !state.reconnecting) {
            if (pState.mseReconnectTries < 5) {
              state.reconnecting = true;
              scheduleStreamReconnect(Math.max(0, currentMediaTime()), true);
            } else if (!state.endedStream) {
              state.endedStream = true;
              spinnerEl.textContent = "Connection interrupted — press Play or scrub to resume.";
              spinnerEl.classList.remove("hidden");
            }
          }
        }
      }
      return;
    }

    var info = getBufferedAheadInfo();
    if (state.quotaHit && info.sbAheadSec > 12) return;
    if (info.sbAheadSec >= SB_MAX_AHEAD_SEC ||
        (info.sbAheadSec >= 12 && (info.sbAheadBytes >= SB_MAX_AHEAD_BYTES || info.sbTotalBytes >= SB_MAX_AHEAD_BYTES + 24 * 1024 * 1024))) {
      return;
    }

    var chunk;
    if (state.queue.length === 1 || state.queue[0].byteLength >= SB_APPEND_BATCH_BYTES) {
      chunk = state.queue.shift();
      state.queuedBytes -= chunk.byteLength;
    } else {
      var parts = [];
      var total = 0;
      while (state.queue.length > 0 && (total === 0 || total + state.queue[0].byteLength <= SB_APPEND_BATCH_BYTES)) {
        var c = state.queue.shift();
        parts.push(c);
        total += c.byteLength;
      }
      state.queuedBytes -= total;
      chunk = parts.length === 1 ? parts[0] : concatChunks(parts, total);
    }

    try {
      state.lastAttemptLen = chunk.byteLength;
      sb.appendBuffer(chunk);
      state.quotaHit = false;
    } catch (err) {
      state.queue.unshift(chunk);
      state.queuedBytes += chunk.byteLength;
      state.lastAttemptLen = 0;
      if (err && (err.name === "QuotaExceededError" || err.code === 22)) {
        state.quotaHit = true;
        if (videoEl.buffered && videoEl.buffered.length > 0) {
          var qStart = videoEl.buffered.start(0);
          var qEnd = videoEl.buffered.end(videoEl.buffered.length - 1);
          if (vt - qStart > SB_MIN_KEEP_BEHIND_SEC + 2) {
            try { sb.remove(qStart, vt - SB_MIN_KEEP_BEHIND_SEC); } catch (_) {}
          } else if (qEnd - vt > 28) {
            try { sb.remove(Math.max(vt + 18, qEnd - 15), qEnd + 1); } catch (_) {}
          }
        }
      }
    }
  }

  function buildPipeStreamURL(startSec, mode, reqHeight, sid, copyTS) {
    var u = "/api/v1/stream?id=" + encodeURIComponent(pState.id) +
      "&ticket=" + encodeURIComponent(pState.ticket) +
      "&start=" + encodeURIComponent(startSec.toFixed(2)) +
      "&mode=" + encodeURIComponent(mode) +
      "&audio=" + encodeURIComponent(pState.audioOrd);
    if (reqHeight > 0) u += "&height=" + encodeURIComponent(reqHeight);
    if (sid) u += "&sid=" + encodeURIComponent(sid);
    if (copyTS) u += "&ts=copy";
    return u;
  }

  async function startMSEPipe(startSec, mode, reqHeight, seq) {
    cleanupMSE();
    resetStreamTelemetry();
    var sid = makeStreamSid();
    pState.activeStreamSid = sid;
    var streamURL = buildPipeStreamURL(startSec, mode, reqHeight, sid, true);

    var abortCtrl = new AbortController();
    var ms = new MediaSource();
    var objectUrl = URL.createObjectURL(ms);
    var state = {
      active: true,
      aborted: false,
      seq: seq,
      sid: sid,
      mode: mode,
      reqHeight: reqHeight,
      ms: ms,
      sb: null,
      objectUrl: objectUrl,
      abortCtrl: abortCtrl,
      useMediaTime: false,
      targetStartSec: Math.max(0, startSec || 0),
      firstMediaSec: -1,
      lastBufferedEnd: 0,
      queue: [],
      queuedBytes: 0,
      appendLog: [],
      appendedBytesTotal: 0,
      appendedMediaSec: 0,
      lastAttemptLen: 0,
      lastEvictStart: -1,
      lastEvictTo: -1,
      pendingAbort: false,
      continuing: false,
      contTries: 0,
      lastSpliceSec: -1,
      snappedStart: false,
      decodedFirstFrame: false,
      quotaHit: false,
      fetchEOF: false,
      readerDone: false,
      readError: false,
      streamDropped: false,
      reconnecting: false,
      endedStream: false,
      pumpTimer: null
    };
    pState.mse = state;
    modeBadgeEl.textContent = mode === "remux"
      ? ("Direct Stream · " + pState.bufferTargetSec + "s Buffer")
      : ("Live Transcode · " + (reqHeight || 1080) + "p");

    function fallbackProgressive() {
      if (state.aborted || seq !== pState.seekSeq) return;
      cleanupMSE();
      pState.baseOffsetSec = Math.max(0, startSec || 0);
      var fbSid = makeStreamSid();
      pState.activeStreamSid = fbSid;
      modeBadgeEl.textContent = mode === "remux" ? "Direct Stream · MKV Remux" : ("Live Transcode · " + (reqHeight || 1080) + "p");
      videoEl.src = buildPipeStreamURL(startSec, mode, reqHeight, fbSid, false);
      videoEl.load();
      safePlay();
    }

    var openPromise = new Promise(function (resolve) {
      ms.addEventListener("sourceopen", function () { resolve(true); }, { once: true });
    });
    videoEl.src = objectUrl;
    videoEl.load();

    var resp;
    try {
      resp = await fetch(streamURL, { credentials: "same-origin", signal: abortCtrl.signal });
    } catch (_) {
      if (state.aborted || seq !== pState.seekSeq) return;
      fallbackProgressive();
      return;
    }
    if (state.aborted || seq !== pState.seekSeq) return;
    if (!resp.ok || !resp.body) {
      fallbackProgressive();
      return;
    }
    if (resp.headers.get("X-Stream-Timebase") === "copy") {
      state.useMediaTime = true;
      pState.baseOffsetSec = 0;
    }

    var reader = resp.body.getReader();
    var initChunks = [];
    var initLen = 0;
    var resolvedMime = "";
    var fallbackVideoMime = mode === "transcode"
      ? 'video/mp4; codecs="avc1.640028"'
      : ((pState.info && pState.info.video && pState.info.video.mimeCodecs) || 'video/mp4; codecs="avc1.640028"');

    while (!state.aborted && seq === pState.seekSeq) {
      var step;
      try {
        step = await reader.read();
      } catch (_) {
        if (!state.aborted) fallbackProgressive();
        return;
      }
      if (step.done) {
        state.fetchEOF = true;
        break;
      }
      if (step.value && step.value.byteLength > 0) {
        recordRateBytes(step.value.byteLength);
        initChunks.push(step.value);
        initLen += step.value.byteLength;
        var joined = initChunks.length === 1 ? initChunks[0] : concatChunks(initChunks, initLen);
        var check = inspectMP4InitCodecs(joined, fallbackVideoMime);
        if (check.ready) {
          resolvedMime = check.mime;
          initChunks.length = 0;
          initChunks.push(joined);
          break;
        }
      }
    }

    if (state.aborted || seq !== pState.seekSeq) return;
    if (!resolvedMime || !MediaSource.isTypeSupported(resolvedMime)) {
      fallbackProgressive();
      return;
    }

    await openPromise;
    if (state.aborted || seq !== pState.seekSeq || ms.readyState !== "open") return;

    var sb;
    try {
      sb = ms.addSourceBuffer(resolvedMime);
    } catch (_) {
      fallbackProgressive();
      return;
    }
    state.sb = sb;

    sb.addEventListener("error", function () {
      if (!state.decodedFirstFrame && !state.aborted) {
        fallbackProgressive();
      }
    });

    sb.addEventListener("updateend", function () {
      if (state.aborted) return;
      var b = videoEl.buffered;
      var hasBuf = !!(b && b.length > 0);
      var b0 = hasBuf ? b.start(0) : 0;
      var endSec = hasBuf ? b.end(b.length - 1) : state.lastBufferedEnd;
      if (state.lastAttemptLen > 0) {
        state.appendedBytesTotal += state.lastAttemptLen;
        state.appendLog.push({ bytes: state.lastAttemptLen, endSec: endSec });
        state.lastAttemptLen = 0;
      }
      if (hasBuf) {
        while (state.appendLog.length > 0 && state.appendLog[0].endSec <= b0 + 0.05) {
          state.appendLog.shift();
        }
        if (state.firstMediaSec < 0) state.firstMediaSec = b0;
        if (endSec > state.lastBufferedEnd) state.lastBufferedEnd = endSec;
        var span = endSec - state.firstMediaSec;
        if (span > state.appendedMediaSec) state.appendedMediaSec = span;
        if (!state.snappedStart) {
          var snapTo = b0;
          var readyToSnap = true;
          if (state.useMediaTime && state.targetStartSec > b0 + 0.05) {
            if (endSec >= state.targetStartSec || state.readerDone || (endSec - b0) > 12) {
              snapTo = Math.max(b0, Math.min(Math.max(b0, endSec - 0.1), state.targetStartSec));
            } else {
              readyToSnap = false;
            }
          }
          if (readyToSnap) {
            state.snappedStart = true;
            if (snapTo > 0.02 && Math.abs(videoEl.currentTime - snapTo) > 0.05) {
              try { videoEl.currentTime = snapTo; } catch (_) {}
            }
            safePlay();
          }
        }
      }
      pumpMSE(state);
    });

    for (var i = 0; i < initChunks.length; i++) {
      state.queue.push(initChunks[i]);
      state.queuedBytes += initChunks[i].byteLength;
    }
    pumpMSE(state);
    state.pumpTimer = setInterval(function () { pumpMSE(state); }, 350);

    runMSEReaderLoop(state, reader, seq);
  }

  async function cleanupHLS() {
    if (!pState.hlsSessionId) return;
    var sid = pState.hlsSessionId;
    pState.hlsSessionId = "";
    try {
      await fetch("/api/v1/stream/hls?sid=" + encodeURIComponent(sid) + "&ticket=" + encodeURIComponent(pState.ticket), {
        method: "DELETE",
        keepalive: true
      });
    } catch (_) {}
  }

  async function startStreamAt(startSec) {
    if (pState.reconnectTimer) {
      clearTimeout(pState.reconnectTimer);
      pState.reconnectTimer = null;
    }
    clearWaitOverlay();
    var seq = ++pState.seekSeq;
    pState.wantAutoPlay = true;
    pState.sessionDecodedFrames = false;
    spinnerEl.classList.remove("hidden");
    spinnerEl.textContent = "Buffering stream…";
    startSec = Math.max(0, startSec || 0);

    var info = pState.info;
    var wantRemux = pState.quality === "remux";
    var reqHeight = wantRemux ? 0 : (parseInt(pState.quality, 10) || 1080);
    var mode = wantRemux ? "remux" : "transcode";

    // Case 1: Native MP4/WebM Direct Play (or unmounted rclone fallback)
    var canDirectRaw = wantRemux && (info.directPlayable || !info.canStream) &&
      (pState.audioOrd === 0 || (info.audioTracks && info.audioTracks.length <= 1));

    if (canDirectRaw) {
      cleanupMSE();
      await cleanupHLS();
      resetStreamTelemetry();
      pState.activeStreamSid = "";
      pState.isDirectRaw = true;
      pState.baseOffsetSec = 0;
      modeBadgeEl.textContent = "Direct Play · Original";
      videoEl.src = "/api/v1/stream/raw?id=" + encodeURIComponent(pState.id) + "&ticket=" + encodeURIComponent(pState.ticket);
      videoEl.load();
      if (startSec > 1) {
        var onMeta = function () {
          videoEl.removeEventListener("loadedmetadata", onMeta);
          try { videoEl.currentTime = startSec; } catch (_) {}
        };
        videoEl.addEventListener("loadedmetadata", onMeta);
      }
      safePlay();
      return;
    }

    pState.isDirectRaw = false;
    pState.baseOffsetSec = startSec;

    // Case 2: Safari / iOS fMP4 HLS session
    if (isAppleSafari) {
      cleanupMSE();
      resetStreamTelemetry();
      var prev = pState.hlsSessionId;
      pState.hlsSessionId = "";
      pState.activeStreamSid = "";
      var hlsRes = await apiFetch("/api/v1/stream/hls", {
        method: "POST",
        json: {
          id: pState.id,
          ticket: pState.ticket,
          start: startSec,
          mode: mode,
          height: reqHeight,
          audio: pState.audioOrd,
          prevSession: prev
        }
      });
      if (seq !== pState.seekSeq) return;
      pState.hlsSessionId = hlsRes.sessionId;
      pState.activeStreamSid = hlsRes.sessionId;
      modeBadgeEl.textContent = hlsRes.mode === "remux" ? "Direct Stream · HLS Remux" : ("Live Transcode · " + (reqHeight || 1080) + "p");
      videoEl.src = hlsRes.playlistUrl;
      videoEl.load();
      safePlay();
      return;
    }

    // Case 3: High-Capacity MSE fMP4 pipe (Chrome / Firefox / Edge), with progressive fallback
    await cleanupHLS();
    if (seq !== pState.seekSeq) return;
    if (window.MediaSource && typeof MediaSource.isTypeSupported === "function") {
      await startMSEPipe(startSec, mode, reqHeight, seq);
      return;
    }
    cleanupMSE();
    resetStreamTelemetry();
    var sid = makeStreamSid();
    pState.activeStreamSid = sid;
    modeBadgeEl.textContent = mode === "remux" ? "Direct Stream · MKV Remux" : ("Live Transcode · " + (reqHeight || 1080) + "p");
    videoEl.src = buildPipeStreamURL(startSec, mode, reqHeight, sid);
    videoEl.load();
    safePlay();
  }

  function safePlay() {
    var p = videoEl.play();
    if (p && typeof p.then === "function") {
      p.then(function () {
        pState.wantAutoPlay = false;
        if (unmuteBtn) unmuteBtn.classList.add("hidden");
      }).catch(function (err) {
        if (err && err.name === "AbortError") {
          return;
        }
        // Never force-mute when autoplay policy requires a gesture; stay unmuted
        // on the first frame with a centered Play button.
        pState.wantAutoPlay = false;
        spinnerEl.classList.add("hidden");
        playBtn.textContent = "▶ Play";
        if (err && err.name === "NotAllowedError" && unmuteBtn) {
          unmuteBtn.classList.remove("hidden");
        }
        pokeActivity();
      });
    }
  }

  async function seekTo(targetSec) {
    pState.mseReconnectTries = 0;
    pState.netErrorRetries = 0;
    pState.lastReconnectPos = -1;
    var dur = totalDuration();
    if (dur > 0) {
      targetSec = Math.max(0, Math.min(dur - 1, targetSec));
    } else {
      targetSec = Math.max(0, targetSec);
    }
    if (pState.isDirectRaw) {
      videoEl.currentTime = targetSec;
      return;
    }
    var rel = targetSec - pState.baseOffsetSec;
    if (rel >= 0 && videoEl.buffered) {
      for (var i = 0; i < videoEl.buffered.length; i++) {
        if (rel >= videoEl.buffered.start(i) && rel + 1.0 <= videoEl.buffered.end(i)) {
          videoEl.currentTime = rel;
          renderActiveSubtitleCue();
          return;
        }
      }
    }
    await startStreamAt(targetSec);
  }

  /* ---- Live Buffer & Stream Telemetry HUD ---- */
  function formatRate(bps) {
    if (!(bps > 0)) return "0.0 MB/s (0 Mbps)";
    var mBs = bps / 8 / (1024 * 1024);
    var mbps = bps / 1e6;
    return mBs.toFixed(1) + " MB/s (" + mbps.toFixed(1) + " Mbps)";
  }

  function formatMB(bytes) {
    if (!(bytes > 0)) return "0.0 MB";
    return (bytes / (1024 * 1024)).toFixed(1) + " MB";
  }

  function setBufferTarget(sec) {
    if (!BUFFER_PRESETS[sec]) return;
    pState.bufferTargetSec = sec;
    if (bufSel) bufSel.value = String(sec);
    if (hudPresetsEl) {
      var btns = hudPresetsEl.querySelectorAll("[data-buf]");
      for (var i = 0; i < btns.length; i++) {
        btns[i].classList.toggle("active", parseInt(btns[i].getAttribute("data-buf"), 10) === sec);
      }
    }
    if (pState.mse && pState.mse.active && pState.quality === "remux") {
      modeBadgeEl.textContent = "Direct Stream · " + sec + "s Buffer";
      pumpMSE(pState.mse);
    }
    renderStatsHUD();
  }

  async function pollServerStreamStats() {
    if (!pState.statsVisible || !pState.activeStreamSid) return;
    try {
      var u = "/api/v1/stream/stats?sid=" + encodeURIComponent(pState.activeStreamSid) +
        "&id=" + encodeURIComponent(pState.id) +
        "&ticket=" + encodeURIComponent(pState.ticket);
      var res = await apiFetch(u);
      if (res && res.sessionId === pState.activeStreamSid) {
        pState.serverStats = res;
        renderStatsHUD();
      }
    } catch (_) {}
  }

  function toggleStatsHUD(force) {
    pState.statsVisible = typeof force === "boolean" ? force : !pState.statsVisible;
    if (statsHudEl) statsHudEl.classList.toggle("hidden", !pState.statsVisible);
    if (statsBtn) statsBtn.classList.toggle("active", pState.statsVisible);
    if (pState.serverStatsTimer) {
      clearInterval(pState.serverStatsTimer);
      pState.serverStatsTimer = null;
    }
    if (pState.statsVisible) {
      renderStatsHUD();
      pollServerStreamStats();
      pState.serverStatsTimer = setInterval(pollServerStreamStats, 1500);
    }
  }

  function renderStatsHUD() {
    var info = getBufferedAheadInfo();
    var fillBps = currentFillRateBps();

    if (pState.isBufferingWait && !spinnerEl.classList.contains("hidden")) {
      var rateTxt = fillBps > 80000 ? (" · " + (fillBps / 8 / (1024 * 1024)).toFixed(1) + " MB/s") : "";
      spinnerEl.textContent = "Buffering… " + info.totalAheadSec.toFixed(1) + "s" + rateTxt;
    }

    if (!pState.statsVisible || !statsHudEl) return;

    var targetSec = isAppleSafari && !pState.isDirectRaw ? 180 : pState.bufferTargetSec;
    var aheadSec = info.totalAheadSec;
    var pct = targetSec > 0 ? Math.max(0, Math.min(1000, Math.round((aheadSec / targetSec) * 1000))) : 0;
    hudMeterEl.value = pct;
    hudBufMainEl.textContent = "Buffer Ahead: " + aheadSec.toFixed(1) + "s (" + formatMB(info.totalAheadBytes) + ")";
    hudBufTargetEl.textContent = pState.isDirectRaw
      ? "Native Range"
      : ("Target: " + targetSec + "s (" + Math.min(100, Math.round(pct / 10)) + "%)");

    var eofReached = (pState.mse && pState.mse.active && pState.mse.fetchEOF) || (pState.serverStats && pState.serverStats.eof);
    var stateLabel = "Filling";
    var tone = "";
    if (pState.isBufferingWait) {
      stateLabel = "Rebuffering";
      tone = "warn";
    } else if (eofReached) {
      stateLabel = "Buffered to End";
      tone = "ok";
    } else if (aheadSec >= targetSec * 0.9) {
      stateLabel = "Target Full";
      tone = "ok";
    } else if (aheadSec < 5 && !videoEl.paused) {
      stateLabel = "Low Buffer";
      tone = "warn";
    } else if (fillBps < 50000 && aheadSec >= 10) {
      stateLabel = "Ready";
      tone = "ok";
    }
    hudStateEl.textContent = stateLabel;
    hudStateEl.className = "phud-pill" + (tone ? " " + tone : "");
    hudDotEl.className = "phud-dot" + (tone ? " " + tone : "");

    hudRateEl.textContent = formatRate(fillBps);
    var mediaBps = Math.round(info.bpsBytes * 8);
    var mediaMbps = (mediaBps / 1e6).toFixed(1) + " Mbps media";
    if (fillBps > 80000 && mediaBps > 0) {
      hudRatioEl.textContent = (fillBps / mediaBps).toFixed(1) + "× real-time (" + mediaMbps + ")";
    } else {
      hudRatioEl.textContent = mediaMbps + (pState.totalDownloadedBytes > 0 ? (" · " + formatMB(pState.totalDownloadedBytes) + " dl") : "");
    }

    if (pState.mse && pState.mse.active) {
      hudClientMemEl.textContent = formatMB(info.sbAheadBytes) + " dec + " + formatMB(info.queueBytes) + " RAM";
    } else {
      hudClientMemEl.textContent = formatMB(info.sbAheadBytes) + " (" + info.sbAheadSec.toFixed(1) + "s in player)";
    }

    var ss = pState.serverStats;
    if (ss) {
      var capMB = Math.round((ss.serverBufferCapBytes || (64 * 1024 * 1024)) / (1024 * 1024));
      if (ss.kind === "hls") {
        hudServerMemEl.textContent = (ss.aheadSec || 0).toFixed(0) + "s (" + formatMB(ss.serverBufferedBytes) + ")";
      } else {
        hudServerMemEl.textContent = formatMB(ss.serverBufferedBytes) + " / " + capMB + " MB" + (ss.eof ? " · EOF" : "");
      }
    } else if (pState.isDirectRaw) {
      hudServerMemEl.textContent = "Direct disk / mount Range";
    } else {
      var srvCap = (pState.info && pState.info.serverBufferMB) ? pState.info.serverBufferMB : 64;
      hudServerMemEl.textContent = srvCap + " MB RAM read-ahead";
    }

    var v = pState.info && pState.info.video;
    var engine = (pState.mse && pState.mse.active) ? "MSE" : (isAppleSafari && !pState.isDirectRaw ? "HLS" : (pState.isDirectRaw ? "Direct" : "Pipe"));
    var vRes = (videoEl.videoWidth && videoEl.videoHeight)
      ? (videoEl.videoWidth + "×" + videoEl.videoHeight)
      : (v && v.width ? v.width + "×" + v.height : "");
    var vCodec = pState.quality !== "remux" ? "H.264" : ((v && v.codec) ? v.codec.toUpperCase() : "");
    hudCodecEl.textContent = [engine, pState.quality, vRes, vCodec].filter(Boolean).join(" · ");

    var dropped = 0, totalFrames = 0;
    if (typeof videoEl.getVideoPlaybackQuality === "function") {
      var q = videoEl.getVideoPlaybackQuality();
      dropped = q.droppedVideoFrames || 0;
      totalFrames = q.totalVideoFrames || 0;
    }
    hudFramesEl.textContent = dropped + "/" + totalFrames + " drop · " + pState.stallCount + (pState.stallCount === 1 ? " stall" : " stalls");

    var viaTunnel = !!(pState.info && pState.info.viaTunnel) || /\.joshkerr\.com$/i.test(window.location.hostname);
    if (viaTunnel) {
      hudRouteEl.textContent = (pState.info && pState.info.onSameLan)
        ? "Cloudflare Tunnel (Same LAN Detected)"
        : "Cloudflare Tunnel (WAN Hairpin)";
      if (pState.info && pState.info.lanHandoffUrl) {
        hudLanLinkEl.href = pState.info.lanHandoffUrl;
        hudLanLinkEl.classList.remove("hidden");
      } else if (pState.info && pState.info.lanOrigin) {
        hudLanLinkEl.href = pState.info.lanOrigin + "/player?id=" + encodeURIComponent(pState.id) + "&t=" + Math.floor(currentMediaTime());
        hudLanLinkEl.classList.remove("hidden");
      } else {
        hudLanLinkEl.classList.add("hidden");
      }
    } else {
      hudRouteEl.textContent = "Direct LAN (" + window.location.host + ")";
      hudLanLinkEl.classList.add("hidden");
    }
  }

  /* ---- Subtitles (WebVTT & SRT parser + custom cue overlay) ---- */
  async function selectSubtitleTrack(trackId) {
    pState.subCues = [];
    subCueEl.classList.add("hidden");
    var hasSub = trackId && trackId !== "off";
    subMinusBtn.classList.toggle("hidden", !hasSub);
    subPlusBtn.classList.toggle("hidden", !hasSub);
    if (!hasSub) return;

    try {
      var u = "/api/v1/stream/subs?id=" + encodeURIComponent(pState.id) + "&ticket=" + encodeURIComponent(pState.ticket);
      if (trackId.indexOf("side:") === 0) {
        u += "&sidecar=" + encodeURIComponent(trackId.slice(5));
      } else if (trackId.indexOf("emb:") === 0) {
        u += "&s=" + encodeURIComponent(trackId.slice(4));
      }
      var res = await fetch(u, { credentials: "same-origin" });
      if (!res.ok) throw new Error("HTTP " + res.status);
      var raw = await res.text();
      pState.subCues = parseSubtitleCues(raw);
      renderActiveSubtitleCue();
    } catch (err) {
      showToast("Subtitles unavailable: " + err.message, "error");
    }
  }

  function parseSubtitleCues(text) {
    var lines = String(text || "").replace(/\r\n/g, "\n").replace(/\r/g, "\n").split("\n");
    var cues = [];
    var timeRe = /(\d{1,2}:)?(\d{2}):(\d{2})[.,](\d{3})\s*-->\s*(\d{1,2}:)?(\d{2}):(\d{2})[.,](\d{3})/;
    var i = 0;
    while (i < lines.length) {
      var m = timeRe.exec(lines[i]);
      if (!m) {
        i++;
        continue;
      }
      var sH = m[1] ? parseInt(m[1], 10) : 0;
      var start = sH * 3600 + parseInt(m[2], 10) * 60 + parseInt(m[3], 10) + parseInt(m[4], 10) / 1000;
      var eH = m[5] ? parseInt(m[5], 10) : 0;
      var end = eH * 3600 + parseInt(m[6], 10) * 60 + parseInt(m[7], 10) + parseInt(m[8], 10) / 1000;
      i++;
      var body = [];
      while (i < lines.length && lines[i].trim() !== "") {
        var cleaned = lines[i].replace(/<[^>]+>/g, "").replace(/\{\\[^}]+\}/g, "").trim();
        if (cleaned) body.push(cleaned);
        i++;
      }
      if (body.length > 0 && end > start) {
        cues.push({ start: start, end: end, text: body.join("\n") });
      }
    }
    return cues;
  }

  function renderActiveSubtitleCue() {
    if (!pState.subCues || pState.subCues.length === 0) {
      subCueEl.classList.add("hidden");
      return;
    }
    var t = currentMediaTime() - pState.subOffsetSec;
    var active = "";
    for (var i = 0; i < pState.subCues.length; i++) {
      var c = pState.subCues[i];
      if (t >= c.start && t <= c.end) {
        active = c.text;
        break;
      }
    }
    if (active) {
      subCueEl.textContent = active;
      subCueEl.classList.remove("hidden");
    } else {
      subCueEl.classList.add("hidden");
    }
  }

  /* ---- Plex-compatible /:/timeline sync ---- */
  function reportTimeline(stateStr) {
    var durMs = Math.round(totalDuration() * 1000);
    var posMs = Math.max(0, Math.round(currentMediaTime() * 1000));
    if (durMs <= 0) return;
    var u = "/:/timeline?ratingKey=" + encodeURIComponent(pState.id) +
      "&state=" + encodeURIComponent(stateStr) +
      "&time=" + encodeURIComponent(posMs) +
      "&duration=" + encodeURIComponent(durMs);
    fetch(u, { method: "POST", credentials: "same-origin", keepalive: stateStr === "stopped" }).catch(function () {});
  }

  /* ---- Controls & Events ---- */
  function pokeActivity() {
    stageEl.classList.remove("idle");
    clearTimeout(pState.idleTimer);
    pState.idleTimer = setTimeout(function () {
      if (!videoEl.paused) {
        stageEl.classList.add("idle");
      }
    }, 3200);
  }

  function bindControls() {
    document.addEventListener("mousemove", pokeActivity);
    document.addEventListener("touchstart", pokeActivity, { passive: true });

    videoEl.addEventListener("click", function () {
      togglePlay();
    });
    videoEl.addEventListener("dblclick", function () {
      toggleFullscreen();
    });

    videoEl.addEventListener("loadeddata", function () {
      pState.sessionDecodedFrames = true;
      if (pState.mse && pState.mse.active) pState.mse.decodedFirstFrame = true;
      clearWaitOverlay();
      spinnerEl.classList.add("hidden");
      renderStatsHUD();
      if (pState.wantAutoPlay && videoEl.paused) safePlay();
    });

    videoEl.addEventListener("canplay", function () {
      if (pState.wantAutoPlay && videoEl.paused) safePlay();
    });

    videoEl.addEventListener("playing", function () {
      pState.wantAutoPlay = false;
      pState.sessionDecodedFrames = true;
      pState.netErrorRetries = 0;
      if (unmuteBtn) unmuteBtn.classList.add("hidden");
      if (pState.mse && pState.mse.active) pState.mse.decodedFirstFrame = true;
      clearWaitOverlay();
      spinnerEl.classList.add("hidden");
      playBtn.textContent = "❚❚ Pause";
      pState.triedTranscodeFallback = false;
      renderStatsHUD();
      pokeActivity();
    });

    videoEl.addEventListener("pause", function () {
      clearWaitOverlay();
      if (!spinnerEl.classList.contains("hidden") && spinnerEl.textContent.indexOf("Buffering") === 0) {
        spinnerEl.classList.add("hidden");
      }
      playBtn.textContent = "▶ Play";
      stageEl.classList.remove("idle");
      if (!videoEl.ended) reportTimeline("paused");
      renderStatsHUD();
    });

    videoEl.addEventListener("play", function () {
      if (pState.mse && pState.mse.active && pState.mse.readerDone) {
        pumpMSE(pState.mse);
      }
    });

    videoEl.addEventListener("waiting", function () {
      if (!videoEl.paused) {
        if (tryJumpBufferedGap(videoEl, 0.35)) {
          return;
        }
        if (pState.mse && pState.mse.active) {
          pumpMSE(pState.mse);
        }
        var bInfo = getBufferedAheadInfo();
        pState.waitStartMediaTime = isFinite(videoEl.currentTime) ? videoEl.currentTime : -1;
        if (pState.waitOverlayTimer) clearTimeout(pState.waitOverlayTimer);
        var delayMs = bInfo.sbAheadSec >= 1.5 ? 350 : 120;
        pState.waitOverlayTimer = setTimeout(function () {
          pState.waitOverlayTimer = null;
          if (videoEl.paused || videoEl.ended) return;
          if (pState.waitStartMediaTime >= 0 && Math.abs(videoEl.currentTime - pState.waitStartMediaTime) > 0.08) return;
          if (tryJumpBufferedGap(videoEl, 0.4)) return;
          if (!pState.isBufferingWait && videoEl.currentTime > 0.5) {
            pState.stallCount++;
            pState.stallStartedAt = Date.now();
          }
          pState.isBufferingWait = true;
          if (pState.mse && pState.mse.active) pumpMSE(pState.mse);
          var curInfo = getBufferedAheadInfo();
          spinnerEl.textContent = "Buffering… " + curInfo.totalAheadSec.toFixed(1) + "s";
          spinnerEl.classList.remove("hidden");
          renderStatsHUD();
        }, delayMs);
      }
    });

    videoEl.addEventListener("progress", function () {
      if (!(pState.mse && pState.mse.active)) {
        var b = videoEl.buffered;
        if (b && b.length > 0) {
          var end = b.end(b.length - 1);
          if (end > pState.prevRawBufEnd) {
            var deltaSec = end - pState.prevRawBufEnd;
            pState.prevRawBufEnd = end;
            recordRateBytes(deltaSec * estimatedMediaBytesPerSec());
          }
        }
      }
      renderStatsHUD();
    });

    videoEl.addEventListener("error", function () {
      clearWaitOverlay();
      var code = videoEl.error ? videoEl.error.code : 0;
      var resumePos = Math.max(0, currentMediaTime());
      if ((code === 2 || pState.sessionDecodedFrames) && pState.netErrorRetries < 4) {
        spinnerEl.textContent = "Reconnecting stream…";
        spinnerEl.classList.remove("hidden");
        scheduleStreamReconnect(resumePos, false);
        return;
      }
      if (!pState.sessionDecodedFrames && pState.quality === "remux" && !pState.triedTranscodeFallback && pState.info && pState.info.canStream) {
        pState.triedTranscodeFallback = true;
        pState.quality = "1080";
        qualSel.value = "1080";
        showToast("Switching to Live H.264 Transcode for browser compatibility…");
        startStreamAt(resumePos);
        return;
      }
      spinnerEl.textContent = "Stream playback error.";
      spinnerEl.classList.remove("hidden");
    });

    videoEl.addEventListener("timeupdate", function () {
      if (!videoEl.paused && (pState.isBufferingWait || pState.waitOverlayTimer) &&
          pState.waitStartMediaTime >= 0 && Math.abs(videoEl.currentTime - pState.waitStartMediaTime) > 0.08) {
        clearWaitOverlay();
        if (!spinnerEl.classList.contains("hidden") && spinnerEl.textContent.indexOf("Buffering") === 0) {
          spinnerEl.classList.add("hidden");
        }
      }
      if (!videoEl.paused && videoEl.buffered && videoEl.buffered.length > 1) {
        tryJumpBufferedGap(videoEl, 0.15);
      }
      var cur = currentMediaTime();
      if (pState.mse && pState.mse.active && pState.mse.contTries > 0 && pState.mse.lastSpliceSec >= 0 && cur > pState.mse.lastSpliceSec + 15) {
        pState.mse.contTries = 0;
        pState.mse.lastSpliceSec = -1;
      }
      if (pState.mseReconnectTries > 0 && pState.lastReconnectPos >= 0 && cur > pState.lastReconnectPos + 5) {
        pState.mseReconnectTries = 0;
        pState.lastReconnectPos = -1;
      }
      var dur = totalDuration();
      timeCurEl.textContent = fmtClock(cur);
      if (dur > 0) {
        timeRemEl.textContent = "-" + fmtClock(Math.max(0, dur - cur));
        if (!pState.scrubbing) {
          scrubEl.value = String(Math.min(1000, Math.round((cur / dur) * 1000)));
        }
        if (pState.nextEpisode && !pState.upNextDismissed && dur - cur <= 25 && dur > 60) {
          showUpNextOverlay(Math.ceil(Math.max(0, dur - cur)));
        } else {
          upNextCard.classList.add("hidden");
        }
      }
      renderActiveSubtitleCue();
    });

    videoEl.addEventListener("ended", function () {
      clearWaitOverlay();
      reportTimeline("stopped");
      if (pState.nextEpisode && !pState.upNextDismissed) {
        goToEpisode(pState.nextEpisode);
      }
    });

    playBtn.addEventListener("click", function () {
      pState.wantAutoPlay = false;
      togglePlay();
    });
    if (unmuteBtn) {
      unmuteBtn.addEventListener("click", function () {
        unmuteBtn.classList.add("hidden");
        videoEl.muted = false;
        muteBtn.textContent = "🔊";
        safePlay();
      });
    }
    back10Btn.addEventListener("click", function () { seekTo(currentMediaTime() - 10); });
    fwd30Btn.addEventListener("click", function () { seekTo(currentMediaTime() + 30); });

    muteBtn.addEventListener("click", function () {
      videoEl.muted = !videoEl.muted;
      muteBtn.textContent = videoEl.muted ? "🔇" : "🔊";
    });

    volEl.addEventListener("input", function () {
      videoEl.volume = parseFloat(volEl.value);
      videoEl.muted = videoEl.volume === 0;
      muteBtn.textContent = videoEl.muted ? "🔇" : "🔊";
    });

    scrubEl.addEventListener("input", function () {
      pState.scrubbing = true;
      var dur = totalDuration();
      if (dur > 0) {
        var preview = (parseInt(scrubEl.value, 10) / 1000) * dur;
        timeCurEl.textContent = fmtClock(preview);
      }
    });

    scrubEl.addEventListener("change", function () {
      var dur = totalDuration();
      pState.scrubbing = false;
      if (dur > 0) {
        var target = (parseInt(scrubEl.value, 10) / 1000) * dur;
        seekTo(target);
      }
    });

    audioSel.addEventListener("change", function () {
      pState.audioOrd = parseInt(audioSel.value, 10) || 0;
      startStreamAt(currentMediaTime());
    });

    qualSel.addEventListener("change", function () {
      pState.quality = qualSel.value;
      startStreamAt(currentMediaTime());
    });

    if (bufSel) {
      bufSel.addEventListener("change", function () {
        setBufferTarget(parseInt(bufSel.value, 10) || 90);
      });
    }

    if (statsBtn) {
      statsBtn.addEventListener("click", function () {
        toggleStatsHUD();
      });
    }

    if (hudCloseBtn) {
      hudCloseBtn.addEventListener("click", function () {
        toggleStatsHUD(false);
      });
    }

    if (hudLanLinkEl) {
      hudLanLinkEl.addEventListener("click", async function (ev) {
        ev.preventDefault();
        reportTimeline("paused");
        var tSec = Math.max(0, Math.floor(currentMediaTime()));
        var fallback = (pState.info && pState.info.lanOrigin)
          ? (pState.info.lanOrigin + "/player?id=" + encodeURIComponent(pState.id) + (tSec > 0 ? "&t=" + tSec : ""))
          : hudLanLinkEl.href;
        try {
          var fresh = await apiFetch("/api/v1/stream/info?id=" + encodeURIComponent(pState.id) + (tSec > 0 ? "&t=" + tSec : ""));
          if (fresh && fresh.lanHandoffUrl) {
            window.location.href = fresh.lanHandoffUrl;
            return;
          }
        } catch (_) {}
        if (fallback && fallback !== "#") {
          window.location.href = fallback;
        }
      });
    }

    if (hudPresetsEl) {
      var pBtns = hudPresetsEl.querySelectorAll("[data-buf]");
      for (var pi = 0; pi < pBtns.length; pi++) {
        (function (btn) {
          btn.addEventListener("click", function () {
            setBufferTarget(parseInt(btn.getAttribute("data-buf"), 10) || 90);
          });
        })(pBtns[pi]);
      }
    }

    if (!pState.statsTimer) {
      pState.statsTimer = setInterval(function () {
        if (pState.mse && pState.mse.active) pumpMSE(pState.mse);
        if (pState.statsVisible || pState.isBufferingWait) renderStatsHUD();
      }, 500);
    }

    subsSel.addEventListener("change", function () {
      selectSubtitleTrack(subsSel.value);
    });

    subMinusBtn.addEventListener("click", function () {
      pState.subOffsetSec -= 0.25;
      showToast("Subtitle sync: " + (pState.subOffsetSec >= 0 ? "+" : "") + pState.subOffsetSec.toFixed(2) + "s");
      renderActiveSubtitleCue();
    });

    subPlusBtn.addEventListener("click", function () {
      pState.subOffsetSec += 0.25;
      showToast("Subtitle sync: " + (pState.subOffsetSec >= 0 ? "+" : "") + pState.subOffsetSec.toFixed(2) + "s");
      renderActiveSubtitleCue();
    });

    chapSel.addEventListener("change", function () {
      if (chapSel.value !== "") {
        var t = parseFloat(chapSel.value);
        chapSel.value = "";
        if (isFinite(t)) seekTo(t);
      }
    });

    fsBtn.addEventListener("click", toggleFullscreen);

    stageEl.addEventListener("click", function (ev) {
      if (ev.detail === 0) return;
      var btn = ev.target && ev.target.closest ? ev.target.closest("button") : null;
      if (btn && btn !== unmuteBtn) btn.blur();
    });

    document.getElementById("btn-back").addEventListener("click", function () {
      reportTimeline("stopped");
      cleanupMSE();
      cleanupHLS();
    });

    window.addEventListener("pagehide", function () {
      reportTimeline("stopped");
      cleanupMSE();
      cleanupHLS();
    });

    document.addEventListener("keydown", function (ev) {
      if (ev.target && (ev.target.tagName === "SELECT" || ev.target.tagName === "INPUT")) return;
      pokeActivity();
      if (ev.key === " " || ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        togglePlay();
      } else if (ev.key === "ArrowLeft" || ev.key.toLowerCase() === "j") {
        ev.preventDefault();
        seekTo(currentMediaTime() - 10);
      } else if (ev.key === "ArrowRight" || ev.key.toLowerCase() === "l") {
        ev.preventDefault();
        seekTo(currentMediaTime() + 15);
      } else if (ev.key.toLowerCase() === "f") {
        ev.preventDefault();
        toggleFullscreen();
      } else if (ev.key.toLowerCase() === "m") {
        ev.preventDefault();
        videoEl.muted = !videoEl.muted;
        muteBtn.textContent = videoEl.muted ? "🔇" : "🔊";
      } else if (ev.key.toLowerCase() === "i") {
        ev.preventDefault();
        toggleStatsHUD();
      }
    });
  }

  function showUpNextOverlay(remSec) {
    var ep = pState.nextEpisode;
    if (!ep) return;
    clearNode(upNextCard);
    upNextCard.classList.remove("hidden");
    upNextCard.appendChild(el("div", { className: "hero-eyebrow", text: "Up Next in " + remSec + "s" }));
    upNextCard.appendChild(el("div", { className: "ep-title-line", text: "S" + ep.parentIndex + "·E" + ep.index + " — " + ep.title }));
    upNextCard.appendChild(el("div", { className: "controls-group" },
      el("button", { type: "button", className: "btn-gold btn-sm", text: "▶ Play Now", onClick: function () { goToEpisode(ep); } }),
      el("button", {
        type: "button",
        className: "btn-glass btn-sm",
        text: "Dismiss",
        onClick: function () {
          pState.upNextDismissed = true;
          upNextCard.classList.add("hidden");
        }
      })
    ));
  }

  function togglePlay() {
    if (videoEl.paused) {
      safePlay();
    } else {
      videoEl.pause();
    }
  }

  function toggleFullscreen() {
    if (document.activeElement && stageEl.contains(document.activeElement) && typeof document.activeElement.blur === "function") {
      document.activeElement.blur();
    }
    if (!document.fullscreenElement) {
      if (stageEl.requestFullscreen) {
        stageEl.requestFullscreen();
      } else if (videoEl.webkitEnterFullscreen) {
        videoEl.webkitEnterFullscreen();
      }
    } else if (document.exitFullscreen) {
      document.exitFullscreen();
    }
  }

  init();
})();
