// The channels of a new peer. Two things the form must not blur:
//
// A template already supplies policies. An empty select would make "inherit the
// template" and "accept everything" look the same, so an inherited direction is a
// read-only line until it is clicked; the select then offers the filters and "Use
// template" to put the override back.
//
// A channel option only exists inside its channel. Choosing a filter, a limit or
// keep-filtered therefore declares the family, and unticking "Declare" clears that
// family's options instead of leaving values the server would write into the channel
// the operator just removed.
(function () {
	var form = document.querySelector("form[data-peer-create]");
	if (!form) return;

	var template = form.elements.namedItem("template");
	var readOnly = !!(template && template.disabled);
	var states = {};
	var data = document.getElementById("peer-create-template-states");
	if (data) {
		try { states = JSON.parse(data.textContent) || {}; } catch (e) { states = {}; }
	}
	var opened = {};

	function state(input) {
		var chosen = template ? states[template.value] : null;
		if (!chosen) return "";
		if ((chosen.locked || []).indexOf(input) >= 0) return "locked";
		if ((chosen.inherit || []).indexOf(input) >= 0) return "inherit";
		return "";
	}

	function apply(input) {
		var select = form.elements.namedItem(input);
		if (!select) return;
		var current = state(input);
		var name = template ? template.value : "";
		var collapsed = current === "inherit" && select.value === "" && !opened[input];
		select.hidden = collapsed || current === "locked";
		select.disabled = readOnly || current === "locked";
		var button = form.querySelector('[data-inherited-for="' + input + '"]');
		if (button) {
			button.hidden = !collapsed;
			button.textContent = "Inherited by template " + name + " (click to override)";
		}
		var note = form.querySelector('[data-locked-for="' + input + '"]');
		if (note) {
			note.hidden = current !== "locked";
			note.textContent = "Set by template " + name + ", whose filter birdy cannot rewrite.";
		}
		var empty = select.querySelector('option[value=""]');
		if (empty) empty.textContent = current === "inherit" ? "Use template " + name : "BIRD's default";
	}

	function applyAll() {
		form.querySelectorAll("select[data-channel-filter]").forEach(function (select) {
			apply(select.name);
		});
	}

	function declare(family) {
		var box = form.querySelector('input[name="channel"][value="' + family + '"]');
		if (box && !box.disabled) box.checked = true;
	}

	function clearFamily(family) {
		var keep = form.elements.namedItem(family + "_keep_filtered");
		if (keep) keep.checked = false;
		var limit = form.elements.namedItem(family + "_import_limit");
		if (limit) limit.value = "";
		["import", "export"].forEach(function (direction) {
			var input = family + "_" + direction;
			var select = form.elements.namedItem(input);
			if (!select) return;
			select.value = "";
			opened[input] = false;
			apply(input);
		});
	}

	form.querySelectorAll("select[data-channel-filter]").forEach(function (select) {
		var family = select.name.split("_")[0];
		select.addEventListener("change", function () {
			opened[select.name] = false;
			if (select.value) declare(family);
			apply(select.name);
		});
	});

	form.querySelectorAll("input[data-channel-limit]").forEach(function (input) {
		var family = input.name.split("_")[0];
		input.addEventListener("input", function () {
			if (input.value.trim()) declare(family);
		});
	});

	form.querySelectorAll("[data-inherited-for]").forEach(function (button) {
		button.addEventListener("click", function () {
			var input = button.getAttribute("data-inherited-for");
			opened[input] = true;
			apply(input);
			var select = form.elements.namedItem(input);
			if (select) select.focus();
		});
	});

	["ipv4", "ipv6"].forEach(function (family) {
		var box = form.querySelector('input[name="channel"][value="' + family + '"]');
		if (!box) return;
		var keep = form.elements.namedItem(family + "_keep_filtered");
		if (keep) {
			keep.addEventListener("change", function () {
				if (keep.checked) declare(family);
			});
		}
		box.addEventListener("change", function () {
			if (!box.checked) clearFamily(family);
		});
	});

	if (template) {
		template.addEventListener("change", function () {
			opened = {};
			applyAll();
		});
	}
	applyAll();
})();
