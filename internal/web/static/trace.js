// AS-path topology for the looking glass trace tab. The server renders the
// route list and hands the graph over as JSON; this file only lays the paths out,
// keeps selection in step with the list, and pans/zooms. Every hop it draws comes
// from an observed AS_PATH, so a grouped AS_SET or confederation segment is one
// node and never a chain inside itself. The one link that is not a path hop is
// the session edge from the local AS to a neighbor, drawn from BIRD's session state.
(function () {
	"use strict";

	var dataEl = document.getElementById("trace-data");
	var svg = document.getElementById("trace-graph");
	if (!dataEl || !svg) return;

	var graph;
	try {
		graph = JSON.parse(dataEl.textContent);
	} catch (err) {
		console.error("trace: the topology data could not be read", err);
		return;
	}
	if (!graph || !graph.nodes || !graph.nodes.length) return;
	// Go marshals a nil slice as null, and a path that occupies one column states
	// no adjacency: graph.edges and every route's edges arrive as null, and both
	// are walked below.
	graph.edges = graph.edges || [];
	graph.routes.forEach(function (route) { route.edges = route.edges || []; });

	var content = document.getElementById("trace-content");
	var viewport = document.getElementById("trace-viewport");
	var placeholder = document.getElementById("trace-placeholder");
	var countEl = document.getElementById("trace-count");
	var zoomLabel = document.getElementById("trace-zoom-label");
	var inspectBody = document.getElementById("trace-inspect");
	var inspectTitle = document.getElementById("trace-inspect-title");
	var inspectHint = inspectBody ? inspectBody.innerHTML : "";
	if (!content || !viewport || !inspectBody || !inspectTitle) return;

	var COL_GAP = 44, ROW_H = 64, NODE_H = 38, MIN_NODE_W = 132, PAD = 46;
	var state = { mode: "all", selection: null, zoom: 1, pan: { x: 0, y: 0 }, box: null };

	var routeById = indexById(graph.routes);
	var nodeById = indexById(graph.nodes);
	var edgeById = indexById(graph.edges);

	function indexById(list) {
		var out = {};
		(list || []).forEach(function (item) { out[item.id] = item; });
		return out;
	}

	function isBestRoute(id) {
		return !!(routeById[id] && routeById[id].best);
	}

	function esc(value) {
		var d = document.createElement("div");
		d.textContent = value == null ? "" : String(value);
		return d.innerHTML;
	}

	// esc() leaves the double quote alone, so it is not enough for a quoted
	// attribute of markup built from a router's answer.
	function escAttr(value) {
		return esc(value).replace(/"/g, "&quot;");
	}

	function visibleGraph() {
		var routes = graph.routes.filter(function (r) { return state.mode === "all" || r.best; });
		var nodes = {}, edges = {};
		routes.forEach(function (r) {
			r.nodes.forEach(function (id) { nodes[id] = true; });
			r.edges.forEach(function (id) { edges[id] = true; });
		});
		return { routes: routes, nodes: nodes, edges: edges };
	}

	// layout places one node per path position. Within a column the nodes are
	// ordered by the first route that uses them, so paths that share a prefix line
	// up; each column is centred. A column is as wide as its widest node, so a
	// long AS_SET label cannot run into the next position. Columns nothing
	// occupies (a filtered-out route's) take no room.
	function layout(nodes) {
		var columns = {};
		nodes.forEach(function (node) {
			node.w = Math.max(MIN_NODE_W, node.label.length * 7.6 + 24);
			(columns[node.column] = columns[node.column] || []).push(node);
		});
		var order = Object.keys(columns).map(Number).sort(function (a, b) { return a - b; });
		var rows = 1;
		order.forEach(function (key) { rows = Math.max(rows, columns[key].length); });
		var height = PAD * 2 + rows * ROW_H, x = PAD;
		order.forEach(function (column) {
			var list = columns[column].sort(byFirstRoute);
			var colWidth = MIN_NODE_W;
			list.forEach(function (node) { colWidth = Math.max(colWidth, node.w); });
			var top = (height - list.length * ROW_H) / 2 + ROW_H / 2;
			list.forEach(function (node, i) {
				node.x = x;
				node.y = top + i * ROW_H;
			});
			x += colWidth + COL_GAP;
		});
		return { width: x - COL_GAP + PAD, height: height, columns: order };
	}

	function byFirstRoute(a, b) {
		var first = (a.routes[0] || 0) - (b.routes[0] || 0);
		return first !== 0 ? first : a.label.localeCompare(b.label);
	}

	function kindLabel(kind) {
		if (kind === "set") return "AS_SET";
		if (kind === "confed-sequence") return "confed sequence";
		return "confed set";
	}

	function edgePath(from, to) {
		var x1 = from.x + from.w, x2 = to.x, mid = (x1 + x2) / 2;
		return "M" + x1 + " " + from.y + " C" + mid + " " + from.y + " " + mid + " " + to.y + " " + x2 + " " + to.y;
	}

	function edgeMarkup(edge, from, to) {
		var d = edgePath(from, to);
		return '<g class="trace-edge-group" data-trace-edge="' + escAttr(edge.id) + '" tabindex="0" role="button">' +
			'<title>' + esc(nodeById[edge.from].label + " → " + nodeById[edge.to].label) + "</title>" +
			'<path class="trace-edge" d="' + d + '"></path>' +
			'<path class="trace-edge-hit" d="' + d + '"></path></g>';
	}

	var ROLE_HEADINGS = { local: "LOCAL AS", neighbor: "BGP NEIGHBORS", path: "AS_PATH", origin: "ORIGIN AS" };

	// A column is headed by what its nodes are, so a column that holds both a
	// neighbor and a path hop says so instead of calling either one the other.
	function columnHeading(nodes) {
		var roles = [];
		nodes.forEach(function (n) { if (roles.indexOf(n.role) < 0) roles.push(n.role); });
		return roles.map(function (role) { return ROLE_HEADINGS[role]; }).join(" / ");
	}

	function nodeSubLabel(node) {
		if (node.detail) return node.detail;
		return node.kind === "asn" ? "" : kindLabel(node.kind);
	}

	function nodeTitle(node) {
		return node.label + (node.protocol ? " · " + node.protocol : "");
	}

	function nodeMarkup(node) {
		var grouped = node.kind !== "asn";
		var sub = nodeSubLabel(node);
		var cx = node.x + node.w / 2;
		return '<g class="trace-node' + (grouped ? " is-grouped" : "") + '" data-trace-node="' + escAttr(node.id) + '" tabindex="0" role="button">' +
			"<title>" + esc(nodeTitle(node)) + "</title>" +
			'<rect x="' + node.x + '" y="' + (node.y - NODE_H / 2) + '" width="' + node.w + '" height="' + NODE_H + '" rx="5"></rect>' +
			'<text x="' + cx + '" y="' + (node.y + (sub ? -1 : 4)) + '">' + esc(node.label) + "</text>" +
			(sub ? '<text class="trace-node-kind" x="' + cx + '" y="' + (node.y + 12) + '">' + esc(sub) + "</text>" : "") +
			"</g>";
	}

	function render() {
		var vis = visibleGraph();
		var nodes = graph.nodes.filter(function (n) { return vis.nodes[n.id]; });
		var edges = graph.edges.filter(function (e) { return vis.edges[e.id]; });
		var box = layout(nodes);
		state.box = box;
		svg.setAttribute("viewBox", "0 0 " + box.width + " " + box.height);
		if (placeholder && placeholder.parentNode) placeholder.parentNode.removeChild(placeholder);

		var markup = [];
		box.columns.forEach(function (column) {
			var inColumn = nodes.filter(function (n) { return n.column === column; });
			markup.push('<text class="trace-column-label" x="' + (inColumn[0].x + inColumn[0].w / 2) + '" y="18" text-anchor="middle">' + esc(columnHeading(inColumn)) + "</text>");
		});
		markup.push('<text class="trace-axis" x="' + PAD + '" y="' + (box.height - 12) + '">AS_PATH as received</text>');
		edges.forEach(function (edge) {
			var from = nodeById[edge.from], to = nodeById[edge.to];
			if (from && to) markup.push(edgeMarkup(edge, from, to));
		});
		nodes.forEach(function (node) { markup.push(nodeMarkup(node)); });
		content.innerHTML = markup.join("");

		bindGraphElements();
		applySelection(vis);
		transform();
	}

	// selectionSets lists the routes a selection touches, so highlighting follows
	// what the selected element is actually part of.
	function selectionSets() {
		var sel = state.selection;
		if (!sel) return null;
		var routes;
		if (sel.type === "route") routes = [sel.id];
		else if (sel.type === "node") routes = nodeById[sel.id].routes;
		else routes = edgeById[sel.id].routes;
		var nodes = {}, edges = {};
		routes.forEach(function (id) {
			var route = routeById[id];
			if (!route) return;
			route.nodes.forEach(function (nodeID) { nodes[nodeID] = true; });
			route.edges.forEach(function (edgeID) { edges[edgeID] = true; });
		});
		return { type: sel.type, id: sel.id, routes: routes, nodes: nodes, edges: edges };
	}

	// The gold path mark follows the paths a selection belongs to: a route marks
	// its whole path, an AS or a link the links of every path it appears in.
	// Nodes keep a mark only for the route or the picked AS, so the anchor of
	// those paths stays visible.
	function isSelected(lit, type, id) {
		if (!lit) return false;
		if (type === "edge") return lit.edges[id] === true;
		if (lit.type === "route") return lit.nodes[id] === true;
		return lit.type === "node" && lit.id === id;
	}

	function nodeClass(node, lit) {
		var cls = "trace-node is-" + node.role + (node.kind === "asn" ? "" : " is-grouped");
		if (node.routes.some(isBestRoute)) cls += " is-best";
		if (lit) cls += lit.nodes[node.id] ? "" : " is-dim";
		return cls + (isSelected(lit, "node", node.id) ? " is-selected" : "");
	}

	function edgeClass(edge, lit) {
		var cls = "trace-edge-group" + (edge.group ? " is-group" : "") + (edge.session ? " is-session" : "");
		if (edge.routes.some(isBestRoute)) cls += " is-best";
		if (lit) cls += lit.edges[edge.id] ? "" : " is-dim";
		return cls + (isSelected(lit, "edge", edge.id) ? " is-selected" : "");
	}

	function applySelection(vis) {
		var lit = selectionSets();
		content.querySelectorAll("[data-trace-node]").forEach(function (el) {
			el.setAttribute("class", nodeClass(nodeById[el.getAttribute("data-trace-node")], lit));
		});
		content.querySelectorAll("[data-trace-edge]").forEach(function (el) {
			el.setAttribute("class", edgeClass(edgeById[el.getAttribute("data-trace-edge")], lit));
		});
		document.querySelectorAll("[data-trace-route]").forEach(function (el) {
			var id = Number(el.getAttribute("data-trace-route"));
			// Rows follow a selection only. "Best only" filters the drawn paths,
			// and the count says so; the list stays the router's whole answer.
			el.classList.toggle("is-dim", !!lit && lit.routes.indexOf(id) < 0);
			el.classList.toggle("is-selected", !!lit && lit.type === "route" && lit.id === id);
		});
		if (countEl) {
			var total = graph.routes.length;
			countEl.textContent = vis.routes.length === total ? total + " paths" : vis.routes.length + " of " + total + " paths";
		}
		inspect();
	}

	function kv(label, value) {
		return '<dl class="kv"><dt>' + esc(label) + "</dt><dd>" + esc(value) + "</dd></dl>";
	}

	function pathList(routeIDs) {
		var html = "";
		routeIDs.slice(0, 4).forEach(function (id) {
			var route = routeById[id];
			if (!route) return;
			html += '<div class="trace-inspect-path mono">' + esc(route.path) + '<span class="trace-inspect-tag">' + (route.best ? "best" : "alt") + "</span></div>";
		});
		if (routeIDs.length > 4) html += '<div class="hint">' + (routeIDs.length - 4) + " more paths</div>";
		return html;
	}

	function inspect() {
		var sel = state.selection;
		if (!sel) {
			inspectTitle.textContent = "Inspector";
			inspectBody.innerHTML = inspectHint;
			return;
		}
		if (sel.type === "node") inspectNode(nodeById[sel.id]);
		else if (sel.type === "edge") inspectEdge(edgeById[sel.id]);
		else inspectRoute(routeById[sel.id]);
	}

	function inspectNode(node) {
		inspectTitle.textContent = node.kind === "asn" ? "AS inspector" : "Group inspector";
		var html = '<div class="trace-inspect-head mono">' + esc(node.label) + "</div>";
		if (node.role === "local" || node.role === "neighbor") html += '<div class="hint">' + esc(sessionNodeNote(node)) + "</div>";
		if (node.kind === "set") html += '<div class="hint">An AS_SET states no order inside itself, so birdy draws no adjacency between its members.</div>';
		if (node.kind !== "asn" && node.kind !== "set") html += '<div class="hint">A confederation segment is internal to a confederation; it is drawn as one group, not as public hops.</div>';
		html += kv("Routes", node.routes.length);
		html += kv("Best routes", node.routes.filter(isBestRoute).length);
		html += pathList(node.routes);
		inspectBody.innerHTML = html;
	}

	function sessionNodeNote(node) {
		if (node.role === "local") return "The local AS as BIRD reports it for the sessions of these routes. It comes from the session state, not from an AS_PATH.";
		if (node.protocol) return "BGP neighbor of session " + node.protocol + ", from BIRD's session state. The AS_PATH of these routes does not start with this AS (iBGP, a route server or another first AS), so no link to the path is drawn.";
		return "BGP neighbor from BIRD's session state. The AS_PATH of these routes starts with this AS.";
	}

	function inspectEdge(edge) {
		inspectTitle.textContent = "Link inspector";
		var from = nodeById[edge.from], to = nodeById[edge.to];
		var html = '<div class="trace-inspect-head mono">' + esc(from.label + " → " + to.label) + "</div>";
		html += '<div class="hint">' + edgeNote(edge, from, to) + "</div>";
		html += kv("Routes", edge.routes.length);
		html += kv("Best routes", edge.routes.filter(isBestRoute).length);
		html += pathList(edge.routes);
		inspectBody.innerHTML = html;
	}

	function edgeNote(edge, from, to) {
		if (edge.session) return "BGP session between the local AS and the neighbor, from BIRD's session state. Not an AS_PATH hop.";
		if (edge.group) return "One end is a grouped segment: the path names no single member for this hop.";
		if (from.label === to.label) return "The same AS appears at both ends: the path repeats it (a prepend).";
		return "Observed AS_PATH adjacency, not a physical network link.";
	}

	function inspectRoute(route) {
		inspectTitle.textContent = "Route inspector";
		var html = '<div class="trace-inspect-head mono">' + esc(route.peer) + "</div>";
		html += '<div class="hint">' + esc(route.table) + " · " + (route.best ? "selected by BIRD" : "alternative route") + "</div>";
		html += '<div class="trace-inspect-path mono">' + esc(route.path) + "</div>";
		if (route.session) html += kv("BGP session", route.session);
		if (route.localPref) html += kv("Local preference", route.localPref);
		if (route.pathLen != null) {
			html += kv("AS_PATH length", route.pathLen);
			html += '<div class="hint">Counted by birdy from the printed path the way BIRD compares lengths: an AS_SET counts once, confederation segments not at all.</div>';
		}
		inspectBody.innerHTML = html;
	}

	function select(selection) {
		var current = state.selection;
		if (current && current.type === selection.type && String(current.id) === String(selection.id)) {
			clearSelection();
			return;
		}
		state.selection = selection;
		applySelection(visibleGraph());
	}

	function clearSelection() {
		state.selection = null;
		applySelection(visibleGraph());
	}

	function interactive(el, fn) {
		el.addEventListener("click", fn);
		el.addEventListener("keydown", function (e) {
			if (e.key === "Enter" || e.key === " ") {
				e.preventDefault();
				fn();
			}
		});
	}

	function bindGraphElements() {
		content.querySelectorAll("[data-trace-node]").forEach(function (el) {
			interactive(el, function () { select({ type: "node", id: el.getAttribute("data-trace-node") }); });
		});
		content.querySelectorAll("[data-trace-edge]").forEach(function (el) {
			interactive(el, function () { select({ type: "edge", id: el.getAttribute("data-trace-edge") }); });
		});
	}

	document.querySelectorAll("[data-trace-route]").forEach(function (el) {
		var id = Number(el.getAttribute("data-trace-route"));
		if (!routeById[id]) return; // no drawn path to highlight
		interactive(el, function () {
			// A row the topology is filtering out has nothing to highlight yet.
			if (state.mode === "best" && !isBestRoute(id)) setMode("all");
			select({ type: "route", id: id });
		});
	});

	function setMode(mode) {
		state.mode = mode;
		state.selection = null;
		document.querySelectorAll("[data-trace-mode]").forEach(function (btn) {
			btn.setAttribute("aria-pressed", btn.getAttribute("data-trace-mode") === mode ? "true" : "false");
		});
		render();
	}

	document.querySelectorAll("[data-trace-mode]").forEach(function (btn) {
		btn.addEventListener("click", function () { setMode(btn.getAttribute("data-trace-mode")); });
	});

	function transform() {
		if (!state.box) return;
		var box = state.box;
		viewport.setAttribute("transform",
			"translate(" + (box.width / 2 + state.pan.x) + " " + (box.height / 2 + state.pan.y) + ") " +
			"scale(" + state.zoom + ") " +
			"translate(" + (-box.width / 2) + " " + (-box.height / 2) + ")");
		if (zoomLabel) zoomLabel.textContent = Math.round(state.zoom * 100) + "%";
	}

	function fit() {
		state.zoom = 1;
		state.pan = { x: 0, y: 0 };
		transform();
	}

	function zoomBy(delta) {
		state.zoom = Math.min(2.4, Math.max(0.6, state.zoom + delta));
		transform();
	}

	document.querySelectorAll("[data-trace-zoom]").forEach(function (btn) {
		btn.addEventListener("click", function () {
			var action = btn.getAttribute("data-trace-zoom");
			if (action === "in") zoomBy(0.2);
			else if (action === "out") zoomBy(-0.2);
			else fit();
		});
	});

	var drag = null;
	svg.addEventListener("pointerdown", function (e) {
		if (e.target.closest("[data-trace-node],[data-trace-edge]")) return;
		var ctm = svg.getScreenCTM();
		if (!ctm) return;
		drag = { x: e.clientX, y: e.clientY, panX: state.pan.x, panY: state.pan.y, scale: ctm.a };
		svg.setPointerCapture(e.pointerId);
		svg.classList.add("is-panning");
	});
	svg.addEventListener("pointermove", function (e) {
		if (!drag) return;
		state.pan.x = drag.panX + (e.clientX - drag.x) / drag.scale;
		state.pan.y = drag.panY + (e.clientY - drag.y) / drag.scale;
		transform();
	});
	function endPan() {
		drag = null;
		svg.classList.remove("is-panning");
	}
	svg.addEventListener("pointerup", endPan);
	svg.addEventListener("pointercancel", endPan);

	var clearButton = document.getElementById("trace-inspect-clear");
	if (clearButton) clearButton.addEventListener("click", clearSelection);
	document.addEventListener("keydown", function (e) {
		if (e.key === "Escape" && state.selection) clearSelection();
	});

	render();
})();
