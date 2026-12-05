// AS-path topology for the looking glass trace tab. The server renders the
// route list and hands the graph over as JSON; this file only lays the paths out,
// keeps selection in step with the list, and pans/zooms. Every hop it draws comes
// from an observed AS_PATH, so a grouped AS_SET or confederation segment is one
// node and never a chain inside itself. Links that are not path hops come from
// BIRD's session state: local AS to neighbor, and a route server to the first AS
// it passed on.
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

	var COL_GAP = 76, ROW_H = 60, NODE_H = 44, MIN_NODE_W = 150, PAD = 28, MAX_FIT = 1.4;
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

	// layout puts the graph on a grid: one column per path position (columns
	// nothing occupies take no room) and rows of equal height. Every node of a
	// column has the column's width. An edge that skips columns gets an empty
	// cell in each, so it runs between nodes instead of through them. The order
	// inside a column comes from the first route that uses a node, refined by the
	// barycenter of its neighbors; the row of each node then follows its
	// neighbors, so a path that does not branch is drawn as a straight line.
	function layout(nodes, edges) {
		var columns = {};
		nodes.forEach(function (node) {
			node.left = [];
			node.right = [];
			(columns[node.column] = columns[node.column] || []).push(node);
		});
		var order = Object.keys(columns).map(Number).sort(function (a, b) { return a - b; });
		var chains = edgeChains(edges, order, columns);
		order.forEach(function (column) { columns[column].sort(byFirstRoute); });
		reduceCrossings(order, columns);
		assignRows(order, columns);

		var top = Infinity, bottom = -Infinity;
		order.forEach(function (column) {
			columns[column].forEach(function (item) {
				top = Math.min(top, item.row);
				bottom = Math.max(bottom, item.row);
			});
		});
		var x = PAD, guides = [];
		order.forEach(function (column, i) {
			var list = columns[column];
			var colWidth = MIN_NODE_W;
			list.forEach(function (item) { if (!item.slot) colWidth = Math.max(colWidth, nodeWidth(item)); });
			list.forEach(function (item) {
				item.x = x;
				item.w = colWidth;
				item.y = PAD + NODE_H / 2 + (item.row - top) * ROW_H;
			});
			if (i > 0) guides.push(x - COL_GAP / 2);
			x += colWidth + COL_GAP;
		});
		return {
			width: x - COL_GAP + PAD,
			height: PAD * 2 + NODE_H + (bottom - top) * ROW_H,
			chains: chains,
			guides: guides
		};
	}

	function nodeWidth(node) {
		var sub = nodeSubLabel(node) + (node.protocol ? " · " + node.protocol : "");
		var badge = repeatText(node) ? repeatText(node).length * 7 + 18 : 0;
		return Math.max(node.label.length * 8.4 + 40 + badge, sub.length * 6.2 + 40);
	}

	// edgeChains turns every edge into hops between adjacent columns, with an
	// empty cell in each column the edge passes.
	function edgeChains(edges, order, columns) {
		var chains = {};
		edges.forEach(function (edge) {
			var from = nodeById[edge.from], to = nodeById[edge.to];
			if (!from || !to) return;
			// An iBGP session stays inside the local AS column: it is drawn
			// straight up or down and does not pull on the row order.
			if (from.column === to.column) {
				chains[edge.id] = [{ a: from, b: to, vertical: true }];
				return;
			}
			var items = [from];
			for (var i = order.indexOf(from.column) + 1; i < order.indexOf(to.column); i++) {
				var slot = { slot: true, label: "", routes: edge.routes, left: [], right: [] };
				columns[order[i]].push(slot);
				items.push(slot);
			}
			items.push(to);
			var hops = [];
			for (var k = 0; k + 1 < items.length; k++) {
				var hop = { a: items[k], b: items[k + 1] };
				hop.a.right.push(hop);
				hop.b.left.push(hop);
				hops.push(hop);
			}
			chains[edge.id] = hops;
		});
		return chains;
	}

	function reduceCrossings(order, columns) {
		order.forEach(function (column) {
			columns[column].forEach(function (item, i) { item.rank = i; });
		});
		function sweep(keys, side, end) {
			keys.forEach(function (column) {
				var list = columns[column];
				list.forEach(function (item) {
					var hops = item[side];
					item.bary = hops.length ? hops.reduce(function (sum, hop) { return sum + hop[end].rank; }, 0) / hops.length : item.rank;
				});
				list.sort(function (a, b) { return a.bary - b.bary || a.rank - b.rank; });
				centreSlots(list);
				centreLocal(list);
				list.forEach(function (item, i) { item.rank = i; });
			});
		}
		var reversed = order.slice().reverse();
		for (var pass = 0; pass < 4; pass++) {
			sweep(order, "left", "a");
			sweep(reversed, "right", "b");
		}
	}

	// centreSlots puts the empty cells of a tie between the nodes of that tie:
	// the links through them then pass between those nodes instead of arching
	// over all of them.
	function centreSlots(list) {
		for (var start = 0; start < list.length;) {
			var end = start;
			while (end < list.length && list[end].bary === list[start].bary) end++;
			var tie = list.slice(start, end);
			var slots = tie.filter(function (item) { return item.slot; });
			var others = tie.filter(function (item) { return !item.slot; });
			if (slots.length && others.length) {
				var half = Math.ceil(others.length / 2);
				var arranged = others.slice(0, half).concat(slots, others.slice(half));
				for (var i = 0; i < arranged.length; i++) list[start + i] = arranged[i];
			}
			start = end;
		}
	}

	// centreLocal keeps the local AS in the middle of its column, with its iBGP
	// neighbors above and below it in the order the sweep gave them.
	function centreLocal(list) {
		var local = list.filter(function (item) { return item.role === "local"; });
		if (!local.length) return;
		var others = list.filter(function (item) { return item.role !== "local"; });
		var half = Math.floor(others.length / 2);
		var arranged = others.slice(0, half).concat(local, others.slice(half));
		for (var i = 0; i < arranged.length; i++) list[i] = arranged[i];
	}

	// assignRows keeps each column's order and moves its items to the mean row of
	// their neighbors, one row apart at least. Alternating sweeps let the rows
	// settle so a single neighbor ends up level with its node.
	function assignRows(order, columns) {
		order.forEach(function (column) {
			var list = columns[column];
			list.forEach(function (item, i) { item.row = i - (list.length - 1) / 2; });
		});
		var reversed = order.slice().reverse();
		for (var pass = 0; pass < 6; pass++) {
			(pass % 2 ? reversed : order).forEach(function (column) { placeColumn(columns[column]); });
		}
	}

	function placeColumn(list) {
		var wanted = list.map(function (item) {
			var rows = item.left.map(function (hop) { return hop.a.row; }).concat(item.right.map(function (hop) { return hop.b.row; }));
			return rows.length ? rows.reduce(function (a, b) { return a + b; }, 0) / rows.length : item.row;
		});
		var rows = [];
		list.forEach(function (item, i) {
			rows[i] = i === 0 ? wanted[0] : Math.max(wanted[i], rows[i - 1] + rowGap(list[i - 1], item));
		});
		// The greedy pass only pushes down; shifting back by the mean overshoot
		// keeps the column centred on what its neighbors want.
		var shift = rows.reduce(function (sum, row, i) { return sum + row - wanted[i]; }, 0) / rows.length;
		list.forEach(function (item, i) { item.row = rows[i] - shift; });
	}

	function rowGap(a, b) {
		return a.slot || b.slot ? 0.6 : 1;
	}

	function byFirstRoute(a, b) {
		var first = (a.routes[0] || 0) - (b.routes[0] || 0);
		return first !== 0 ? first : a.label.localeCompare(b.label);
	}

	// repeatText is the prepend badge: how often the paths through the node list
	// the AS in a row, as a range when they disagree.
	function repeatText(node) {
		if (!node.repeatMax || node.repeatMax < 2) return "";
		return (node.repeatMin === node.repeatMax ? node.repeatMax : node.repeatMin + "–" + node.repeatMax) + "x";
	}

	function kindLabel(kind) {
		if (kind === "set") return "AS_SET";
		if (kind === "confed-sequence") return "confed sequence";
		return "confed set";
	}

	function curve(x1, y1, x2, y2) {
		var mid = (x1 + x2) / 2;
		return " C" + mid + " " + y1 + " " + mid + " " + y2 + " " + x2 + " " + y2;
	}

	// Links leave and enter a node at the middle of its side, so the paths of a
	// node meet in one point the way the routes do.
	function edgePath(hops) {
		if (hops[0].vertical) {
			var a = hops[0].a, b = hops[0].b, up = b.y < a.y ? -1 : 1, cx = a.x + a.w / 2;
			return "M" + cx + " " + (a.y + up * NODE_H / 2) + " L" + cx + " " + (b.y - up * NODE_H / 2);
		}
		var d = "M" + (hops[0].a.x + hops[0].a.w) + " " + hops[0].a.y;
		hops.forEach(function (hop) {
			d += curve(hop.a.x + hop.a.w, hop.a.y, hop.b.x, hop.b.y);
			if (hop.b.slot) d += " L" + (hop.b.x + hop.b.w) + " " + hop.b.y;
		});
		return d;
	}

	// The badge counts the routes that share a link, on the hop into the target
	// where the link is read; a link a single route uses needs none.
	function edgeCountMarkup(edge, hops) {
		if (edge.routes.length < 2) return "";
		var hop = hops[hops.length - 1];
		var x = hop.vertical ? hop.a.x + hop.a.w / 2 + 16 : (hop.a.x + hop.a.w + hop.b.x) / 2;
		var y = (hop.a.y + hop.b.y) / 2, text = String(edge.routes.length);
		var w = text.length * 7 + 10;
		return '<g class="trace-edge-count"><rect x="' + (x - w / 2) + '" y="' + (y - 8) + '" width="' + w + '" height="16" rx="3"></rect>' +
			'<text x="' + x + '" y="' + (y + 4) + '">' + esc(text) + "</text></g>";
	}

	function edgeMarkup(edge, hops) {
		var d = edgePath(hops);
		var width = Math.min(1.4 + (edge.routes.length - 1) * 0.8, 4);
		return '<g class="trace-edge-group" data-trace-edge="' + escAttr(edge.id) + '" tabindex="0" role="button">' +
			'<title>' + esc(nodeById[edge.from].label + " → " + nodeById[edge.to].label + " · " + edge.routes.length + (edge.routes.length === 1 ? " route" : " routes")) + "</title>" +
			'<path class="trace-edge" d="' + d + '" style="--edge-width: ' + width + 'px"></path>' +
			'<path class="trace-edge-hit" d="' + d + '"></path>' +
			edgeCountMarkup(edge, hops) + "</g>";
	}

	function nodeSubLabel(node) {
		if (node.detail) return node.detail;
		return node.kind === "asn" ? "" : kindLabel(node.kind);
	}

	function nodeTitle(node) {
		var repeat = repeatText(node);
		return node.label + (node.protocol ? " · " + node.protocol : "") + (repeat ? " · listed " + repeat + " in a row (prepend)" : "");
	}

	function repeatMarkup(node) {
		var text = repeatText(node);
		if (!text) return "";
		var w = text.length * 7 + 10, x = node.x + node.w - w - 8, y = node.y - NODE_H / 2 + 7;
		return '<g class="trace-node-repeat"><rect x="' + x + '" y="' + y + '" width="' + w + '" height="15" rx="3"></rect>' +
			'<text x="' + (x + w / 2) + '" y="' + (y + 11) + '">' + esc(text) + "</text></g>";
	}

	// A neighbor kept per session names the session, so two sessions to the same
	// AS do not look like one node drawn twice.
	function nodeSubMarkup(node) {
		var sub = esc(nodeSubLabel(node));
		if (node.protocol) sub += '<tspan class="trace-node-proto"> · ' + esc(node.protocol) + "</tspan>";
		return sub;
	}

	function nodeMarkup(node) {
		var grouped = node.kind !== "asn";
		var sub = nodeSubMarkup(node);
		var tx = node.x + 26, top = node.y - NODE_H / 2;
		return '<g class="trace-node' + (grouped ? " is-grouped" : "") + '" data-trace-node="' + escAttr(node.id) + '" tabindex="0" role="button">' +
			"<title>" + esc(nodeTitle(node)) + "</title>" +
			'<rect class="trace-node-box" x="' + node.x + '" y="' + top + '" width="' + node.w + '" height="' + NODE_H + '" rx="6"></rect>' +
			'<rect class="trace-node-dot" x="' + (node.x + 12) + '" y="' + (node.y + (sub ? -10 : -4)) + '" width="7" height="7" rx="1.5"></rect>' +
			'<text class="trace-node-label" x="' + tx + '" y="' + (node.y + (sub ? -1 : 5)) + '">' + esc(node.label) + "</text>" +
			(sub ? '<text class="trace-node-kind" x="' + tx + '" y="' + (node.y + 14) + '">' + sub + "</text>" : "") +
			repeatMarkup(node) +
			"</g>";
	}

	// fitView frames the graph in the panel. A small graph is enlarged, up to
	// MAX_FIT, so it fills the panel instead of sitting in it at text size.
	function fitView(box) {
		var pw = svg.clientWidth || box.width, ph = svg.clientHeight || box.height;
		var scale = Math.min(pw / box.width, ph / box.height, MAX_FIT);
		var vw = pw / scale, vh = ph / scale;
		svg.setAttribute("viewBox", (box.width - vw) / 2 + " " + (box.height - vh) / 2 + " " + vw + " " + vh);
	}

	function render() {
		var vis = visibleGraph();
		var nodes = graph.nodes.filter(function (n) { return vis.nodes[n.id]; });
		var edges = graph.edges.filter(function (e) { return vis.edges[e.id]; });
		var box = layout(nodes, edges);
		state.box = box;
		fitView(box);
		if (placeholder && placeholder.parentNode) placeholder.parentNode.removeChild(placeholder);

		var markup = [];
		box.guides.forEach(function (x) {
			markup.push('<line class="trace-guide" x1="' + x + '" y1="' + (PAD / 2) + '" x2="' + x + '" y2="' + (box.height - PAD / 2) + '"></line>');
		});
		edges.forEach(function (edge) {
			if (box.chains[edge.id]) markup.push(edgeMarkup(edge, box.chains[edge.id]));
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
		if (repeatText(node)) html += kv("Listed in a row", repeatText(node));
		html += kv("Routes", node.routes.length);
		html += kv("Best routes", node.routes.filter(isBestRoute).length);
		html += pathList(node.routes);
		inspectBody.innerHTML = html;
	}

	function sessionNodeNote(node) {
		if (node.role === "local") return "The local AS as BIRD reports it for the sessions of these routes. It comes from the session state, not from an AS_PATH.";
		if (node.protocol) return "BGP neighbor of session " + node.protocol + ", from BIRD's session state. The AS_PATH of these routes does not start with this AS (iBGP, a route server or another first AS), so the neighbor is drawn in front of the path and links to its first AS.";
		return "BGP neighbor from BIRD's session state, and the first AS of these paths. A route learned over iBGP or from a route server reaches it through that session's neighbor.";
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
		if (from.role === "neighbor" && edge.session) return "The route arrived over this session, but the neighbor did not put its own AS on the path (a route server, for example). Not an AS_PATH hop.";
		if (from.role === "neighbor") return "The iBGP neighbor is inside the local AS: the route entered the local AS from the first AS of its path. This is the adjacency the AS_PATH implies once the local AS is prepended.";
		if (edge.session) return "BGP session between the local AS and the neighbor, from BIRD's session state. Not an AS_PATH hop.";
		if (edge.group) return "One end is a grouped segment: the path names no single member for this hop.";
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
		if (state.box) fitView(state.box);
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

	var resizeQueued = false;
	window.addEventListener("resize", function () {
		if (resizeQueued) return;
		resizeQueued = true;
		requestAnimationFrame(function () {
			resizeQueued = false;
			render();
		});
	});

	render();
})();
