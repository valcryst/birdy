// One dialog per construct kind in the structure inventory. The constructs and
// their masked code are already in the page, so opening a dialog never reads a
// config path.
(function () {
	var openers = Array.prototype.slice.call(document.querySelectorAll("[data-structure-modal]"));
	if (!openers.length) return;
	var opener = null;

	function close(panel) {
		panel.hidden = true;
		if (opener) opener.focus();
	}

	openers.forEach(function (button) {
		var panel = document.getElementById(button.getAttribute("data-structure-modal"));
		if (!panel) return;
		button.addEventListener("click", function () {
			opener = button;
			panel.hidden = false;
			var first = panel.querySelector("button, summary, a[href]");
			if (first) first.focus();
		});
		panel.addEventListener("click", function (event) {
			if (event.target === panel || event.target.closest("[data-structure-close]")) close(panel);
		});
		// Trap Tab within the dialog so focus cannot wander onto the page behind
		// it, the way the command palette does.
		panel.addEventListener("keydown", function (event) {
			if (event.key === "Escape") {
				event.preventDefault();
				close(panel);
				return;
			}
			if (event.key !== "Tab") return;
			var focusables = Array.prototype.slice.call(panel.querySelectorAll("button, summary, a[href]"));
			if (!focusables.length) return;
			var first = focusables[0], last = focusables[focusables.length - 1];
			if (event.shiftKey && document.activeElement === first) {
				event.preventDefault();
				last.focus();
			} else if (!event.shiftKey && document.activeElement === last) {
				event.preventDefault();
				first.focus();
			}
		});
	});
})();
