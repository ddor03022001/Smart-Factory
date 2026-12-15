import { useEffect, useRef } from 'react';
import { Application, Container, Graphics, Text } from 'pixi.js';
import type { Device, DeviceStatus } from '../types/canonical';
import type { FactoryMap, MapNode, NodeKind, ZoneKind } from '../types/spatial';
import {
  ASRS_VISUAL_OFFSET_X_MM,
  defaultCamera,
  deviceWorldPosition,
  screenToWorld,
  snapMM,
  worldToScreen,
  zoomAt,
  type Camera,
  type Point2D,
} from './viewport';

export type StudioTool = 'select' | 'add_node' | 'add_edge' | 'add_zone';

interface Props {
  devices: Device[];
  selectedId: string | null;
  moveTarget: Point2D | null;
  map: FactoryMap | null;
  activeSubMapId: string;
  studioMode: boolean;
  studioTool: StudioTool;
  edgeFromNodeId: string | null;
  zoneCornerA: Point2D | null;
  onSelectDevice: (id: string) => void;
  onPickFloorPoint: (pt: Point2D) => void;
  onStudioClickFloor: (pt: Point2D) => void;
  onStudioClickNode: (node: MapNode) => void;
}

interface RenderNode {
  container: Container;
  body: Graphics;
  label: Text;
  subLabel: Text;
  curX: number;
  curY: number;
  curZ: number;
}

function statusColor(online: boolean, status?: DeviceStatus): number {
  if (!online) return 0x64748b;
  switch (status) {
    case 'IDLE':
      return 0x22c55e;
    case 'BUSY':
      return 0x38bdf8;
    case 'ESTOP':
      return 0xef4444;
    case 'ERROR':
      return 0xf59e0b;
    default:
      return 0x94a3b8;
  }
}

function nodeColor(kind: NodeKind): number {
  switch (kind) {
    case 'RACK_SLOT':
      return 0x6366f1;
    case 'HANDOVER':
      return 0x06b6d4;
    case 'CHARGER':
      return 0x22c55e;
    case 'ELEVATOR':
      return 0xa855f7;
    default:
      return 0x475569;
  }
}

function zoneColor(kind: ZoneKind): number {
  switch (kind) {
    case 'SAFE_AREA':
      return 0xef4444;
    case 'NO_GO':
      return 0xf97316;
    case 'SPEED_LIMIT':
      return 0xeab308;
  }
}

export function FactoryStage({
  devices,
  selectedId,
  moveTarget,
  map,
  activeSubMapId,
  studioMode,
  studioTool,
  edgeFromNodeId,
  zoneCornerA,
  onSelectDevice,
  onPickFloorPoint,
  onStudioClickFloor,
  onStudioClickNode,
}: Props) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const camRef = useRef<Camera>(defaultCamera());
  const stateRef = useRef({
    devices,
    selectedId,
    moveTarget,
    map,
    activeSubMapId,
    studioMode,
    studioTool,
    edgeFromNodeId,
    zoneCornerA,
    onSelectDevice,
    onPickFloorPoint,
    onStudioClickFloor,
    onStudioClickNode,
  });

  stateRef.current = {
    devices,
    selectedId,
    moveTarget,
    map,
    activeSubMapId,
    studioMode,
    studioTool,
    edgeFromNodeId,
    zoneCornerA,
    onSelectDevice,
    onPickFloorPoint,
    onStudioClickFloor,
    onStudioClickNode,
  };

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    let destroyed = false;
    const app = new Application();
    const deviceNodes = new Map<string, RenderNode>();

    const gridG = new Graphics();
    const zoneG = new Graphics();
    const mapG = new Graphics();
    const targetG = new Graphics();
    const zoneLabelLayer = new Container();
    const deviceLayer = new Container();

    const zoneLabels = new Map<string, Text>();

    let dragging = false;
    let dragMoved = false;
    let lastClientX = 0;
    let lastClientY = 0;

    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const rect = host.getBoundingClientRect();
      const factor = e.deltaY < 0 ? 1.15 : 1 / 1.15;
      camRef.current = zoomAt(
        camRef.current,
        factor,
        e.clientX - rect.left,
        e.clientY - rect.top,
        rect.width,
        rect.height,
      );
    };

    const onPointerDown = (e: PointerEvent) => {
      dragging = true;
      dragMoved = false;
      lastClientX = e.clientX;
      lastClientY = e.clientY;
    };

    const onPointerMove = (e: PointerEvent) => {
      if (!dragging) return;
      const dx = e.clientX - lastClientX;
      const dy = e.clientY - lastClientY;
      if (Math.abs(dx) > 3 || Math.abs(dy) > 3) dragMoved = true;
      if (!dragMoved) return;
      lastClientX = e.clientX;
      lastClientY = e.clientY;
      camRef.current = {
        ...camRef.current,
        centerX: camRef.current.centerX - dx / camRef.current.scale,
        centerY: camRef.current.centerY + dy / camRef.current.scale,
      };
    };

    const onPointerUp = (e: PointerEvent) => {
      const wasDrag = dragMoved;
      dragging = false;
      if (wasDrag || e.button !== 0) return;

      const st = stateRef.current;
      const rect = host.getBoundingClientRect();
      const sx = e.clientX - rect.left;
      const sy = e.clientY - rect.top;

      // Studio Add-Edge tool hits map nodes first.
      if (st.studioMode && st.studioTool === 'add_edge' && st.map) {
        let hitNode: MapNode | null = null;
        let best = 18;
        for (const n of st.map.nodes) {
          if (n.subMapId !== st.activeSubMapId) continue;
          const sp = worldToScreen(n.xMm, n.yMm, camRef.current, rect.width, rect.height);
          const d = Math.hypot(sp.x - sx, sp.y - sy);
          if (d < best) {
            best = d;
            hitNode = n;
          }
        }
        if (hitNode) {
          st.onStudioClickNode(hitNode);
          return;
        }
      }

      if (st.studioMode && (st.studioTool === 'add_node' || st.studioTool === 'add_zone')) {
        const w = screenToWorld(sx, sy, camRef.current, rect.width, rect.height);
        st.onStudioClickFloor({ x: snapMM(w.x, 500), y: snapMM(w.y, 500) });
        return;
      }

      // Hit-test devices in Ops / Select mode.
      let hitId: string | null = null;
      let bestDist = 26;
      for (const dev of st.devices) {
        const pos = deviceWorldPosition(dev, st.map?.frames);
        const sp = worldToScreen(pos.x, pos.y, camRef.current, rect.width, rect.height);
        const d = Math.hypot(sp.x - sx, sp.y - sy);
        if (d < bestDist) {
          bestDist = d;
          hitId = dev.ref.id;
        }
      }
      if (hitId) {
        st.onSelectDevice(hitId);
        return;
      }

      const w = screenToWorld(sx, sy, camRef.current, rect.width, rect.height);
      st.onPickFloorPoint({ x: snapMM(w.x, 100), y: snapMM(w.y, 100) });
    };

    void app
      .init({
        resizeTo: host,
        background: '#0b101b',
        antialias: true,
        resolution: window.devicePixelRatio || 1,
        autoDensity: true,
      })
      .then(() => {
        if (destroyed) {
          app.destroy(true, { children: true });
          return;
        }
        host.appendChild(app.canvas);
        app.stage.addChild(gridG, zoneG, mapG, zoneLabelLayer, targetG, deviceLayer);

        host.addEventListener('wheel', onWheel, { passive: false });
        host.addEventListener('pointerdown', onPointerDown);
        window.addEventListener('pointermove', onPointerMove);
        window.addEventListener('pointerup', onPointerUp);

        app.ticker.add(() => {
          const st = stateRef.current;
          const w = app.screen.width;
          const h = app.screen.height;
          const cam = camRef.current;

          // 1. Metric grid
          gridG.clear();
          const tl = screenToWorld(0, 0, cam, w, h);
          const br = screenToWorld(w, h, cam, w, h);
          const step = cam.scale < 0.025 ? 2000 : 1000;
          const minX = Math.floor(tl.x / step) * step;
          const maxX = Math.ceil(br.x / step) * step;
          const minY = Math.floor(br.y / step) * step;
          const maxY = Math.ceil(tl.y / step) * step;

          for (let gx = minX; gx <= maxX; gx += step) {
            const p = worldToScreen(gx, 0, cam, w, h);
            const isAxis = gx === 0;
            gridG.moveTo(p.x, 0).lineTo(p.x, h).stroke({
              color: isAxis ? 0x334155 : 0x172033,
              width: isAxis ? 1.5 : 1,
            });
          }
          for (let gy = minY; gy <= maxY; gy += step) {
            const p = worldToScreen(0, gy, cam, w, h);
            const isAxis = gy === 0;
            gridG.moveTo(0, p.y).lineTo(w, p.y).stroke({
              color: isAxis ? 0x334155 : 0x172033,
              width: isAxis ? 1.5 : 1,
            });
          }

          // 2. Render Zones, Edges, and Nodes from Spatial Engine map (or fallback aisle frame)
          zoneG.clear();
          mapG.clear();
          const activeZones = new Set<string>();

          if (st.map) {
            const nodeMap = new Map<string, MapNode>();
            for (const n of st.map.nodes) nodeMap.set(n.id, n);

            // Zones / SafeAreas
            for (const z of st.map.zones) {
              if (z.subMapId !== st.activeSubMapId || z.polygon.length < 3) continue;
              activeZones.add(z.id);
              const color = zoneColor(z.kind);
              const pts = z.polygon.map((p) => worldToScreen(p.x, p.y, cam, w, h));
              zoneG.moveTo(pts[0].x, pts[0].y);
              for (let i = 1; i < pts.length; i++) zoneG.lineTo(pts[i].x, pts[i].y);
              zoneG
                .closePath()
                .fill({ color, alpha: 0.14 })
                .stroke({ color, alpha: 0.75, width: 1.5 });

              let lbl = zoneLabels.get(z.id);
              if (!lbl) {
                lbl = new Text({
                  text: z.name,
                  style: { fill: '#fca5a5', fontSize: 10, fontFamily: 'ui-monospace, monospace', fontWeight: '600' },
                });
                zoneLabelLayer.addChild(lbl);
                zoneLabels.set(z.id, lbl);
              }
              lbl.text = z.safetyZone ? `${z.name} [${z.safetyZone}]` : z.name;
              lbl.position.set(pts[0].x + 6, Math.min(...pts.map((p) => p.y)) + 4);
            }

            // Edges
            for (const e of st.map.edges) {
              if (e.subMapId !== st.activeSubMapId) continue;
              const from = nodeMap.get(e.from);
              const to = nodeMap.get(e.to);
              if (!from || !to || from.subMapId !== to.subMapId) continue;
              const p1 = worldToScreen(from.xMm, from.yMm, cam, w, h);
              const p2 = worldToScreen(to.xMm, to.yMm, cam, w, h);
              const isHandover = from.kind === 'HANDOVER' || to.kind === 'HANDOVER';
              mapG.moveTo(p1.x, p1.y).lineTo(p2.x, p2.y).stroke({
                color: isHandover ? 0x06b6d4 : 0x334155,
                alpha: isHandover ? 0.85 : 0.9,
                width: isHandover ? 2.5 : 1.5,
              });
              if (!e.bidirectional) {
                const mx = (p1.x + p2.x) / 2;
                const my = (p1.y + p2.y) / 2;
                const ang = Math.atan2(p2.y - p1.y, p2.x - p1.x);
                mapG
                  .moveTo(mx, my)
                  .lineTo(mx - 8 * Math.cos(ang - 0.5), my - 8 * Math.sin(ang - 0.5))
                  .moveTo(mx, my)
                  .lineTo(mx - 8 * Math.cos(ang + 0.5), my - 8 * Math.sin(ang + 0.5))
                  .stroke({ color: 0x38bdf8, width: 1.5 });
              }
            }

            // Nodes
            for (const n of st.map.nodes) {
              if (n.subMapId !== st.activeSubMapId) continue;
              const p = worldToScreen(n.xMm, n.yMm, cam, w, h);
              const c = nodeColor(n.kind);
              const isEdgeOrigin = st.edgeFromNodeId === n.id;
              if (n.kind === 'RACK_SLOT') {
                const sz = Math.max(8, 360 * cam.scale);
                mapG
                  .roundRect(p.x - sz / 2, p.y - sz / 2, sz, sz, 3)
                  .fill({ color: c, alpha: 0.2 })
                  .stroke({ color: isEdgeOrigin ? 0xfacc15 : c, width: isEdgeOrigin ? 2 : 1 });
              } else {
                const r = n.kind === 'HANDOVER' || n.kind === 'ELEVATOR' ? 6 : 4;
                mapG
                  .circle(p.x, p.y, r)
                  .fill({ color: c, alpha: 0.9 })
                  .stroke({ color: isEdgeOrigin ? 0xfacc15 : 0x0f172a, width: isEdgeOrigin ? 2.5 : 1 });
              }
            }
          } else {
            // Fallback visual rail before any map is published
            const laneTop = worldToScreen(ASRS_VISUAL_OFFSET_X_MM - 1100, 12000, cam, w, h);
            const laneBot = worldToScreen(ASRS_VISUAL_OFFSET_X_MM + 1100, -500, cam, w, h);
            zoneG
              .roundRect(laneTop.x, laneTop.y, laneBot.x - laneTop.x, laneBot.y - laneTop.y, 6)
              .fill({ color: 0x111a2e, alpha: 0.7 })
              .stroke({ color: 0x263554, width: 1.5 });
          }

          for (const [id, lbl] of zoneLabels) {
            if (!activeZones.has(id)) {
              zoneLabelLayer.removeChild(lbl);
              lbl.destroy();
              zoneLabels.delete(id);
            }
          }

          // 3. Draw target crosshair or first SafeArea corner marker
          targetG.clear();
          if (!st.studioMode && st.moveTarget) {
            const tp = worldToScreen(st.moveTarget.x, st.moveTarget.y, cam, w, h);
            targetG
              .circle(tp.x, tp.y, 10)
              .stroke({ color: 0xfacc15, width: 1.5 })
              .moveTo(tp.x - 14, tp.y)
              .lineTo(tp.x + 14, tp.y)
              .moveTo(tp.x, tp.y - 14)
              .lineTo(tp.x, tp.y + 14)
              .stroke({ color: 0xfacc15, width: 1 });
          }
          if (st.studioMode && st.zoneCornerA) {
            const zp = worldToScreen(st.zoneCornerA.x, st.zoneCornerA.y, cam, w, h);
            targetG.circle(zp.x, zp.y, 7).stroke({ color: 0xef4444, width: 2 });
          }

          // 4. Sync & interpolate live devices via Affine frames
          const seen = new Set<string>();
          for (const dev of st.devices) {
            const id = dev.ref.id;
            seen.add(id);
            const target = deviceWorldPosition(dev, st.map?.frames);
            let node = deviceNodes.get(id);
            if (!node) {
              const container = new Container();
              const body = new Graphics();
              const label = new Text({
                text: id,
                style: { fill: '#f8fafc', fontSize: 11, fontFamily: 'ui-monospace, monospace', fontWeight: '700' },
              });
              const subLabel = new Text({
                text: '',
                style: { fill: '#94a3b8', fontSize: 10, fontFamily: 'ui-monospace, monospace' },
              });
              container.addChild(body, label, subLabel);
              deviceLayer.addChild(container);
              node = { container, body, label, subLabel, curX: target.x, curY: target.y, curZ: target.z };
              deviceNodes.set(id, node);
            }

            node.curX += (target.x - node.curX) * 0.28;
            node.curY += (target.y - node.curY) * 0.28;
            node.curZ += (target.z - node.curZ) * 0.28;

            const sp = worldToScreen(node.curX, node.curY, cam, w, h);
            const isSelected = st.selectedId === id;
            const color = statusColor(dev.online, dev.telemetry?.status);
            const lifted = Boolean(dev.telemetry?.lifted);
            const isASRS = dev.ref.class === 'asrs';

            node.container.position.set(sp.x, sp.y);
            node.body.clear();

            if (isSelected) {
              node.body.circle(0, 0, isASRS ? 26 : 22).stroke({ color: 0xfacc15, width: 2 });
            }

            if (isASRS) {
              node.body
                .roundRect(-24, -12, 48, 24, 5)
                .fill({ color, alpha: 0.25 })
                .stroke({ color, width: 2 });
              if (lifted) {
                node.body.roundRect(-9, -7, 18, 14, 2).fill({ color: 0xf59e0b });
              }
              const zPct = Math.min(1, Math.max(0, node.curZ / 6000));
              node.body
                .rect(28, -14, 5, 28)
                .fill({ color: 0x1e293b })
                .rect(28, 14 - 28 * zPct, 5, 28 * zPct)
                .fill({ color: 0x38bdf8 });
              node.label.position.set(-24, -28);
              node.subLabel.text = `W(${Math.round(node.curX)},${Math.round(node.curY)}) Z:${Math.round(node.curZ)}`;
              node.subLabel.position.set(-42, 15);
            } else {
              node.body
                .roundRect(-14, -14, 28, 28, 5)
                .fill({ color, alpha: 0.25 })
                .stroke({ color, width: 2 });
              if (lifted) {
                node.body.roundRect(-7, -7, 14, 14, 2).fill({ color: 0xf59e0b });
              }
              node.label.position.set(-26, -30);
              node.subLabel.text = `(${Math.round(node.curX)},${Math.round(node.curY)})`;
              node.subLabel.position.set(-34, 16);
            }
          }

          for (const [id, node] of deviceNodes) {
            if (!seen.has(id)) {
              deviceLayer.removeChild(node.container);
              node.container.destroy({ children: true });
              deviceNodes.delete(id);
            }
          }
        });
      });

    return () => {
      destroyed = true;
      host.removeEventListener('wheel', onWheel);
      host.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('pointermove', onPointerMove);
      window.removeEventListener('pointerup', onPointerUp);
      if (app.renderer) {
        app.destroy(true, { children: true });
      }
    };
  }, []);

  const hint = studioMode
    ? studioTool === 'add_node'
      ? 'Studio: Click lên bản đồ để thêm Node (snap 500mm)'
      : studioTool === 'add_edge'
        ? edgeFromNodeId
          ? `Studio: Chọn Node đích nối từ ${edgeFromNodeId}`
          : 'Studio: Click Node nguồn để nối cạnh Edge'
        : studioTool === 'add_zone'
          ? zoneCornerA
            ? 'Studio: Click góc đối diện để đóng khung SafeArea'
            : 'Studio: Click góc thứ 1 để vẽ vùng SafeArea'
          : 'Studio: Kéo dịch · Cuộn zoom · Chọn công cụ vẽ bên phải'
    : 'Kéo dịch bản đồ · Cuộn zoom · Click sàn chọn tọa độ MOVE · Vị trí đã quy đổi Affine';

  return (
    <div className="stage-wrap">
      <div className="stage-canvas" ref={hostRef} />
      <div className="stage-hud">
        <span>{hint}</span>
        <button className="btn btn-ghost" onClick={() => (camRef.current = defaultCamera())} type="button">
          Reset góc nhìn
        </button>
      </div>
    </div>
  );
}
