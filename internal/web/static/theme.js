// Apply the cookie before saving so a reload during the request keeps the selection.
(function () {
	var el = document.documentElement;

	function currentMode() {
		return el.getAttribute("data-theme") || "system";
	}
	function currentAccent() { return el.getAttribute("data-theme-accent") || "green"; }

	function writeCookie(mode, accent) {
		try { document.cookie = "birdy_theme=" + encodeURIComponent(mode + "." + accent) + "; path=/; max-age=31536000; samesite=lax"; } catch (_) {}
	}
	function persist(url, params) {
		fetch(url, {
			method: "POST", credentials: "same-origin",
			// keepalive lets the save complete even if the operator changes the theme
			// and immediately navigates to another page — otherwise the in-flight
			// request is cancelled and the preference never reaches the DB, so it
			// would not follow them to another browser.
			keepalive: true,
			headers: { "Content-Type": "application/x-www-form-urlencoded", "X-Requested-With": "fetch" },
			body: new URLSearchParams(params).toString(),
		}).catch(function () { /* the attribute + cookie already applied; persistence retries next change */ });
	}

	function applyMode(mode) {
		if (mode === "system") el.removeAttribute("data-theme");
		else el.setAttribute("data-theme", mode);
		writeCookie(mode, currentAccent());
		persist("/settings/theme/mode", { mode: mode });
		sync();
	}
	function applyAccent(accent) {
		if (accent && accent !== "green") el.setAttribute("data-theme-accent", accent);
		else el.removeAttribute("data-theme-accent");
		writeCookie(currentMode(), accent);
		persist("/settings/theme", { accent: accent });
		sync();
	}

	// Settings pickers.
	var modeChoices = document.querySelectorAll("[data-mode-choice]");
	var accentChoices = document.querySelectorAll("[data-accent-choice]");
	function sync() {
		modeChoices.forEach(function (c) { c.checked = c.value === currentMode(); });
		accentChoices.forEach(function (c) { c.checked = c.value === currentAccent(); });
	}
	modeChoices.forEach(function (c) { c.addEventListener("change", function () { if (c.checked) applyMode(c.value); }); });
	accentChoices.forEach(function (c) { c.addEventListener("change", function () { if (c.checked) applyAccent(c.value); }); });

	sync();
})();
