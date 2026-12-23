// CloudNet 拓扑图：按类型分层，每对节点一条线，两个方向的 RTT 贴在线上的源节点侧。
//
// 这里不使用 Mermaid 自动布局，因为双向边会形成环，dagre 会把
// embed 排到 proxy 左边。分层坐标由本文件固定，标签颜色跟随来源类型。
(function () {
  "use strict";

  const NS = "http://www.w3.org/2000/svg";
  const ROLES = ["service", "proxy", "gateway"];
  const WIDTHS = { service: 190, proxy: 190, gateway: 190 };
  const ROLE_TITLES = {
    service: { zh: "embed-服务", en: "embed · service" },
    proxy: { zh: "proxy", en: "proxy" },
    gateway: { zh: "embed-网关", en: "embed · gateway" }
  };
  const GAP = 120;
  const TOP = 20;
  const HEADER = 32;
  const ROW = 112;
  const NODE_H = 42;

  function svgEl(name, attrs, text) {
    const n = document.createElementNS(NS, name);
    for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, String(v));
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }

  function typeFromID(id) {
    const n = Number(id);
    if (n >= 1 && n <= 299) return "embed";
    if (n >= 300 && n <= 399) return "proxy";
    if (n >= 400 && n <= 499) return "mgr";
    return "other";
  }

  function typeOf(n) {
    const t = String((n && n.type) || "").toLowerCase();
    return (t === "embed" || t === "proxy" || t === "mgr") ? t : typeFromID(n && n.index);
  }

  // proxy 使用同一蓝色系，按 300..399 分配可重复性稳定的深浅。
  // 其他节点类型仍用各自的单色，避免把颜色含义扩大。
  function proxyShade(index, dark) {
    const n = ((Number(index) - 300) % 100 + 100) % 100;
    // 相邻 ID 刻意跳开，避免 300/301/302 看起来是同一种蓝。
    const hue = 198 + ((n * 7) % 18) * 1.1;
    const sat = 62 + (n % 5) * 3;
    const light = dark ? 62 + ((n * 17) % 12) * 1.4 : 30 + ((n * 17) % 12) * 2.1;
    return "hsl(" + hue.toFixed(1) + " " + sat.toFixed(1) + "% " + light.toFixed(1) + "%)";
  }

  function colorFor(type, index, dark, base) {
    if (type === "proxy") return proxyShade(index, dark);
    return (base && base[type]) || (base && base.other) || "#475569";
  }

  function roleOf(n) {
    if (!n) return "hidden";
    const t = String(n.type || "").toLowerCase();
    if (t === "proxy") return "proxy";
    if (t !== "embed") return "hidden";
    let gateway = false, service = false;
    for (const svc of (Array.isArray(n.service) ? n.service : [])) {
      const mode = (svc && svc.mode) || "listen";
      if (mode === "listen") gateway = true;
      else if (mode === "capability") service = true;
    }
    if (gateway) return "gateway";
    if (service) return "service";
    return "hidden";
  }
  function hasService(n) {
    return !!(n && String(n.type || "").toLowerCase() === "embed" &&
      Array.isArray(n.service) && n.service.length > 0);
  }
  const roleBase = role => role === "proxy" ? "proxy" : "embed";

  window.topologyType = typeFromID;
  window.topologyRole = function (index, nodes) {
    const list = Array.isArray(nodes) ? nodes : [];
    const n = list.find(x => Number(x.index) === Number(index));
    return n ? roleOf(n) : "hidden";
  };
  window.topologyColor = function (index, dark) {
    const base = dark ? {
      embed: "#fbbf24", proxy: "#60a5fa", mgr: "#c084fc", other: "#94a3b8"
    } : {
      embed: "#b45309", proxy: "#1d4ed8", mgr: "#7e22ce", other: "#475569"
    };
    return colorFor(typeFromID(index), index, !!dark, base);
  };

  function render(nodes, edges, host) {
    nodes = Array.isArray(nodes) ? nodes : [];
    edges = Array.isArray(edges) ? edges : [];
    const dark = document.body.classList.contains("tv");
    const en = window.__MGR_LANG__ === "en";
    const roleTitle = role => ROLE_TITLES[role][en ? "en" : "zh"];
    const baseColors = dark ? {
      embed: "#fbbf24", proxy: "#60a5fa", mgr: "#c084fc", other: "#94a3b8"
    } : {
      embed: "#b45309", proxy: "#1d4ed8", mgr: "#7e22ce", other: "#475569"
    };
    const textColor = dark ? "#e6edf3" : "#1f2328";
    const bg = dark ? "#0d1117" : "#ffffff";
    const groupBg = dark ? "#151b24" : "#f8fafc";

    const byID = new Map();
    for (const n of nodes) byID.set(Number(n.index), n);

    const groups = {};
    for (const role of ROLES) groups[role] = [];
    for (const n of byID.values()) {
      const role = roleOf(n);
      if (role !== "hidden") groups[role].push(n);
    }
    for (const role of ROLES) groups[role].sort((a, b) => Number(a.index) - Number(b.index));
    const anyNode = ROLES.some((role) => groups[role].length > 0);

    host.textContent = "";

    const col = {};
    let cursor = 18;
    for (const role of ROLES) {
      col[role] = { x: cursor, w: WIDTHS[role] };
      cursor += WIDTHS[role] + GAP;
    }
    const rows = Math.max(1, ...ROLES.map((role) => groups[role].length));
    const width = cursor - GAP + 18;
    const height = TOP + HEADER + rows * ROW + 26;
    const svg = svgEl("svg", {
      viewBox: "0 0 " + width + " " + height,
      role: "img",
      "aria-label": "CloudNet 有向拓扑图",
      preserveAspectRatio: "xMidYMid meet"
    });

    // 分组底板
    for (const role of ROLES) {
      const x = col[role].x;
      const h = HEADER + rows * ROW + 10;
      const groupColor = baseColors[roleBase(role)];
      svg.appendChild(svgEl("rect", {
        x: x, y: TOP, width: col[role].w, height: h, rx: 12,
        fill: groupBg, stroke: groupColor, "stroke-opacity": 0.35, "stroke-width": 1
      }));
      svg.appendChild(svgEl("text", {
        x: x + 12, y: TOP + 21, fill: groupColor, "font-size": 13,
        "font-weight": 700, "letter-spacing": ".08em"
      }, roleTitle(role)));
    }

    // 节点位置（只显示数值 ID；完整名字放 title 和右侧表格）
    const pos = new Map();
    for (const role of ROLES) {
      groups[role].forEach((n, i) => {
        const x = col[role].x + 10;
        const y = TOP + HEADER + i * ROW;
        const baseType = typeOf(n);
        const service = hasService(n) || role === "service";
        const marker = role === "gateway"
          ? (service ? (en ? "GW · SVC" : "服务·网关") : (en ? "GW" : "网关"))
          : (service ? (en ? "SVC" : "服务") : "");
        pos.set(Number(n.index), {
          index: Number(n.index), role: role, type: baseType, x: x, y: y,
          w: col[role].w - 20, h: NODE_H,
          cx: x + (col[role].w - 20) / 2,
          cy: y + NODE_H / 2,
          gateway: role === "gateway",
          service: service,
          marker: marker,
          title: String(n.id || n.index) + (marker ? " · " + marker : "")
        });
      });
    }

    // 每对节点只画一条线。两个 RTT 标签分别贴在线两端：靠近哪一端，
    // 就是哪一端发出的方向；标签颜色跟随来源节点类型。
    const pairs = new Map();
    for (const e of edges) {
      const a = Number(e.from);
      const b = Number(e.to);
      if (!pos.has(a) || !pos.has(b) || a === b) continue;
      const key = Math.min(a, b) + ":" + Math.max(a, b);
      if (!pairs.has(key)) pairs.set(key, []);
      pairs.get(key).push(e);
    }


    const edgeLayer = svgEl("g");
    const labelLayer = svgEl("g");
    const pairRecords = [];
    const nodeGroups = [];
    const lineColor = dark ? "#64748b" : "#94a3b8";

    function metricText(e) {
      if (!e) return "无数据";
      if (Number(e.loss) >= 1) return "100% 丢包";
      return Number(e.rtt_ms || 0).toFixed(2) + "ms";
    }

    const labelSpecs = [];
    let pairIndex = 0;
    for (const list of pairs.values()) {
      const slot = pairIndex++;
      const first = list[0];
      const a = pos.get(Number(first.from));
      const b = pos.get(Number(first.to));
      if (!a || !b) continue;
      const left = (a.x < b.x || (a.x === b.x && a.index < b.index)) ? a : b;
      const right = left === a ? b : a;
      const sx = left.x + left.w;
      const tx = right.x;
      const sy = left.cy;
      const ty = right.cy;

      const forward = list.find((e) => Number(e.from) === left.index && Number(e.to) === right.index);
      const reverse = list.find((e) => Number(e.from) === right.index && Number(e.to) === left.index);
      const path = svgEl("path", {
        d: "M" + sx + "," + sy + " L" + tx + "," + ty,
        fill: "none", stroke: lineColor, "stroke-width": 1.5, "stroke-opacity": 0.9
      });
      path.appendChild(svgEl("title", {},
        left.index + " → " + right.index + ": " + metricText(forward) + "\n" +
        right.index + " → " + left.index + ": " + metricText(reverse)));
      path.dataset.from = String(left.index);
      path.dataset.to = String(right.index);
      edgeLayer.appendChild(path);
      const pair = {
        from: left.index, to: right.index, same: left.role === right.role,
        path: path, labels: [], edges: list
      };
      pairRecords.push(pair);

      function addLabel(edge) {
        if (!edge || Number(edge.loss) >= 1) return;
        const from = Number(edge.from);
        const src = from === left.index ? left : right;
        const dx = tx - sx;
        const dy = ty - sy;
        const len = Math.max(1, Math.hypot(dx, dy));
        // 两个方向各自靠近自己的源节点；垂直偏移一点点，避免两行数字叠在线上。
        const t = from === left.index ? 0.30 : 0.70;
        const off = from === left.index ? -7 : 7;
        labelSpecs.push({
          x: sx + dx * t - (dy / len) * off,
          y: sy + dy * t + (dx / len) * off,
          text: Number(edge.rtt_ms || 0).toFixed(2),
          color: colorFor(src.type, src.index, dark, baseColors),
          from: left.index, to: right.index, pair: pair
        });
      }
      addLabel(forward);
      addLabel(reverse);
    }
    // 标签先记录基准位置；只对当前可见的标签做避让，隐藏的同层标签不能挤动可见标签。
    for (const item of labelSpecs) {
      item.baseX = item.x;
      item.baseY = item.y;
      const text = svgEl("text", {
        x: item.baseX, y: item.baseY,
        fill: item.color, "font-size": 11.5, "font-weight": 600,
        "text-anchor": "middle", "dominant-baseline": "middle",
        stroke: bg, "stroke-width": 3.5, "paint-order": "stroke fill"
      }, item.text);
      text.dataset.from = String(item.from);
      text.dataset.to = String(item.to);
      labelLayer.appendChild(text);
      item.text = text;
      item.pair.labels.push(text);
    }

    function layoutLabels() {
      const visible = labelSpecs.filter((item) => item.text.style.display !== "none");
      const work = visible.map((item) => ({ item: item, x: item.baseX, y: item.baseY }));
      for (let iter = 0; iter < 120; iter++) {
        for (let i = 0; i < work.length; i++) {
          for (let j = i + 1; j < work.length; j++) {
            const a = work[i];
            const b = work[j];
            if (Math.abs(a.x - b.x) > 24) continue;
            if (Math.abs(a.y - b.y) > 12) continue;
            const dir = a.y <= b.y ? -1 : 1;
            a.y += dir * 1.2;
            b.y -= dir * 1.2;
          }
        }
      }
      for (const w of work) {
        w.item.text.setAttribute("x", String(w.x));
        w.item.text.setAttribute("y", String(w.y));
      }
    }

    svg.appendChild(edgeLayer);
    svg.appendChild(labelLayer);

    // 节点画在边之上，保证连线不会穿进节点内部。
    for (const p of pos.values()) {
      const group = svgEl("g", { class: "node", "data-node": p.index });
      group.style.cursor = "pointer";
      const nodeColor = colorFor(p.type, p.index, dark, baseColors);
      const rect = svgEl("rect", {
        x: p.x, y: p.y, width: p.w, height: p.h, rx: 8,
        fill: nodeColor, "fill-opacity": dark ? 0.22 : 0.16,
        stroke: nodeColor, "stroke-width": p.gateway ? 2.8 : 1.6,
        "stroke-dasharray": p.service ? "4 3" : ""
      });
      rect.appendChild(svgEl("title", {}, p.title));
      group.appendChild(rect);
      group.appendChild(svgEl("text", {
        x: p.cx, y: p.cy, fill: textColor, "font-size": 14, "font-weight": 600,
        "text-anchor": "middle", "dominant-baseline": "middle"
      }, String(p.index)));
      if (p.marker) {
        group.appendChild(svgEl("text", {
          x: p.x + p.w - 8, y: p.y + 11, fill: nodeColor, "font-size": 9,
          "font-weight": 700, "text-anchor": "end"
        }, p.marker));
      }
      group.addEventListener("click", (event) => {
        event.stopPropagation();
        select(p.index);
      });
      nodeGroups.push(group);
      svg.appendChild(group);
    }
    if (!anyNode) {
      svg.appendChild(svgEl("text", {
        x: width / 2, y: TOP + HEADER + 44, fill: dark ? "#8d96a0" : "#66717a",
        "font-size": 13, "text-anchor": "middle"
      }, en ? "No visible nodes" : "暂无可见节点"));
    }

    // 同层邻居不再画线；选中节点后改成贴在节点下方的小框，避免同列连线
    // 和标签叠在一起，也方便 100 个 proxy 时快速读同一层的延迟。
    const neighborLayer = svgEl("g", { class: "neighbors" });
    svg.appendChild(neighborLayer);

    function sameNeighbors(id) {
      const out = [];
      for (const pair of pairRecords) {
        if (!pair.same || (pair.from !== id && pair.to !== id)) continue;
        const other = pair.from === id ? pair.to : pair.from;
        out.push({
          other: other,
          fwd: pair.edges.find((e) => Number(e.from) === id && Number(e.to) === other),
          rev: pair.edges.find((e) => Number(e.from) === other && Number(e.to) === id)
        });
      }
      return out.sort((a, b) => a.other - b.other);
    }

    function metricShort(edge) {
      if (!edge || Number(edge.loss) >= 1) return "—";
      return Number(edge.rtt_ms || 0).toFixed(2);
    }

    function renderNeighbors() {
      neighborLayer.textContent = "";
      if (selected === null) return;
      const p = pos.get(selected);
      if (!p) return;
      const neighbors = sameNeighbors(selected);
      if (neighbors.length === 0) return;

      const rows = neighbors.slice(0, 6);
      const rowH = 20;
      const headH = 18;
      const cardW = Math.max(p.w, 190);
      const cardH = headH + rows.length * rowH + 8;
      let cardY = p.y + p.h + 8;
      let above = false;
      if (cardY + cardH > height - 8) {
        cardY = p.y - cardH - 8;
        above = true;
      }
      const cardX = p.x;
      const sourceColor = colorFor(p.type, p.index, dark, baseColors);

      const connectorY1 = above ? p.y : p.y + p.h;
      const connectorY2 = above ? cardY + cardH : cardY;
      neighborLayer.appendChild(svgEl("line", {
        x1: p.cx, y1: connectorY1, x2: p.cx, y2: connectorY2,
        stroke: sourceColor, "stroke-opacity": 0.55, "stroke-width": 1
      }));
      neighborLayer.appendChild(svgEl("rect", {
        x: cardX, y: cardY, width: cardW, height: cardH, rx: 7,
        fill: bg, stroke: sourceColor, "stroke-opacity": 0.65, "stroke-width": 1
      }));
      neighborLayer.appendChild(svgEl("text", {
        x: cardX + 8, y: cardY + 13, fill: dark ? "#94a3b8" : "#64748b",
        "font-size": 10.5, "font-weight": 600
      }, "同层邻居（本→邻 / 邻→本）"));

      rows.forEach((item, i) => {
        const rowY = cardY + headH + i * rowH;
        const row = svgEl("g", { class: "neighbor-row" });
        row.style.cursor = "pointer";
        const otherColor = colorFor(p.type, item.other, dark, baseColors);
        row.appendChild(svgEl("rect", {
          x: cardX + 1, y: rowY + 1, width: cardW - 2, height: rowH - 2,
          rx: 4, fill: otherColor, "fill-opacity": dark ? 0.10 : 0.06
        }));
        row.appendChild(svgEl("text", {
          x: cardX + 8, y: rowY + 14, fill: otherColor,
          "font-size": 12, "font-weight": 700
        }, String(item.other)));
        row.appendChild(svgEl("text", {
          x: cardX + 56, y: rowY + 14, fill: sourceColor,
          "font-size": 11, "font-weight": 600
        }, metricShort(item.fwd)));
        row.appendChild(svgEl("text", {
          x: cardX + 92, y: rowY + 14, fill: dark ? "#94a3b8" : "#64748b",
          "font-size": 10
        }, "/"));
        row.appendChild(svgEl("text", {
          x: cardX + 104, y: rowY + 14, fill: otherColor,
          "font-size": 11, "font-weight": 600
        }, metricShort(item.rev)));
        row.appendChild(svgEl("title", {},
          selected + " → " + item.other + ": " + metricShort(item.fwd) + "ms\n" +
          item.other + " → " + selected + ": " + metricShort(item.rev) + "ms"));
        row.addEventListener("click", (event) => {
          event.stopPropagation();
          select(item.other);
        });
        neighborLayer.appendChild(row);
      });

      if (neighbors.length > rows.length) {
        neighborLayer.appendChild(svgEl("text", {
          x: cardX + 8, y: cardY + cardH - 7,
          fill: dark ? "#94a3b8" : "#64748b", "font-size": 10
        }, "另有 " + (neighbors.length - rows.length) + " 个"));
      }
    }

    let selected = null;
    function applyView() {
      let visibleEdges = 0;
      for (const pair of pairRecords) {
        const incident = selected !== null && (pair.from === selected || pair.to === selected);
        // 默认隐藏同层；选中节点后同层不再连线，改用节点下方的小框。
        const visible = selected !== null
          ? incident && !pair.same
          : !pair.same;
        pair.path.style.display = visible ? "" : "none";
        pair.path.classList.toggle("edge-active", incident);
        for (const label of pair.labels) {
          label.style.display = visible ? "" : "none";
          label.classList.toggle("label-active", incident);
        }
        if (visible) visibleEdges += pair.edges.length;
      }
      for (const group of nodeGroups) {
        const active = Number(group.dataset.node) === selected;
        group.classList.toggle("node-active", active);
        group.classList.toggle("node-dim", selected !== null && !active);
      }
      renderNeighbors();
      layoutLabels();
      const count = document.getElementById("visibleCount");
      if (count) count.textContent = (window.__MGR_LANG__ === "en" ? "Shown " : "图中 ") + visibleEdges + (window.__MGR_LANG__ === "en" ? " links" : " 条");
    }
    function select(id, silent) {
      selected = selected === id ? null : id;
      applyView();
      const u = new URL(window.location.href);
      if (selected === null) {
        u.searchParams.delete("node");
      } else {
        u.searchParams.set("node", String(selected));
      }
      window.history.replaceState(null, "", u);
    }
    svg.addEventListener("click", () => select(null, true));
    window.topologySelect = select;
    const focus = Number(new URLSearchParams(window.location.search).get("node") || 0);
    if (focus && pos.has(focus)) select(focus, true);

    const legend = document.createElement("div");
    legend.className = "legend";
    for (const role of ROLES) {
      const span = document.createElement("span");
      const dot = document.createElement("i");
      dot.style.background = role === "proxy"
        ? "linear-gradient(135deg," + proxyShade(300, dark) + "," + proxyShade(350, dark) + ")"
        : baseColors[roleBase(role)];
      span.appendChild(dot);
      span.appendChild(document.createTextNode(role === "proxy" ? (en ? "proxy (blue)" : "proxy（蓝）") : roleTitle(role)));
      legend.appendChild(span);
    }
    const hint = document.createElement("span");
    hint.className = "hint";
    hint.textContent = en ? "Same-layer links are hidden; click a node to show them in a card. RTT in ms, colored by source; failed directions are not labeled." : "同层连接不画线；点击节点后以小框显示；数字是 RTT（ms），颜色=来源；失败方向不标";
    legend.appendChild(hint);
    if (Array.from(pos.values()).some((p) => p.gateway || p.service)) {
      const gw = document.createElement("span");
      gw.textContent = en ? "thick border = gateway listener, dashed = service" : "粗边框=网关监听，虚线=服务";
      legend.appendChild(gw);
    }

    host.appendChild(svg);
    host.appendChild(legend);
    applyView();
  }


  window.renderTopologyGraph = render;
})();
