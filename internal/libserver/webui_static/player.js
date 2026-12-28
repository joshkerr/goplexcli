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
  var nextEpBtn = document.getElementById("btn-next-ep");
  var fsBtn = document.getElementById("btn-fs");
  var subCueEl = document.getElementById("sub-cue");
  var upNextCard = document.getElementById("upnext-card");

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
    timelineTimer: null
  };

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
    cleanupHLS();
    window.location.href = "/player?id=" + encodeURIComponent(nid);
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
      await cleanupHLS();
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
      var prev = pState.hlsSessionId;
      pState.hlsSessionId = "";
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
      pState.hlsSessionId = hlsRes.sessionId;
      modeBadgeEl.textContent = hlsRes.mode === "remux" ? "Direct Stream · HLS Remux" : ("Live Transcode · " + (reqHeight || 1080) + "p");
      videoEl.src = hlsRes.playlistUrl;
      videoEl.load();
      safePlay();
      return;
    }

    // Case 3: Progressive fMP4 pipe (Chrome / Firefox / Edge)
    await cleanupHLS();
    var streamURL = "/api/v1/stream?id=" + encodeURIComponent(pState.id) +
      "&ticket=" + encodeURIComponent(pState.ticket) +
      "&start=" + encodeURIComponent(startSec.toFixed(2)) +
      "&mode=" + encodeURIComponent(mode) +
      "&audio=" + encodeURIComponent(pState.audioOrd);
    if (reqHeight > 0) {
      streamURL += "&height=" + encodeURIComponent(reqHeight);
    }
    modeBadgeEl.textContent = mode === "remux" ? "Direct Stream · MKV Remux" : ("Live Transcode · " + (reqHeight || 1080) + "p");
    videoEl.src = streamURL;
    videoEl.load();
    safePlay();
  }

  function safePlay() {
    var p = videoEl.play();
    if (p && typeof p.catch === "function") {
      p.catch(function () {
        spinnerEl.classList.add("hidden");
        playBtn.textContent = "▶ Play";
      });
    }
  }

  async function seekTo(targetSec) {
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
    await startStreamAt(targetSec);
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

    videoEl.addEventListener("playing", function () {
      spinnerEl.classList.add("hidden");
      playBtn.textContent = "❚❚ Pause";
      pState.triedTranscodeFallback = false;
      pokeActivity();
    });

    videoEl.addEventListener("pause", function () {
      playBtn.textContent = "▶ Play";
      stageEl.classList.remove("idle");
      if (!videoEl.ended) reportTimeline("paused");
    });

    videoEl.addEventListener("waiting", function () {
      spinnerEl.textContent = "Buffering…";
      spinnerEl.classList.remove("hidden");
    });

    videoEl.addEventListener("error", function () {
      if (pState.quality === "remux" && !pState.triedTranscodeFallback && pState.info && pState.info.canStream) {
        pState.triedTranscodeFallback = true;
        pState.quality = "1080";
        qualSel.value = "1080";
        showToast("Switching to Live H.264 Transcode for browser compatibility…");
        startStreamAt(currentMediaTime());
        return;
      }
      spinnerEl.textContent = "Stream playback error.";
      spinnerEl.classList.remove("hidden");
    });

    videoEl.addEventListener("timeupdate", function () {
      var cur = currentMediaTime();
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
      reportTimeline("stopped");
      if (pState.nextEpisode && !pState.upNextDismissed) {
        goToEpisode(pState.nextEpisode);
      }
    });

    playBtn.addEventListener("click", togglePlay);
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

    document.getElementById("btn-back").addEventListener("click", function () {
      reportTimeline("stopped");
      cleanupHLS();
    });

    window.addEventListener("pagehide", function () {
      reportTimeline("stopped");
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
