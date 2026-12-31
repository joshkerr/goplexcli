/* Prism Library UI — paged browser for 300k+ cloud items, strict CSP safe. */
(function () {
  "use strict";

  var el = Prism.el;
  var clearNode = Prism.clearNode;
  var apiFetch = Prism.apiFetch;
  var photoURL = Prism.photoURL;
  var idFromKey = Prism.idFromKey;
  var fmtDurationMs = Prism.fmtDurationMs;
  var fmtBytes = Prism.fmtBytes;
  var fmtSpeed = Prism.fmtSpeed;
  var showToast = Prism.showToast;

  var PAGE_SIZE = 80;

  var state = {
    tab: "home",
    status: null,
    genres: [],
    searchQuery: "",
    browse: {
      sort: "added",
      desc: true,
      genre: "",
      items: [],
      total: 0,
      offset: 0,
      loading: false
    },
    heroList: [],
    heroIndex: 0,
    heroDetailCache: {},
    downloads: {
      available: false,
      dest: "",
      items: []
    }
  };

  var mainEl = document.getElementById("main-content");
  var modalEl = document.getElementById("detail-modal");
  var searchInput = document.getElementById("search-input");
  var searchClear = document.getElementById("search-clear");
  var scanBtn = document.getElementById("btn-scan");
  var gridObserver = null;
  var searchTimer = null;
  var downloadsTimer = null;
  var scanPollTimer = null;

  function progressBucketClass(pct) {
    if (!pct || pct <= 0) return "";
    var bucket = Math.min(100, Math.max(10, Math.round(pct / 10) * 10));
    return "p-" + bucket;
  }

  function formatNumber(n) {
    return (n || 0).toLocaleString();
  }

  function formatLibraryRuntime(ms) {
    if (!ms || ms <= 0) return "";
    var totalHours = ms / 3600000;
    if (totalHours < 1) {
      return Math.max(1, Math.round(ms / 60000)) + "m";
    }
    if (totalHours < 48) {
      var h = Math.floor(totalHours);
      var m = Math.round((totalHours - h) * 60);
      return m > 0 ? (h + "h " + m + "m") : (h + "h");
    }
    if (totalHours < 8760) {
      return Math.round(totalHours / 24).toLocaleString() + " days";
    }
    return (totalHours / 8760).toFixed(1) + " yrs";
  }

  function formatRelativeTime(iso) {
    if (!iso) return "";
    var ts = Date.parse(iso);
    if (!isFinite(ts)) return "";
    var diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
    if (diffSec < 60) return "just now";
    if (diffSec < 3600) return Math.floor(diffSec / 60) + "m ago";
    if (diffSec < 86400) return Math.floor(diffSec / 3600) + "h ago";
    if (diffSec < 86400 * 7) return Math.floor(diffSec / 86400) + "d ago";
    return new Date(ts).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
  }

  function playURL(id, resumeSec) {
    var u = "/player?id=" + encodeURIComponent(id);
    if (resumeSec && resumeSec > 2) {
      u += "&t=" + encodeURIComponent(Math.floor(resumeSec));
    }
    return u;
  }

  async function boot() {
    bindTopbar();
    await Promise.all([refreshStatus(), loadGenres(), refreshDownloads(false)]);
    await renderActiveView();
    downloadsTimer = setInterval(function () {
      refreshDownloads(state.tab === "transfers");
    }, 3500);
  }

  function bindTopbar() {
    document.getElementById("brand-home").addEventListener("click", function () {
      clearSearch(false);
      switchTab("home");
    });

    var tabs = document.querySelectorAll("#nav-tabs .nav-tab");
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].addEventListener("click", function (ev) {
        var tab = ev.currentTarget.dataset.tab;
        if (!tab) return;
        clearSearch(false);
        switchTab(tab);
      });
    }

    searchInput.addEventListener("input", function () {
      var q = searchInput.value.trim();
      searchClear.classList.toggle("hidden", q.length === 0);
      clearTimeout(searchTimer);
      searchTimer = setTimeout(function () {
        state.searchQuery = q;
        renderActiveView();
      }, 200);
    });

    searchClear.addEventListener("click", function () {
      clearSearch(true);
    });

    scanBtn.addEventListener("click", triggerLibraryScan);

    document.addEventListener("keydown", function (ev) {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        searchInput.focus();
        searchInput.select();
      } else if (ev.key === "/" && document.activeElement !== searchInput &&
        document.activeElement.tagName !== "INPUT" && document.activeElement.tagName !== "SELECT") {
        ev.preventDefault();
        searchInput.focus();
      } else if (ev.key === "Escape") {
        if (!modalEl.classList.contains("hidden")) {
          closeDetail();
        } else if (state.searchQuery) {
          clearSearch(true);
        }
      }
    });

    modalEl.addEventListener("click", function (ev) {
      if (ev.target === modalEl) closeDetail();
    });
  }

  function clearSearch(rerender) {
    searchInput.value = "";
    state.searchQuery = "";
    searchClear.classList.add("hidden");
    if (rerender) renderActiveView();
  }

  function switchTab(tab) {
    state.tab = tab;
    state.browse.offset = 0;
    state.browse.items = [];
    state.browse.total = 0;
    if (tab === "shows" && (state.browse.sort === "rating" || state.browse.sort === "duration")) {
      state.browse.sort = "added";
      state.browse.desc = true;
    }
    var tabs = document.querySelectorAll("#nav-tabs .nav-tab");
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].classList.toggle("active", tabs[i].dataset.tab === tab);
    }
    renderActiveView();
  }

  async function refreshStatus() {
    try {
      var st = await apiFetch("/api/v1/status");
      state.status = st;
      var sub = document.getElementById("server-subtitle");
      if (st && st.name) {
        sub.textContent = st.name;
        sub.title = formatNumber((st.status && st.status.episodes) || 0) + " episodes indexed";
      }
      if (st && st.status) {
        document.getElementById("count-movies").textContent = formatNumber(st.status.movies);
        document.getElementById("count-shows").textContent = formatNumber(st.status.shows);
      }
      updateScanButton(Boolean(st && st.scanning));
      updateFooter(st);
      scheduleScanPoll(Boolean(st && st.scanning));
    } catch (err) {
      showToast("Status check failed: " + err.message, "error");
    }
  }

  function scheduleScanPoll(scanning) {
    if (scanPollTimer) {
      clearTimeout(scanPollTimer);
      scanPollTimer = null;
    }
    if (scanning) {
      scanPollTimer = setTimeout(refreshStatus, 10000);
    }
  }

  function updateFooter(st) {
    if (!st) return;
    var s = st.status || {};

    var elMovies = document.getElementById("stat-movies");
    var elShows = document.getElementById("stat-shows");
    var elEpisodes = document.getElementById("stat-episodes");
    if (elMovies) elMovies.textContent = formatNumber(s.movies);
    if (elShows) elShows.textContent = formatNumber(s.shows);
    if (elEpisodes) elEpisodes.textContent = formatNumber(s.episodes);

    var storageWrap = document.getElementById("stat-storage-wrap");
    var elStorage = document.getElementById("stat-storage");
    if (storageWrap && elStorage) {
      if (s.totalBytes > 0) {
        elStorage.textContent = fmtBytes(s.totalBytes);
        storageWrap.title = formatNumber(s.totalBytes) + " bytes";
        storageWrap.classList.remove("hidden");
      } else {
        storageWrap.classList.add("hidden");
      }
    }

    var runtimeWrap = document.getElementById("stat-runtime-wrap");
    var elRuntime = document.getElementById("stat-runtime");
    if (runtimeWrap && elRuntime) {
      if (s.totalDurationMs > 0) {
        elRuntime.textContent = formatLibraryRuntime(s.totalDurationMs);
        var hrs = Math.round(s.totalDurationMs / 3600000);
        runtimeWrap.title = formatNumber(hrs) + " hours of media";
        runtimeWrap.classList.remove("hidden");
      } else {
        runtimeWrap.classList.add("hidden");
      }
    }

    var elVer = document.getElementById("footer-version");
    if (elVer) {
      if (st.version) {
        elVer.textContent = "v" + st.version;
        elVer.classList.remove("hidden");
      } else {
        elVer.classList.add("hidden");
      }
    }

    var elServer = document.getElementById("footer-server-name");
    if (elServer) elServer.textContent = st.name || "Cloud Library";

    var elDot = document.getElementById("footer-status-dot");
    if (elDot) elDot.classList.toggle("scanning", Boolean(st.scanning));

    var elTotal = document.getElementById("footer-total-items");
    if (elTotal) elTotal.textContent = formatNumber(s.count) + " indexed items";

    var elUpd = document.getElementById("footer-updated");
    var elUpdSep = document.getElementById("footer-updated-sep");
    if (elUpd && elUpdSep) {
      if (st.scanning) {
        elUpd.textContent = "Scanning library…";
        elUpd.removeAttribute("title");
        elUpd.classList.remove("hidden");
        elUpdSep.classList.remove("hidden");
      } else if (st.lastUpdated) {
        elUpd.textContent = "Indexed " + formatRelativeTime(st.lastUpdated);
        elUpd.title = new Date(st.lastUpdated).toLocaleString();
        elUpd.classList.remove("hidden");
        elUpdSep.classList.remove("hidden");
      } else {
        elUpd.classList.add("hidden");
        elUpdSep.classList.add("hidden");
      }
    }
  }

  function updateScanButton(scanning) {
    scanBtn.classList.toggle("scanning", scanning);
    scanBtn.textContent = scanning ? "↻ Scanning…" : "↻ Scan";
  }

  async function triggerLibraryScan() {
    try {
      var res = await apiFetch("/api/v1/scan", { method: "POST", json: { full: false } });
      updateScanButton(true);
      showToast(res && res.started ? "Library rescan started" : "A library scan is already running");
      setTimeout(refreshStatus, 5000);
    } catch (err) {
      showToast("Scan failed: " + err.message, "error");
    }
  }

  async function loadGenres() {
    try {
      var res = await apiFetch("/api/v1/genres");
      state.genres = (res && res.genres) || [];
    } catch (_) {
      state.genres = [];
    }
  }

  async function refreshDownloads(rerenderPanel) {
    try {
      var res = await apiFetch("/api/v1/downloads");
      state.downloads.available = Boolean(res && res.available);
      state.downloads.dest = (res && res.dest) || "";
      state.downloads.items = (res && res.items) || [];
      var active = 0;
      for (var i = 0; i < state.downloads.items.length; i++) {
        var st = state.downloads.items[i].status;
        if (st === "pending" || st === "in_progress") active++;
      }
      var badge = document.getElementById("count-transfers");
      if (active > 0) {
        badge.textContent = String(active);
        badge.classList.remove("hidden");
      } else {
        badge.classList.add("hidden");
      }
      if (rerenderPanel && state.tab === "transfers" && !state.searchQuery) {
        renderTransfersView();
      }
    } catch (_) {
      // Ignore background poll error
    }
  }

  async function queueVaultDownload(payload, label) {
    try {
      var res = await apiFetch("/api/v1/downloads", { method: "POST", json: payload });
      var acc = (res && res.accepted) || 0;
      var skip = (res && res.skipped) || 0;
      if (acc > 0) {
        showToast("Queued " + acc + " transfer" + (acc > 1 ? "s" : "") + " to Vault (" + label + ")");
      } else if (skip > 0) {
        showToast("Already present on Vault (" + skip + " skipped)");
      }
      await refreshDownloads(state.tab === "transfers");
    } catch (err) {
      showToast("Vault transfer failed: " + err.message, "error");
    }
  }

  async function renderActiveView() {
    disconnectObserver();
    if (state.searchQuery) {
      await renderSearchView(state.searchQuery);
      return;
    }
    switch (state.tab) {
      case "home":
        await renderHomeView();
        break;
      case "movies":
      case "shows":
        await renderPagedCategory(state.tab);
        break;
      case "favorites":
        await renderFavoritesView();
        break;
      case "transfers":
        renderTransfersView();
        break;
    }
  }

  function disconnectObserver() {
    if (gridObserver) {
      gridObserver.disconnect();
      gridObserver = null;
    }
  }

  /* ---- Home Hub ---- */
  async function renderHomeView() {
    clearNode(mainEl);
    var loading = el("div", { className: "empty-state", text: "Loading cinema showcase…" });
    mainEl.appendChild(loading);

    try {
      var watchlistPromise = apiFetch("/api/v1/watchlist").catch(function () { return null; });
      var results = await Promise.all([
        apiFetch("/api/v1/browse?category=continue&limit=20"),
        apiFetch("/api/v1/browse?category=recent-movies&limit=24"),
        apiFetch("/api/v1/browse?category=recent-shows&limit=24"),
        apiFetch("/api/v1/browse?category=favorite-movies&limit=18"),
        apiFetch("/api/v1/browse?category=favorite-shows&limit=18")
      ]);
      if (state.tab !== "home" || state.searchQuery) return;

      var cont = (results[0] && results[0].items) || [];
      var recMovies = (results[1] && results[1].items) || [];
      var recShows = (results[2] && results[2].items) || [];
      var favMovies = (results[3] && results[3].items) || [];
      var favShows = (results[4] && results[4].items) || [];

      clearNode(mainEl);

      // Build Hero pool (first continue watching item + top recent movies)
      var pool = [];
      var seen = {};
      var addHero = function (card, eyebrow) {
        if (!card || !card.key || seen[card.key] || pool.length >= 5) return;
        seen[card.key] = true;
        pool.push({ card: card, eyebrow: eyebrow });
      };
      if (cont.length > 0) addHero(cont[0], "Continue Watching");
      for (var i = 0; i < recMovies.length && pool.length < 5; i++) {
        addHero(recMovies[i], "Featured Addition");
      }
      for (var j = 0; j < recShows.length && pool.length < 5; j++) {
        addHero(recShows[j], "New Episodes");
      }

      state.heroList = pool;
      if (state.heroIndex >= pool.length) state.heroIndex = 0;
      if (pool.length > 0) {
        var heroHost = el("div", { id: "hero-host" });
        mainEl.appendChild(heroHost);
        renderHeroItem(heroHost, state.heroIndex);
      }

      if (cont.length > 0) {
        mainEl.appendChild(buildRail("Continue Watching", cont, null));
      }

      var wlHost = el("div", { id: "watchlist-rail-host" });
      mainEl.appendChild(wlHost);
      watchlistPromise.then(function (wl) {
        if (state.tab !== "home" || state.searchQuery || !wlHost.isConnected) return;
        if (!wl || !wl.available || !wl.items || wl.items.length === 0) return;
        clearNode(wlHost);
        var metaText = (wl.total && wl.total > wl.items.length)
          ? (formatNumber(wl.items.length) + " of " + formatNumber(wl.total) + " in library")
          : (formatNumber(wl.items.length) + " in library");
        wlHost.appendChild(buildRail("Lumen Watchlist", wl.items, null, metaText));
      });

      if (recMovies.length > 0) {
        mainEl.appendChild(buildRail("Recently Added Movies", recMovies, function () {
          state.browse.sort = "added";
          state.browse.desc = true;
          switchTab("movies");
        }));
      }
      if (recShows.length > 0) {
        mainEl.appendChild(buildRail("Recently Added TV Shows", recShows, function () {
          state.browse.sort = "added";
          state.browse.desc = true;
          switchTab("shows");
        }));
      }
      var favCombined = favMovies.concat(favShows);
      if (favCombined.length > 0) {
        mainEl.appendChild(buildRail("Your Favorites", favCombined, function () {
          switchTab("favorites");
        }));
      }
    } catch (err) {
      clearNode(mainEl);
      mainEl.appendChild(el("div", { className: "empty-state", text: "Could not load library: " + err.message }));
    }
  }

  async function renderHeroItem(host, idx) {
    var entry = state.heroList[idx];
    if (!entry) return;
    var detail = state.heroDetailCache[entry.card.key];
    if (!detail) {
      try {
        detail = await apiFetch("/api/v1/item?key=" + encodeURIComponent(entry.card.key));
        state.heroDetailCache[entry.card.key] = detail;
      } catch (_) {
        detail = entry.card;
      }
    }
    clearNode(host);

    var artPath = detail.art || detail.thumb || entry.card.thumb;
    var isShow = entry.card.type === "show" || detail.key && String(detail.key).indexOf("show:") === 0;
    var playTarget = isShow ? detail.nextUp : detail;
    var playId = playTarget ? (playTarget.id || idFromKey(playTarget.key)) : idFromKey(entry.card.key);
    var resumeSec = (playTarget && playTarget.viewOffset > 0) ? (playTarget.viewOffset / 1000) : 0;

    var metaItems = [];
    if (detail.rating && detail.rating > 0) {
      metaItems.push(el("span", { className: "meta-rating", text: "★ " + detail.rating.toFixed(1) }));
    }
    if (detail.year) metaItems.push(el("span", { text: String(detail.year) }));
    if (detail.contentRating) metaItems.push(el("span", { className: "meta-pill", text: detail.contentRating }));
    if (detail.duration) metaItems.push(el("span", { text: fmtDurationMs(detail.duration) }));
    if (detail.episodeCount) metaItems.push(el("span", { text: detail.episodeCount + " episodes" }));
    if (detail.genre) metaItems.push(el("span", { text: detail.genre }));

    var actions = [];
    if (playId) {
      var playLabel = resumeSec > 15 ? "▶ Resume" : (isShow && playTarget ? ("▶ Play S" + playTarget.parentIndex + "·E" + playTarget.index) : "▶ Stream Now");
      actions.push(el("a", { className: "btn-gold", href: playURL(playId, resumeSec), text: playLabel }));
    }
    actions.push(el("button", {
      type: "button",
      className: "btn-glass",
      text: "More Details",
      onClick: function () { openDetail(entry.card.key); }
    }));
    if (!isShow && entry.card.key && state.downloads.available) {
      actions.push(el("button", {
        type: "button",
        className: "btn-glass",
        text: "↓ Send to Vault",
        onClick: function () {
          queueVaultDownload({ keys: [entry.card.key] }, detail.title || entry.card.title);
        }
      }));
    }

    var dots = [];
    if (state.heroList.length > 1) {
      for (var d = 0; d < state.heroList.length; d++) {
        (function (dotIdx) {
          dots.push(el("button", {
            type: "button",
            className: "hero-dot" + (dotIdx === idx ? " active" : ""),
            title: state.heroList[dotIdx].card.title,
            onClick: function () {
              state.heroIndex = dotIdx;
              renderHeroItem(host, dotIdx);
            }
          }));
        })(d);
      }
    }

    var summaryText = detail.summary || detail.tagline || (entry.card.subtitle ? entry.card.subtitle : "Stream instantly in full HD/4K Direct Stream or transfer straight to your local Vault.");

    var hero = el("section", { className: "hero" },
      artPath ? el("img", {
        className: "hero-backdrop",
        src: photoURL(artPath, 1280, 720),
        alt: detail.title || entry.card.title
      }) : null,
      el("div", { className: "hero-vignette" }),
      el("div", { className: "hero-content" },
        el("div", { className: "hero-eyebrow", text: entry.eyebrow }),
        el("h1", { className: "hero-title", text: detail.title || entry.card.title }),
        el("div", { className: "hero-meta" }, metaItems),
        el("p", { className: "hero-summary", text: summaryText }),
        el("div", { className: "hero-actions" }, actions)
      ),
      dots.length > 0 ? el("div", { className: "hero-dots" }, dots) : null
    );
    host.appendChild(hero);
  }

  function buildRail(title, items, onSeeAll, metaText) {
    var scroller = el("div", { className: "rail-scroller" });
    for (var i = 0; i < items.length; i++) {
      scroller.appendChild(buildCard(items[i]));
    }
    return el("section", { className: "rail-section" },
      el("div", { className: "section-head" },
        el("div", { className: "section-head-left" },
          el("h2", { className: "section-title", text: title }),
          metaText ? el("span", { className: "section-meta-pill", text: metaText }) : null
        ),
        onSeeAll ? el("button", { type: "button", className: "section-link", text: "Browse all →", onClick: onSeeAll }) : null
      ),
      scroller
    );
  }

  /* ---- Paged Movies / TV Shows Grid ---- */
  async function renderPagedCategory(category) {
    clearNode(mainEl);

    var sortSelect = el("select", { className: "select-glass", title: "Sort order" },
      el("option", { value: "added:1", text: "Recently Added" }),
      el("option", { value: "title:0", text: "Title (A–Z)" }),
      el("option", { value: "title:1", text: "Title (Z–A)" }),
      el("option", { value: "year:1", text: "Year (Newest)" }),
      el("option", { value: "year:0", text: "Year (Oldest)" }),
      category === "movies" ? el("option", { value: "rating:1", text: "Top Rated" }) : null,
      category === "movies" ? el("option", { value: "duration:1", text: "Longest Runtime" }) : null
    );
    sortSelect.value = state.browse.sort + ":" + (state.browse.desc ? "1" : "0");
    sortSelect.addEventListener("change", function () {
      var parts = sortSelect.value.split(":");
      state.browse.sort = parts[0];
      state.browse.desc = parts[1] === "1";
      resetAndLoadGrid(category, gridEl, countLabel, moreBtn);
    });

    var genreSelect = el("select", { className: "select-glass", title: "Filter by genre" },
      el("option", { value: "", text: "All Genres" })
    );
    for (var g = 0; g < state.genres.length; g++) {
      genreSelect.appendChild(el("option", { value: state.genres[g], text: state.genres[g] }));
    }
    genreSelect.value = state.browse.genre;
    genreSelect.addEventListener("change", function () {
      state.browse.genre = genreSelect.value;
      resetAndLoadGrid(category, gridEl, countLabel, moreBtn);
    });

    var countLabel = el("span", { className: "toolbar-sub", text: "Loading…" });
    var toolbar = el("div", { className: "toolbar" },
      el("div", { className: "toolbar-left" },
        el("span", { className: "toolbar-title", text: category === "movies" ? "Movies" : "TV Shows" }),
        countLabel
      ),
      el("div", { className: "toolbar-right" }, genreSelect, sortSelect)
    );

    var gridEl = el("div", { className: "poster-grid" });
    var moreBtn = el("button", {
      type: "button",
      className: "btn-glass hidden",
      text: "Load More",
      onClick: function () {
        loadNextPage(category, gridEl, countLabel, moreBtn);
      }
    });
    var sentinel = el("div", { className: "load-more-wrap" }, moreBtn);

    mainEl.appendChild(toolbar);
    mainEl.appendChild(gridEl);
    mainEl.appendChild(sentinel);

    await resetAndLoadGrid(category, gridEl, countLabel, moreBtn);

    if ("IntersectionObserver" in window) {
      gridObserver = new IntersectionObserver(function (entries) {
        if (entries[0] && entries[0].isIntersecting && !state.browse.loading) {
          if (state.browse.items.length < state.browse.total) {
            loadNextPage(category, gridEl, countLabel, moreBtn);
          }
        }
      }, { rootMargin: "500px" });
      gridObserver.observe(sentinel);
    }
  }

  async function resetAndLoadGrid(category, gridEl, countLabel, moreBtn) {
    state.browse.offset = 0;
    state.browse.items = [];
    state.browse.total = 0;
    clearNode(gridEl);
    await loadNextPage(category, gridEl, countLabel, moreBtn);
  }

  async function loadNextPage(category, gridEl, countLabel, moreBtn) {
    if (state.browse.loading) return;
    state.browse.loading = true;
    moreBtn.textContent = "Loading…";
    try {
      var url = "/api/v1/browse?category=" + encodeURIComponent(category) +
        "&sort=" + encodeURIComponent(state.browse.sort) +
        "&desc=" + (state.browse.desc ? "1" : "0") +
        "&genre=" + encodeURIComponent(state.browse.genre) +
        "&offset=" + state.browse.offset +
        "&limit=" + PAGE_SIZE;
      var page = await apiFetch(url);
      if (state.tab !== category || state.searchQuery) return;
      var items = (page && page.items) || [];
      state.browse.total = (page && page.total) || 0;
      state.browse.offset += items.length;
      for (var i = 0; i < items.length; i++) {
        state.browse.items.push(items[i]);
        gridEl.appendChild(buildCard(items[i]));
      }
      countLabel.textContent = formatNumber(state.browse.total) + " titles";
      if (state.browse.total === 0) {
        gridEl.appendChild(el("div", { className: "empty-state", text: "No matching titles found." }));
      }
      var hasMore = state.browse.items.length < state.browse.total && items.length > 0;
      moreBtn.classList.toggle("hidden", !hasMore);
      moreBtn.textContent = "Load More (" + formatNumber(state.browse.items.length) + " / " + formatNumber(state.browse.total) + ")";
    } catch (err) {
      showToast("Failed to load page: " + err.message, "error");
    } finally {
      state.browse.loading = false;
    }
  }

  /* ---- Favorites View ---- */
  async function renderFavoritesView() {
    clearNode(mainEl);
    mainEl.appendChild(el("div", { className: "empty-state", text: "Loading favorites…" }));
    try {
      var res = await Promise.all([
        apiFetch("/api/v1/browse?category=favorite-movies&limit=200"),
        apiFetch("/api/v1/browse?category=favorite-shows&limit=200")
      ]);
      if (state.tab !== "favorites" || state.searchQuery) return;
      clearNode(mainEl);
      var movies = (res[0] && res[0].items) || [];
      var shows = (res[1] && res[1].items) || [];
      if (movies.length === 0 && shows.length === 0) {
        mainEl.appendChild(el("div", {
          className: "empty-state",
          text: "No favorites starred yet. Open any movie or TV show and click ★ Favorite."
        }));
        return;
      }
      if (movies.length > 0) {
        mainEl.appendChild(el("h2", { className: "section-title", text: "Favorite Movies (" + movies.length + ")" }));
        var mg = el("div", { className: "poster-grid rail-section" });
        for (var i = 0; i < movies.length; i++) mg.appendChild(buildCard(movies[i]));
        mainEl.appendChild(mg);
      }
      if (shows.length > 0) {
        mainEl.appendChild(el("h2", { className: "section-title", text: "Favorite TV Shows (" + shows.length + ")" }));
        var sg = el("div", { className: "poster-grid rail-section" });
        for (var j = 0; j < shows.length; j++) sg.appendChild(buildCard(shows[j]));
        mainEl.appendChild(sg);
      }
    } catch (err) {
      clearNode(mainEl);
      mainEl.appendChild(el("div", { className: "empty-state", text: "Could not load favorites: " + err.message }));
    }
  }

  /* ---- Instant Search View ---- */
  async function renderSearchView(query) {
    clearNode(mainEl);
    var header = el("div", { className: "toolbar" },
      el("div", { className: "toolbar-left" },
        el("span", { className: "toolbar-title", text: "Search: " + query }),
        el("span", { className: "toolbar-sub", id: "search-count", text: "Searching…" })
      ),
      el("div", { className: "toolbar-right" },
        el("button", { type: "button", className: "btn-glass btn-sm", text: "Clear Search", onClick: function () { clearSearch(true); } })
      )
    );
    var grid = el("div", { className: "poster-grid" });
    mainEl.appendChild(header);
    mainEl.appendChild(grid);

    try {
      var res = await apiFetch("/api/v1/search?q=" + encodeURIComponent(query) + "&limit=120");
      if (state.searchQuery !== query) return;
      var items = (res && res.items) || [];
      var cnt = document.getElementById("search-count");
      if (cnt) cnt.textContent = items.length + (items.length >= 120 ? "+" : "") + " matches";
      if (items.length === 0) {
        mainEl.appendChild(el("div", { className: "empty-state", text: "No titles matched \"" + query + "\"." }));
        return;
      }
      for (var i = 0; i < items.length; i++) {
        grid.appendChild(buildCard(items[i]));
      }
    } catch (err) {
      showToast("Search error: " + err.message, "error");
    }
  }

  /* ---- Vault Transfers View ---- */
  function renderTransfersView() {
    clearNode(mainEl);
    var items = state.downloads.items || [];
    var hasFinished = false;
    for (var i = 0; i < items.length; i++) {
      var s = items[i].status;
      if (s === "completed" || s === "failed" || s === "cancelled") hasFinished = true;
    }

    var toolbar = el("div", { className: "toolbar" },
      el("div", { className: "toolbar-left" },
        el("span", { className: "toolbar-title", text: "Vault Transfers" }),
        el("span", {
          className: "toolbar-sub",
          text: state.downloads.dest ? ("Destination: " + state.downloads.dest) : "Local rclone download queue"
        })
      ),
      el("div", { className: "toolbar-right" },
        el("button", {
          type: "button",
          className: "btn-glass btn-sm",
          text: "↻ Refresh",
          onClick: function () { refreshDownloads(true); }
        }),
        hasFinished ? el("button", {
          type: "button",
          className: "btn-glass btn-sm",
          text: "Clear Finished",
          onClick: async function () {
            try {
              await apiFetch("/api/v1/downloads/clear", { method: "POST", json: {} });
              await refreshDownloads(true);
            } catch (err) {
              showToast(err.message, "error");
            }
          }
        }) : null
      )
    );
    mainEl.appendChild(toolbar);

    if (!state.downloads.available) {
      mainEl.appendChild(el("div", {
        className: "empty-state",
        text: "The daemon download queue is disabled on this server."
      }));
      return;
    }
    if (items.length === 0) {
      mainEl.appendChild(el("div", {
        className: "empty-state",
        text: "No transfers queued. Click \"↓ Send to Vault\" on any movie, episode, or TV season to copy it from cloud storage into your local Lumen library."
      }));
      return;
    }

    var list = el("div", { className: "transfers-panel" });
    for (var j = 0; j < items.length; j++) {
      list.appendChild(buildTransferRow(items[j]));
    }
    mainEl.appendChild(list);
  }

  function buildTransferRow(job) {
    var active = job.status === "pending" || job.status === "in_progress";
    var pct = Math.max(0, Math.min(100, Math.round(job.percent || 0)));
    var meta = [
      el("span", { className: "meta-pill", text: String(job.status || "").replace("_", " ").toUpperCase() })
    ];
    if (job.total > 0) {
      meta.push(el("span", { text: fmtBytes(job.bytes || 0) + " / " + fmtBytes(job.total) + " (" + pct + "%)" }));
    }
    if (job.speed > 0) {
      meta.push(el("span", { text: fmtSpeed(job.speed) }));
    }
    if (job.eta) {
      meta.push(el("span", { text: "ETA " + job.eta }));
    }
    if (job.error) {
      meta.push(el("span", { text: "Error: " + job.error }));
    }

    return el("div", { className: "transfer-row" },
      el("div", { className: "transfer-top" },
        el("div", { className: "transfer-title", text: job.title || job.name || job.id }),
        active ? el("button", {
          type: "button",
          className: "btn-glass btn-sm",
          text: "Cancel",
          onClick: async function () {
            try {
              await apiFetch("/api/v1/downloads/cancel", { method: "POST", json: { id: job.id } });
              await refreshDownloads(true);
            } catch (err) {
              showToast(err.message, "error");
            }
          }
        }) : null
      ),
      el("div", { className: "transfer-meta" }, meta),
      el("progress", { className: "progress-bar-gold", max: "100", value: String(job.status === "completed" ? 100 : pct) })
    );
  }

  /* ---- Poster Card Component ---- */
  function buildCard(item) {
    var badges = [];
    if (item.favorite) {
      badges.push(el("span", { className: "badge-chip badge-fav", text: "★" }));
    }
    if (item.newCount && item.newCount > 0) {
      badges.push(el("span", { className: "badge-chip", text: "+" + item.newCount + " new" }));
    } else if (item.episodeCount && item.episodeCount > 0) {
      badges.push(el("span", { className: "badge-chip", text: item.episodeCount + " eps" }));
    } else if (item.viewCount && item.viewCount > 0 && (!item.progressPct || item.progressPct === 0)) {
      badges.push(el("span", { className: "badge-chip badge-watched", text: "✓" }));
    }

    var artNode = el("div", { className: "card-art" });
    if (item.thumb) {
      var img = el("img", {
        className: "card-img",
        src: photoURL(item.thumb, 342, 513),
        alt: item.title,
        loading: "lazy"
      });
      img.addEventListener("error", function () {
        if (img.parentNode) {
          img.parentNode.replaceChild(el("div", { className: "card-fallback", text: item.title }), img);
        }
      });
      artNode.appendChild(img);
    } else {
      artNode.appendChild(el("div", { className: "card-fallback", text: item.title }));
    }

    if (badges.length > 0) {
      artNode.appendChild(el("div", { className: "card-badge-top" }, badges));
    }

    var pClass = progressBucketClass(item.progressPct);
    if (pClass) {
      artNode.appendChild(el("div", { className: "card-progress" },
        el("div", { className: "card-progress-fill " + pClass })
      ));
    }

    artNode.appendChild(el("div", { className: "card-overlay" },
      el("div", { className: "card-play-pill", text: "▶" })
    ));

    var subText = item.subtitle || (item.year ? String(item.year) : (item.type === "show" ? "TV Series" : ""));

    return el("article", {
      className: "card",
      onClick: function () { openDetail(item.key); }
    },
      artNode,
      el("div", { className: "card-title", title: item.title, text: item.title }),
      el("div", { className: "card-sub", text: subText })
    );
  }

  /* ---- Cinema Detail Modal (Movies, Episodes, and TV Shows) ---- */
  async function openDetail(key) {
    if (!key) return;
    clearNode(modalEl);
    modalEl.classList.remove("hidden");
    modalEl.appendChild(el("div", { className: "detail-sheet" },
      el("div", { className: "empty-state", text: "Loading title details…" })
    ));

    try {
      var data = await apiFetch("/api/v1/item?key=" + encodeURIComponent(key));
      if (String(key).indexOf("show:") === 0 || data.seasons) {
        renderShowDetail(data);
      } else {
        renderMediaDetail(data);
      }
    } catch (err) {
      clearNode(modalEl);
      modalEl.appendChild(el("div", { className: "detail-sheet" },
        el("button", { type: "button", className: "detail-close", text: "×", onClick: closeDetail }),
        el("div", { className: "empty-state", text: "Failed to load details: " + err.message })
      ));
    }
  }

  function closeDetail() {
    modalEl.classList.add("hidden");
    clearNode(modalEl);
  }

  function filterByFieldChip(field, val) {
    closeDetail();
    var q = field + ":\"" + val + "\"";
    searchInput.value = q;
    searchClear.classList.remove("hidden");
    state.searchQuery = q;
    renderActiveView();
  }

  function buildChipRow(label, csv, field) {
    if (!csv) return null;
    var parts = csv.split(",");
    var chips = [];
    for (var i = 0; i < parts.length && chips.length < 10; i++) {
      var v = parts[i].trim();
      if (!v) continue;
      (function (val) {
        chips.push(el("button", {
          type: "button",
          className: "meta-chip",
          text: val,
          onClick: function () { filterByFieldChip(field, val); }
        }));
      })(v);
    }
    if (chips.length === 0) return null;
    return el("div", { className: "chip-group" },
      el("span", { className: "chip-label", text: label + ":" }),
      chips
    );
  }

  function renderMediaDetail(item) {
    clearNode(modalEl);
    var id = item.id || idFromKey(item.key);
    var art = item.art || item.showThumb || item.thumb;
    var poster = item.showThumb || item.thumb;
    var resumeSec = item.viewOffset > 0 ? Math.floor(item.viewOffset / 1000) : 0;

    var meta = [];
    if (item.rating > 0) meta.push(el("span", { className: "meta-rating", text: "★ " + item.rating.toFixed(1) }));
    if (item.year) meta.push(el("span", { text: String(item.year) }));
    if (item.contentRating) meta.push(el("span", { className: "meta-pill", text: item.contentRating }));
    if (item.duration) meta.push(el("span", { text: fmtDurationMs(item.duration) }));
    if (item.container) meta.push(el("span", { className: "meta-pill", text: item.container.toUpperCase() }));
    if (item.studio) meta.push(el("span", { text: item.studio }));

    var actions = [];
    if (id && item.playable) {
      if (resumeSec > 15) {
        actions.push(el("a", {
          className: "btn-gold",
          href: playURL(id, resumeSec),
          text: "▶ Resume (" + Prism.fmtClock(resumeSec) + ")"
        }));
        actions.push(el("a", {
          className: "btn-glass",
          href: playURL(id, 0),
          text: "↺ Start Over"
        }));
      } else {
        actions.push(el("a", {
          className: "btn-gold",
          href: playURL(id, 0),
          text: "▶ Stream in Browser"
        }));
      }
    }

    if (state.downloads.available) {
      actions.push(el("button", {
        type: "button",
        className: "btn-glass",
        text: "↓ Send to Vault",
        onClick: function () { queueVaultDownload({ keys: [item.key] }, item.title); }
      }));
    }

    var favBtn = el("button", {
      type: "button",
      className: "btn-glass" + (item.favorite ? " active-gold" : ""),
      text: item.favorite ? "★ Favorited" : "☆ Favorite",
      onClick: async function () {
        var next = !item.favorite;
        try {
          await apiFetch("/api/v1/favorite", { method: "POST", json: { key: item.key, favorite: next } });
          item.favorite = next;
          favBtn.textContent = next ? "★ Favorited" : "☆ Favorite";
          favBtn.classList.toggle("active-gold", next);
        } catch (err) {
          showToast(err.message, "error");
        }
      }
    });
    actions.push(favBtn);

    var isWatched = item.viewCount > 0 && (!item.viewOffset || item.viewOffset === 0);
    var watchBtn = el("button", {
      type: "button",
      className: "btn-glass" + (isWatched ? " active-gold" : ""),
      text: isWatched ? "✓ Watched" : "Mark Watched",
      onClick: async function () {
        var next = !isWatched;
        try {
          await apiFetch("/api/v1/watched", { method: "POST", json: { key: item.key, watched: next } });
          isWatched = next;
          watchBtn.textContent = next ? "✓ Watched" : "Mark Watched";
          watchBtn.classList.toggle("active-gold", next);
        } catch (err) {
          showToast(err.message, "error");
        }
      }
    });
    actions.push(watchBtn);

    if (item.type === "episode" && item.parentTitle) {
      actions.push(el("button", {
        type: "button",
        className: "btn-glass",
        text: "View Series →",
        onClick: function () { openDetail("show:" + item.parentTitle); }
      }));
    }

    var matchHost = el("div", { className: "hidden" });
    if (id) {
      actions.push(el("button", {
        type: "button",
        className: "btn-glass",
        text: "Fix Match",
        onClick: function () {
          if (matchHost.classList.contains("hidden")) {
            matchHost.classList.remove("hidden");
            renderMatchFixer(matchHost, item.key, item.type === "episode" ? "tv" : "movie", item.parentTitle || item.title, item.year);
          } else {
            matchHost.classList.add("hidden");
          }
        }
      }));
    }

    var techParts = [];
    if (item.fileName) techParts.push(el("span", { text: "File: " + item.fileName }));
    if (item.size > 0) techParts.push(el("span", { text: "Size: " + fmtBytes(item.size) }));
    if (item.audioLanguages) techParts.push(el("span", { text: "Audio: " + item.audioLanguages }));
    if (item.server) techParts.push(el("span", { text: "Library: " + item.server }));

    var heading = item.title;
    if (item.type === "episode" && item.parentTitle) {
      heading = item.parentTitle + " · S" + item.parentIndex + "E" + item.index + " — " + item.title;
    }

    var sheet = el("div", { className: "detail-sheet" },
      el("button", { type: "button", className: "detail-close", text: "×", onClick: closeDetail }),
      el("div", { className: "detail-banner" },
        art ? el("img", { className: "detail-banner-img", src: photoURL(art, 1280, 720), alt: item.title }) : null,
        el("div", { className: "detail-banner-fade" })
      ),
      el("div", { className: "detail-body" },
        el("div", { className: "detail-top" },
          el("div", { className: "detail-poster" },
            poster ? el("img", { src: photoURL(poster, 342, 513), alt: item.title }) : el("div", { className: "card-fallback", text: item.title })
          ),
          el("div", null,
            el("h2", { className: "detail-title", text: heading }),
            item.tagline ? el("p", { className: "detail-tagline", text: item.tagline }) : null,
            el("div", { className: "hero-meta" }, meta),
            el("div", { className: "detail-actions" }, actions)
          )
        ),
        matchHost,
        el("p", { className: "detail-summary", text: item.summary || "No synopsis available." }),
        buildChipRow("Genres", item.genre, "genre"),
        buildChipRow("Director", item.director, "director"),
        buildChipRow("Cast", item.cast, "cast"),
        techParts.length > 0 ? el("div", { className: "file-tech-bar" }, techParts) : null
      )
    );
    modalEl.appendChild(sheet);
  }

  function renderShowDetail(show) {
    clearNode(modalEl);
    var art = show.art || show.thumb;
    var seasons = show.seasons || [];
    var activeSeason = seasons.length > 0 ? seasons[0].season : 1;
    if (show.nextUp && typeof show.nextUp.parentIndex === "number") {
      activeSeason = show.nextUp.parentIndex;
    }

    var meta = [];
    if (show.rating > 0) meta.push(el("span", { className: "meta-rating", text: "★ " + show.rating.toFixed(1) }));
    if (show.year) meta.push(el("span", { text: String(show.year) }));
    if (show.contentRating) meta.push(el("span", { className: "meta-pill", text: show.contentRating }));
    meta.push(el("span", { text: seasons.length + " Season" + (seasons.length === 1 ? "" : "s") + " · " + show.episodeCount + " Episodes" }));
    if (show.studio) meta.push(el("span", { text: show.studio }));

    var actions = [];
    if (show.nextUp) {
      var nid = show.nextUp.id || idFromKey(show.nextUp.key);
      var nres = show.nextUp.viewOffset > 0 ? Math.floor(show.nextUp.viewOffset / 1000) : 0;
      if (nid) {
        var lbl = (nres > 15 ? "▶ Resume " : "▶ Play ") + "S" + show.nextUp.parentIndex + "·E" + show.nextUp.index;
        actions.push(el("a", { className: "btn-gold", href: playURL(nid, nres), text: lbl }));
      }
    }

    var favBtn = el("button", {
      type: "button",
      className: "btn-glass" + (show.favorite ? " active-gold" : ""),
      text: show.favorite ? "★ Favorited" : "☆ Favorite",
      onClick: async function () {
        var next = !show.favorite;
        try {
          await apiFetch("/api/v1/favorite", { method: "POST", json: { key: show.key, favorite: next } });
          show.favorite = next;
          favBtn.textContent = next ? "★ Favorited" : "☆ Favorite";
          favBtn.classList.toggle("active-gold", next);
        } catch (err) {
          showToast(err.message, "error");
        }
      }
    });
    actions.push(favBtn);

    var matchHost = el("div", { className: "hidden" });
    if (show.sampleKey && idFromKey(show.sampleKey)) {
      actions.push(el("button", {
        type: "button",
        className: "btn-glass",
        text: "Fix Match",
        onClick: function () {
          if (matchHost.classList.contains("hidden")) {
            matchHost.classList.remove("hidden");
            renderMatchFixer(matchHost, show.sampleKey, "tv", show.title, show.year);
          } else {
            matchHost.classList.add("hidden");
          }
        }
      }));
    }

    var seasonTabsWrap = el("div", { className: "season-tabs" });
    var episodesWrap = el("div", { className: "episode-list" });
    var sendSeasonBtn = state.downloads.available ? el("button", {
      type: "button",
      className: "btn-glass btn-sm",
      text: "↓ Send Season to Vault",
      onClick: function () {
        queueVaultDownload({ show: show.title, season: activeSeason }, show.title + " Season " + activeSeason);
      }
    }) : null;

    function buildSeasonTabs() {
      clearNode(seasonTabsWrap);
      for (var i = 0; i < seasons.length; i++) {
        (function (se) {
          var lbl = se.title + " (" + se.episodeCount + ")";
          var btn = el("button", {
            type: "button",
            className: "season-tab" + (se.season === activeSeason ? " active" : ""),
            text: lbl,
            onClick: function () {
              activeSeason = se.season;
              buildSeasonTabs();
              loadSeasonEpisodes(show.title, se.season, episodesWrap);
            }
          });
          seasonTabsWrap.appendChild(btn);
        })(seasons[i]);
      }
    }

    buildSeasonTabs();
    loadSeasonEpisodes(show.title, activeSeason, episodesWrap);

    var summary = (show.nextUp && show.nextUp.summary) || show.summary || "";

    var sheet = el("div", { className: "detail-sheet" },
      el("button", { type: "button", className: "detail-close", text: "×", onClick: closeDetail }),
      el("div", { className: "detail-banner" },
        art ? el("img", { className: "detail-banner-img", src: photoURL(art, 1280, 720), alt: show.title }) : null,
        el("div", { className: "detail-banner-fade" })
      ),
      el("div", { className: "detail-body" },
        el("div", { className: "detail-top" },
          el("div", { className: "detail-poster" },
            show.thumb ? el("img", { src: photoURL(show.thumb, 342, 513), alt: show.title }) : el("div", { className: "card-fallback", text: show.title })
          ),
          el("div", null,
            el("h2", { className: "detail-title", text: show.title }),
            el("div", { className: "hero-meta" }, meta),
            el("div", { className: "detail-actions" }, actions)
          )
        ),
        matchHost,
        summary ? el("p", { className: "detail-summary", text: summary }) : null,
        buildChipRow("Genres", show.genre, "genre"),
        buildChipRow("Cast", show.cast, "cast"),
        el("div", { className: "seasons-bar" }, seasonTabsWrap, sendSeasonBtn),
        episodesWrap
      )
    );
    modalEl.appendChild(sheet);
  }

  async function loadSeasonEpisodes(showTitle, seasonNum, container) {
    clearNode(container);
    container.appendChild(el("div", { className: "empty-state", text: "Loading Season " + seasonNum + "…" }));
    try {
      var res = await apiFetch("/api/v1/episodes?show=" + encodeURIComponent(showTitle) + "&season=" + encodeURIComponent(seasonNum));
      var eps = (res && res.items) || [];
      clearNode(container);
      if (eps.length === 0) {
        container.appendChild(el("div", { className: "empty-state", text: "No episodes in this season." }));
        return;
      }
      for (var i = 0; i < eps.length; i++) {
        container.appendChild(buildEpisodeRow(eps[i]));
      }
    } catch (err) {
      clearNode(container);
      container.appendChild(el("div", { className: "empty-state", text: "Failed to load episodes: " + err.message }));
    }
  }

  function buildEpisodeRow(ep) {
    var id = ep.id || idFromKey(ep.key);
    var resumeSec = ep.viewOffset > 0 ? Math.floor(ep.viewOffset / 1000) : 0;
    var still = ep.thumb || ep.showThumb;
    var pClass = progressBucketClass(ep.progressPct);

    var thumbWrap = el("div", {
      className: "ep-thumb",
      onClick: function () {
        if (id) window.location.href = playURL(id, resumeSec);
      }
    },
      still ? el("img", { src: photoURL(still, 342, 192), alt: ep.title, loading: "lazy" }) : el("div", { className: "card-fallback", text: "E" + ep.index }),
      pClass ? el("div", { className: "card-progress" }, el("div", { className: "card-progress-fill " + pClass })) : null
    );

    var titleBits = [
      el("span", { className: "ep-num", text: "E" + ep.index }),
      el("span", { text: ep.title })
    ];
    if (ep.duration) {
      titleBits.push(el("span", { className: "toolbar-sub", text: "· " + fmtDurationMs(ep.duration) }));
    }
    if (ep.viewCount > 0 && !ep.viewOffset) {
      titleBits.push(el("span", { className: "badge-chip badge-watched", text: "✓" }));
    }

    var rowActions = [];
    if (id && ep.playable) {
      rowActions.push(el("a", {
        className: "btn-gold btn-sm",
        href: playURL(id, resumeSec),
        text: resumeSec > 15 ? "▶ Resume" : "▶ Play"
      }));
    }
    if (state.downloads.available) {
      rowActions.push(el("button", {
        type: "button",
        className: "btn-glass btn-sm",
        title: "Send episode to Vault",
        text: "↓ Vault",
        onClick: function () { queueVaultDownload({ keys: [ep.key] }, ep.title); }
      }));
    }
    rowActions.push(el("button", {
      type: "button",
      className: "btn-glass btn-sm",
      title: "Episode file details",
      text: "⋯",
      onClick: function () { openDetail(ep.key); }
    }));

    return el("div", { className: "episode-row" },
      thumbWrap,
      el("div", { className: "ep-info" },
        el("div", { className: "ep-title-line" }, titleBits),
        el("div", { className: "ep-summary", text: ep.summary || ep.fileName || "" })
      ),
      el("div", { className: "ep-actions" }, rowActions)
    );
  }

  /* ---- Manual TMDB Match Fixer ---- */
  function renderMatchFixer(host, itemKey, kind, initialTitle, initialYear) {
    clearNode(host);
    var qInput = el("input", {
      type: "text",
      className: "input-glass",
      value: initialTitle || "",
      placeholder: "TMDB title search…"
    });
    var yInput = el("input", {
      type: "number",
      className: "input-glass",
      value: initialYear ? String(initialYear) : "",
      placeholder: "Year"
    });
    var resultsEl = el("div", { className: "match-results" });

    async function doSearch() {
      var q = qInput.value.trim();
      if (!q) return;
      clearNode(resultsEl);
      resultsEl.appendChild(el("div", { className: "toolbar-sub", text: "Searching TMDB…" }));
      try {
        var u = "/local/search?kind=" + encodeURIComponent(kind) + "&q=" + encodeURIComponent(q);
        if (yInput.value.trim()) u += "&year=" + encodeURIComponent(yInput.value.trim());
        var res = await apiFetch(u);
        var list = (res && res.results) || [];
        clearNode(resultsEl);
        if (list.length === 0) {
          resultsEl.appendChild(el("div", { className: "toolbar-sub", text: "No TMDB candidates found." }));
          return;
        }
        for (var i = 0; i < list.length; i++) {
          (function (cand) {
            resultsEl.appendChild(el("div", { className: "match-cand" },
              el("div", null,
                el("strong", { text: cand.title + (cand.year ? " (" + cand.year + ")" : "") }),
                el("div", { className: "toolbar-sub", text: "TMDB #" + cand.id + (cand.overview ? " — " + cand.overview.slice(0, 120) : "") })
              ),
              el("button", {
                type: "button",
                className: "btn-gold btn-sm",
                text: "Pin Match",
                onClick: function () { applyMatch(itemKey, cand.id); }
              })
            ));
          })(list[i]);
        }
      } catch (err) {
        clearNode(resultsEl);
        resultsEl.appendChild(el("div", { className: "toolbar-sub", text: "Search failed: " + err.message }));
      }
    }

    async function applyMatch(key, tmdbID) {
      try {
        showToast("Rebuilding TMDB metadata…");
        var res = await apiFetch("/local/match", { method: "POST", json: { key: key, tmdb: tmdbID } });
        var rebuilt = (res && res.items) || [];
        showToast("Match updated (" + rebuilt.length + " item" + (rebuilt.length === 1 ? "" : "s") + ")");
        closeDetail();
        renderActiveView();
      } catch (err) {
        showToast("Match failed: " + err.message, "error");
      }
    }

    var box = el("div", { className: "match-box" },
      el("div", { className: "match-form" },
        qInput,
        yInput,
        el("button", { type: "button", className: "btn-gold btn-sm", text: "Search TMDB", onClick: doSearch }),
        el("button", {
          type: "button",
          className: "btn-glass btn-sm",
          text: "Reset to Auto",
          onClick: function () { applyMatch(itemKey, 0); }
        })
      ),
      resultsEl
    );
    host.appendChild(box);
    doSearch();
  }

  boot();
})();
