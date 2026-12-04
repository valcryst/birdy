// Native validation cannot report or focus a control inside a closed details
// section, so the section has to be open before the browser looks for the field.
(function () {
	function reveal(section) {
		if (section instanceof HTMLDetailsElement) section.open = true;
	}

	document.querySelectorAll("form").forEach(function (form) {
		if (!form.querySelector('details[name="peer-setup"]')) return;
		// A refused save re-renders the form with the message in its section.
		reveal(form.querySelector('details[name="peer-setup"]:not([hidden]):has(.field-error)'));
		var revealed = false;
		form.addEventListener("invalid", function (event) {
			if (revealed || !(event.target instanceof HTMLElement)) return;
			// Only the first invalid control decides: the sections share one name and
			// stay exclusive, so opening a later one would collapse the first.
			revealed = true;
			reveal(event.target.closest('details[name="peer-setup"]'));
			// Native validation focuses the first invalid field after dispatching every invalid event.
			setTimeout(function () { revealed = false; }, 0);
		}, true);
	});
})();
