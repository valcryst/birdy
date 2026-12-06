// Live BIRD-code preview. A form with data-preview-url is POSTed (debounced) on
// every edit, and the returned code, error and lint findings replace the
// server-rendered pane, so you see the config a change produces before saving.
// A response carrying a file names where that code goes, above the code itself.
//
// Only the answer to the newest request renders: an earlier one that arrives late is
// dropped rather than shown and corrected a moment later.
//
// It degrades safely: the page already renders a correct preview server-side, so
// if the fetch fails or JS is off, the last good preview simply stays put.
(function () {
	var form = document.querySelector("form[data-preview-url]");
	if (!form) return;
	var url = form.getAttribute("data-preview-url");
	var body = document.querySelector("[data-preview-body]");
	var warnBox = document.querySelector("[data-preview-warnings]");
	if (!body) return;

	function esc(s) {
		var d = document.createElement("div");
		d.textContent = s == null ? "" : String(s);
		return d.innerHTML;
	}

	// esc() leaves quotes alone, so it cannot be used inside an attribute value.
	function escAttr(s) {
		return esc(s).replace(/"/g, "&quot;");
	}

	function renderCode(data) {
		if (data.fields && Object.keys(data.fields).length) {
			body.innerHTML = '<div class="card-body text-muted">Not rendered yet. Fix the marked fields.</div>';
			return;
		}
		if (data.err) {
			body.innerHTML = '<div class="card-body text-muted">' + esc(data.err) + "</div>";
			return;
		}
		var file = data.file
			? '<div class="card-body"><span class="file-path mono">' + esc(data.file) + "</span></div>"
			: "";
		body.innerHTML = file + '<pre class="code-block">' + esc(data.preview) + "</pre>";
	}

	// A refusal that knows its control belongs under that control, not in the code
	// pane. Every answer replaces the set, because the form it described has moved on.
	function renderFields(fields) {
		form.querySelectorAll(".field-error").forEach(function (el) { el.remove(); });
		form.querySelectorAll("[aria-invalid]").forEach(function (el) { el.removeAttribute("aria-invalid"); });
		Object.keys(fields || {}).forEach(function (name) {
			var control = form.elements.namedItem(name);
			if (!control || !control.closest) return;
			var holder = control.closest(".field") || control.parentElement;
			if (!holder) return;
			control.setAttribute("aria-invalid", "true");
			var message = document.createElement("div");
			message.className = "field-error";
			message.textContent = fields[name];
			holder.appendChild(message);
		});
	}

	function renderWarnings(warnings) {
		if (!warnBox) return;
		if (!warnings || !warnings.length) {
			warnBox.hidden = true;
			warnBox.innerHTML = "";
			return;
		}
		var items = warnings.map(function (w) {
			var peer = w.Peer ? '<span class="chip">' + esc(w.Peer) + "</span> " : "";
			return '<li class="lint-' + escAttr(w.Severity) + '">' + peer + esc(w.Message) + "</li>";
		});
		warnBox.innerHTML =
			'<div class="card panel-warning"><div class="panel-head">' +
			"Review before you apply this</div><div class=\"card-body\"><ul class=\"lint-list\">" +
			items.join("") + "</ul></div></div>";
		warnBox.hidden = false;
	}

	var timer = null;
	var inflight = null;
	var asked = 0;

	function run() {
		if (inflight) inflight.abort();
		var ctrl = new AbortController();
		inflight = ctrl;
		var ticket = ++asked;
		fetch(url, {
			method: "POST",
			credentials: "same-origin",
			headers: { "Content-Type": "application/x-www-form-urlencoded" },
			body: new URLSearchParams(new FormData(form)).toString(),
			signal: ctrl.signal,
		})
			.then(function (r) { return r.json(); })
			.then(function (data) {
				if (ticket !== asked) return;
				inflight = null;
				renderFields(data.fields);
				renderCode(data);
				renderWarnings(data.warnings);
			})
			.catch(function (e) {
				if (ticket === asked) inflight = null;
				if (e && e.name === "AbortError") return;
				// Leave the last good preview in place on a transient error.
			});
	}

	function schedule() {
		clearTimeout(timer);
		timer = setTimeout(run, 350);
	}

	form.addEventListener("input", schedule);
	form.addEventListener("change", schedule);
})();
