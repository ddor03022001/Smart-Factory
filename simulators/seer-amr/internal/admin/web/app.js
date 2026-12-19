(() => {
  const canvas = document.getElementById("map-canvas");
  const ctx = canvas.getContext("2d");

  let mapData = null;
  let state = null;
  let laserOrigin = [0, 0];
  let laserPoints = [];
  let activeTool = "obstacle";

  // View transform (world meters -> screen pixels)
  const view = { scale: 24, offsetX: 0, offsetY: 0 };
  let dragging = false;
  let dragStart = { x: 0, y: 0 };
  let lastMapName = "";

  const api = async (path, method = "GET", body = null) => {
    const opts = { method, headers: { "Content-Type": "application/json" } };
    if (body !== null) opts.body = JSON.stringify(body);
    const res = await fetch(path, opts);
    return res.json();
  };

  const resize = () => {
    const rect = canvas.parentElement.getBoundingClientRect();
    canvas.width = rect.width * devicePixelRatio;
    canvas.height = rect.height * devicePixelRatio;
    ctx.setTransform(devicePixelRatio, 0, 0, devicePixelRatio, 0, 0);
    render();
  };
  window.addEventListener("resize", resize);

  const worldToScreen = (wx, wy) => {
    const w = canvas.width / devicePixelRatio;
    const h = canvas.height / devicePixelRatio;
    return [w / 2 + (wx - view.offsetX) * view.scale, h / 2 - (wy - view.offsetY) * view.scale];
  };

  const screenToWorld = (sx, sy) => {
    const w = canvas.width / devicePixelRatio;
    const h = canvas.height / devicePixelRatio;
    return [(sx - w / 2) / view.scale + view.offsetX, -(sy - h / 2) / view.scale + view.offsetY];
  };

  const fitMap = () => {
    if (!mapData || !mapData.header) return;
    const { minPos, maxPos } = mapData.header;
    const w = canvas.width / devicePixelRatio;
    const h = canvas.height / devicePixelRatio;
    const spanX = Math.max(5, maxPos.x - minPos.x);
    const spanY = Math.max(5, maxPos.y - minPos.y);
    view.scale = Math.min((w - 60) / spanX, (h - 60) / spanY);
    view.offsetX = (minPos.x + maxPos.x) / 2;
    view.offsetY = (minPos.y + maxPos.y) / 2;
    render();
  };

  const loadMap = async () => {
    const [m, list] = await Promise.all([api("/sim/api/map"), api("/sim/api/maps")]);
    mapData = m;
    lastMapName = m.name || "";

    const selMap = document.getElementById("sel-map");
    selMap.innerHTML = (list.maps || [])
      .map((n) => `<option value="${n}" ${n === lastMapName ? "selected" : ""}>${n}</option>`)
      .join("");

    const selSt = document.getElementById("sel-station");
    selSt.innerHTML = (m.stations || [])
      .map((st) => `<option value="${st.id}">${st.id} (${st.x.toFixed(1)}, ${st.y.toFixed(1)})</option>`)
      .join("");

    fitMap();
  };

  const render = () => {
    const w = canvas.width / devicePixelRatio;
    const h = canvas.height / devicePixelRatio;
    ctx.fillStyle = "#0a0e14";
    ctx.fillRect(0, 0, w, h);

    if (!mapData) return;

    // 1. Walls (normalPosList)
    ctx.fillStyle = "#475569";
    for (const pt of mapData.walls || []) {
      const [sx, sy] = worldToScreen(pt[0], pt[1]);
      if (sx < -4 || sx > w + 4 || sy < -4 || sy > h + 4) continue;
      ctx.fillRect(sx, sy, 1.8, 1.8);
    }

    // 2. Curves
    ctx.strokeStyle = "rgba(59, 130, 246, 0.35)";
    ctx.lineWidth = 1.5;
    for (const c of mapData.curves || []) {
      if (!c.points || c.points.length < 2) continue;
      ctx.beginPath();
      c.points.forEach((p, idx) => {
        const [sx, sy] = worldToScreen(p[0], p[1]);
        if (idx === 0) ctx.moveTo(sx, sy);
        else ctx.lineTo(sx, sy);
      });
      ctx.stroke();
    }

    // 3. Active Planned Route
    if (state && state.path && state.path.length > 1) {
      ctx.strokeStyle = "#10b981";
      ctx.lineWidth = 3;
      ctx.beginPath();
      state.path.forEach((p, idx) => {
        const [sx, sy] = worldToScreen(p[0], p[1]);
        if (idx === 0) ctx.moveTo(sx, sy);
        else ctx.lineTo(sx, sy);
      });
      ctx.stroke();
    }

    // 4. Stations
    for (const st of mapData.stations || []) {
      const [sx, sy] = worldToScreen(st.x, st.y);
      const isCur = state && state.current_station === st.id;
      const isTgt = state && state.target_id === st.id && state.task_status === 2;
      ctx.beginPath();
      ctx.arc(sx, sy, isCur ? 6 : 4, 0, Math.PI * 2);
      ctx.fillStyle = isCur ? "#10b981" : isTgt ? "#f59e0b" : "#60a5fa";
      ctx.fill();
      ctx.fillStyle = "#cbd5e1";
      ctx.font = "11px Consolas, monospace";
      ctx.fillText(st.id, sx + 7, sy - 4);
    }

    // 5. Virtual Obstacles
    if (state && state.obstacles) {
      for (const obs of state.obstacles) {
        const [sx, sy] = worldToScreen(obs.x, obs.y);
        const rPx = Math.max(5, obs.radius * view.scale);
        ctx.beginPath();
        ctx.arc(sx, sy, rPx, 0, Math.PI * 2);
        ctx.fillStyle = "rgba(239, 68, 68, 0.45)";
        ctx.fill();
        ctx.strokeStyle = "#ef4444";
        ctx.lineWidth = 2;
        ctx.stroke();
      }
    }

    // 6. LiDAR Scan
    if (document.getElementById("chk-lidar").checked && laserPoints.length > 0) {
      const [ox, oy] = worldToScreen(laserOrigin[0], laserOrigin[1]);
      ctx.strokeStyle = "rgba(56, 189, 248, 0.08)";
      ctx.lineWidth = 1;
      ctx.beginPath();
      for (let i = 0; i < laserPoints.length; i += 3) {
        const [px, py] = worldToScreen(laserPoints[i][0], laserPoints[i][1]);
        ctx.moveTo(ox, oy);
        ctx.lineTo(px, py);
      }
      ctx.stroke();

      ctx.fillStyle = "#38bdf8";
      for (const p of laserPoints) {
        const [px, py] = worldToScreen(p[0], p[1]);
        ctx.fillRect(px - 1, py - 1, 2.2, 2.2);
      }
    }

    // 7. Robot Footprint
    if (state) {
      const [rx, ry] = worldToScreen(state.x, state.y);
      const lenPx = Math.max(14, 1.08 * view.scale);
      const widPx = Math.max(10, 0.70 * view.scale);

      ctx.save();
      ctx.translate(rx, ry);
      ctx.rotate(-state.angle);

      const isEmc = state.emergency || state.soft_emc || state.driver_emc;
      ctx.fillStyle = isEmc ? "#ef4444" : state.blocked ? "#f59e0b" : "#2563eb";
      ctx.strokeStyle = "#f8fafc";
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.roundRect(-lenPx / 2, -widPx / 2, lenPx, widPx, 4);
      ctx.fill();
      ctx.stroke();

      // Heading arrow
      ctx.fillStyle = "#fef08a";
      ctx.beginPath();
      ctx.moveTo(lenPx / 2 + 4, 0);
      ctx.lineTo(lenPx / 4, -widPx / 3);
      ctx.lineTo(lenPx / 4, widPx / 3);
      ctx.closePath();
      ctx.fill();
      ctx.restore();
    }
  };

  const taskStatusName = (s) => ({ 0: "NONE", 1: "WAITING", 2: "RUNNING", 3: "PAUSED", 4: "DONE", 5: "FAILED", 6: "CANCELED" }[s] || String(s));

  const updateUI = (msg) => {
    state = msg.state;
    laserOrigin = msg.laser_origin || [0, 0];
    laserPoints = msg.laser_points || [];

    if (state.current_map && state.current_map !== lastMapName) {
      loadMap();
    }

    document.getElementById("robot-title").textContent = `${state.robot_id} (${state.robot_model})`;
    document.getElementById("map-badge").textContent = `Map: ${state.current_map || "—"}`;

    const badge = document.getElementById("status-badge");
    const isEmc = state.emergency || state.soft_emc || state.driver_emc;
    if (isEmc) { badge.textContent = "EMERGENCY"; badge.className = "badge danger"; }
    else if (state.blocked) { badge.textContent = "BLOCKED"; badge.className = "badge warn"; }
    else if (state.charging) { badge.textContent = "CHARGING"; badge.className = "badge ok"; }
    else if (!state.is_stop) { badge.textContent = "RUNNING"; badge.className = "badge ok"; }
    else { badge.textContent = "IDLE"; badge.className = "badge"; }

    document.getElementById("t-cur-station").textContent = state.current_station || "(đang di chuyển)";
    document.getElementById("t-last-station").textContent = state.last_station || "—";
    document.getElementById("t-target").textContent = `${state.target_id || "—"} [${taskStatusName(state.task_status)}]`;
    document.getElementById("t-speed").textContent = `${Math.hypot(state.vx, state.vy).toFixed(2)} m/s | w=${state.w.toFixed(2)}`;
    document.getElementById("t-battery").textContent = `${Math.round(state.battery_level * 100)}% (${state.voltage.toFixed(1)}V)`;
    document.getElementById("t-odo").textContent = `${state.today_odo.toFixed(2)} m`;
    document.getElementById("t-motors").textContent = `${state.motor_left ? "ON" : "OFF"} / ${state.motor_right ? "ON" : "OFF"}`;
    document.getElementById("t-slam").textContent = state.slam_status > 0 ? `ON → ${state.slam_target}` : "OFF";
    document.getElementById("coord-hud").textContent = `X: ${state.x.toFixed(3)}m | Y: ${state.y.toFixed(3)}m | Angle: ${(state.angle * 180 / Math.PI).toFixed(1)}° | Obs: ${(state.obstacles || []).length}`;

    // Ports
    const portsBar = document.getElementById("ports-bar");
    portsBar.innerHTML = (msg.ports || [])
      .map((p) => `<span class="port-pill ${p.connections > 0 ? "active" : ""}">${p.role}:${p.port} (${p.connections})</span>`)
      .join("");

    // Fault toggles
    const setToggle = (id, label, on, okStyle = false) => {
      const el = document.getElementById(id);
      el.textContent = `${label}: ${on ? "ON" : "OFF"}`;
      el.className = `btn toggle ${on ? (okStyle ? "on-ok" : "on") : ""}`;
    };
    setToggle("btn-hard-emc", "Hard E-Stop", state.emergency);
    setToggle("btn-soft-emc", "Soft E-Stop", state.soft_emc);
    setToggle("btn-manual-blk", "Manual Block", state.manual_block);
    setToggle("btn-motor-toggle", "Motors", state.motor_left && state.motor_right, true);
    setToggle("btn-charge", "Sạc", state.charging, true);
    document.getElementById("btn-slam-toggle").textContent = state.slam_status > 0 ? "Tắt SLAM UDP" : "Bật SLAM UDP";

    // Logs
    const logsEl = document.getElementById("cmd-logs");
    logsEl.innerHTML = (msg.logs || [])
      .slice(-25)
      .reverse()
      .map((l) => `<div class="log-line ${l.dropped ? "drop" : ""}">[${l.role}] ${l.req_id} ${l.name} #${l.seq} (${l.duration_ms.toFixed(1)}ms)${l.dropped ? " DROP" : ""}</div>`)
      .join("");

    render();
  };

  // WebSocket connect with auto-reconnect
  const connectWS = () => {
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(`${proto}//${location.host}/sim/ws`);
    const dot = document.getElementById("ws-dot");
    ws.onopen = () => dot.classList.add("online");
    ws.onmessage = (ev) => updateUI(JSON.parse(ev.data));
    ws.onclose = () => {
      dot.classList.remove("online");
      setTimeout(connectWS, 1500);
    };
  };

  // Canvas interaction
  canvas.addEventListener("wheel", (e) => {
    e.preventDefault();
    const factor = e.deltaY < 0 ? 1.15 : 0.87;
    view.scale = Math.max(4, Math.min(200, view.scale * factor));
    render();
  });

  canvas.addEventListener("mousedown", (e) => {
    const rect = canvas.getBoundingClientRect();
    const sx = e.clientX - rect.left;
    const sy = e.clientY - rect.top;
    if (activeTool === "pan" || e.button === 1 || e.button === 2) {
      dragging = true;
      dragStart = { x: e.clientX, y: e.clientY };
      return;
    }
    const [wx, wy] = screenToWorld(sx, sy);
    if (activeTool === "teleport") {
      api("/sim/api/pose", "POST", { x: wx, y: wy, angle: state ? state.angle : 0 });
    } else if (activeTool === "obstacle") {
      // Check if clicking an existing obstacle -> delete it
      const hit = (state && state.obstacles || []).find((o) => Math.hypot(o.x - wx, o.y - wy) <= Math.max(0.45, o.radius));
      if (hit) {
        api(`/sim/api/obstacles/${hit.id}`, "DELETE");
      } else {
        api("/sim/api/obstacles", "POST", { x: wx, y: wy, radius: 0.35, label: "virtual" });
      }
    }
  });

  window.addEventListener("mousemove", (e) => {
    if (!dragging) return;
    const dx = e.clientX - dragStart.x;
    const dy = e.clientY - dragStart.y;
    dragStart = { x: e.clientX, y: e.clientY };
    view.offsetX -= dx / view.scale;
    view.offsetY += dy / view.scale;
    render();
  });
  window.addEventListener("mouseup", () => { dragging = false; });

  // Toolbar bindings
  document.querySelectorAll(".tool-btn").forEach((btn) => {
    btn.addEventListener("click", () => {
      document.querySelectorAll(".tool-btn").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      activeTool = btn.dataset.tool;
    });
  });
  document.getElementById("btn-fit").onclick = fitMap;
  document.getElementById("btn-clear-obs").onclick = () => api("/sim/api/obstacles", "DELETE");
  document.getElementById("time-scale").onchange = (e) => api("/sim/api/speed-scale", "POST", { scale: parseFloat(e.target.value) });

  // Navigation bindings
  document.getElementById("btn-switch-map").onclick = async () => {
    const map_name = document.getElementById("sel-map").value;
    await api("/sim/api/map/switch", "POST", { map_name });
    await loadMap();
  };
  document.getElementById("btn-nav-go").onclick = () => api("/sim/api/navigate", "POST", { action: "go", source_id: "SELF_POSITION", target_id: document.getElementById("sel-station").value });
  document.getElementById("btn-nav-tp").onclick = () => api("/sim/api/pose", "POST", { station: document.getElementById("sel-station").value });
  document.getElementById("btn-nav-pause").onclick = () => api("/sim/api/navigate", "POST", { action: "pause" });
  document.getElementById("btn-nav-resume").onclick = () => api("/sim/api/navigate", "POST", { action: "resume" });
  document.getElementById("btn-nav-cancel").onclick = () => api("/sim/api/navigate", "POST", { action: "cancel" });
  document.getElementById("btn-nav-stop").onclick = () => api("/sim/api/navigate", "POST", { action: "stop" });

  document.querySelectorAll("[data-jog]").forEach((btn) => {
    btn.onclick = () => {
      const [vx, vy, w] = btn.dataset.jog.split(",").map(Number);
      api("/sim/api/motion", "POST", { vx, vy, w, duration: 0.8 });
    };
  });

  // Fault Injection bindings
  document.getElementById("btn-hard-emc").onclick = () => api("/sim/api/faults/emergency", "POST", { emergency: !(state && state.emergency) });
  document.getElementById("btn-soft-emc").onclick = () => api("/sim/api/faults/emergency", "POST", { soft_emc: !(state && state.soft_emc) });
  document.getElementById("btn-manual-blk").onclick = () => api("/sim/api/faults/block", "POST", { blocked: !(state && state.manual_block), reason: 1 });
  document.getElementById("btn-motor-toggle").onclick = () => api("/sim/api/faults/motor", "POST", { motor_name: "all", enable: !(state && state.motor_left && state.motor_right) });
  document.getElementById("btn-inj-err").onclick = () => api("/sim/api/faults/alarm", "POST", { level: "error", code: "52900", desc: "Simulated navigation error" });
  document.getElementById("btn-inj-fatal").onclick = () => api("/sim/api/faults/alarm", "POST", { level: "fatal", code: "50001", desc: "Simulated fatal drive fault" });
  document.getElementById("btn-clr-alarm").onclick = () => api("/sim/api/faults/alarm?level=all", "DELETE");

  document.getElementById("rng-bat").oninput = (e) => {
    document.getElementById("lbl-bat").textContent = `${e.target.value}%`;
  };
  document.getElementById("rng-bat").onchange = (e) => {
    api("/sim/api/battery", "POST", { level: parseFloat(e.target.value) / 100.0 });
  };
  document.getElementById("btn-charge").onclick = () => api("/sim/api/battery", "POST", { charging: !(state && state.charging) });

  document.getElementById("rng-lat").oninput = (e) => {
    document.getElementById("lbl-lat").textContent = `${e.target.value} ms`;
  };
  document.getElementById("rng-lat").onchange = (e) => {
    api("/sim/api/network", "POST", { latency_ms: parseInt(e.target.value, 10), drop_rate: 0, blocked_ports: {} });
  };
  document.getElementById("btn-drop-tcp").onclick = () => api("/sim/api/network/disconnect", "POST", {});
  document.getElementById("btn-slam-toggle").onclick = () => api("/sim/api/slam", "POST", { enable: !(state && state.slam_status > 0), slam_type: 2 });

  resize();
  loadMap();
  connectWS();
})();
