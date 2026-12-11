import { useEffect, useRef } from 'react';
import { Application, Container, Graphics, Text } from 'pixi.js';
import type { Device, DeviceStatus } from '../types/canonical';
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

interface Props {
  devices: Device[];
  selectedId: string | null;
  moveTarget: Point2D | null;
  onSelectDevice: (id: string) => void;
  onPickFloorPoint: (pt: Point2D) => void;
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

export function FactoryStage({
  devices,
  selectedId,
  moveTarget,
  onSelectDevice,
  onPickFloorPoint,
}: Props) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const camRef = useRef<Camera>(defaultCamera());
  const devicesRef = useRef<Device[]>(devices);
  const selectedRef = useRef<string | null>(selectedId);
  const targetRef = useRef<Point2D | null>(moveTarget);
  const callbacksRef = useRef({ onSelectDevice, onPickFloorPoint });

  devicesRef.current = devices;
  selectedRef.current = selectedId;
  targetRef.current = moveTarget;
  callbacksRef.current = { onSelectDevice, onPickFloorPoint };

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    let destroyed = false;
    const app = new Application();
    const nodes = new Map<string, RenderNode>();

    const gridG = new Graphics();
    const aisleG = new Graphics();
    const targetG = new Graphics();
    const deviceLayer = new Container();

    const aisleLabel = new Text({
      text: 'AS/RS AISLE (Y / Z)',
      style: { fill: '#64748b', fontSize: 11, fontFamily: 'ui-monospace, monospace', fontWeight: '600' },
    });
    const floorLabel = new Text({
      text: 'SHUTTLE / AMR FLOOR (X / Y mm)',
      style: { fill: '#64748b', fontSize: 11, fontFamily: 'ui-monospace, monospace', fontWeight: '600' },
    });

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

      const rect = host.getBoundingClientRect();
      const sx = e.clientX - rect.left;
      const sy = e.clientY - rect.top;

      // Hit-test devices first (within 24 px)
      let hitId: string | null = null;
      let bestDist = 26;
      for (const dev of devicesRef.current) {
        const pos = deviceWorldPosition(dev);
        const sp = worldToScreen(pos.x, pos.y, camRef.current, rect.width, rect.height);
        const d = Math.hypot(sp.x - sx, sp.y - sy);
        if (d < bestDist) {
          bestDist = d;
          hitId = dev.ref.id;
        }
      }
      if (hitId) {
        callbacksRef.current.onSelectDevice(hitId);
        return;
      }

      const w = screenToWorld(sx, sy, camRef.current, rect.width, rect.height);
      callbacksRef.current.onPickFloorPoint({ x: snapMM(w.x, 100), y: snapMM(w.y, 100) });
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
        app.stage.addChild(gridG, aisleG, aisleLabel, floorLabel, targetG, deviceLayer);

        host.addEventListener('wheel', onWheel, { passive: false });
        host.addEventListener('pointerdown', onPointerDown);
        window.addEventListener('pointermove', onPointerMove);
        window.addEventListener('pointerup', onPointerUp);

        app.ticker.add(() => {
          const w = app.screen.width;
          const h = app.screen.height;
          const cam = camRef.current;

          // 1. Draw metric grid (1000 mm = 1 m)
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

          // 2. Draw AS/RS rack aisle frame on the left (visual lane at ASRS_VISUAL_OFFSET_X_MM)
          aisleG.clear();
          const laneTop = worldToScreen(ASRS_VISUAL_OFFSET_X_MM - 1100, 12000, cam, w, h);
          const laneBot = worldToScreen(ASRS_VISUAL_OFFSET_X_MM + 1100, -500, cam, w, h);
          const laneW = laneBot.x - laneTop.x;
          const laneH = laneBot.y - laneTop.y;
          aisleG
            .roundRect(laneTop.x, laneTop.y, laneW, laneH, 6)
            .fill({ color: 0x111a2e, alpha: 0.7 })
            .stroke({ color: 0x263554, width: 1.5 });
          // Center crane rail
          const railTop = worldToScreen(ASRS_VISUAL_OFFSET_X_MM, 11800, cam, w, h);
          const railBot = worldToScreen(ASRS_VISUAL_OFFSET_X_MM, -300, cam, w, h);
          aisleG.moveTo(railTop.x, railTop.y).lineTo(railBot.x, railBot.y).stroke({
            color: 0x38bdf8,
            alpha: 0.35,
            width: 2,
          });
          aisleLabel.position.set(laneTop.x + 6, laneTop.y + 6);

          const floorOrig = worldToScreen(200, 11800, cam, w, h);
          floorLabel.position.set(floorOrig.x, Math.max(12, Math.min(h - 24, floorOrig.y)));

          // 3. Draw click-to-move target crosshair
          targetG.clear();
          if (targetRef.current) {
            const tp = worldToScreen(targetRef.current.x, targetRef.current.y, cam, w, h);
            targetG
              .circle(tp.x, tp.y, 10)
              .stroke({ color: 0xfacc15, width: 1.5 })
              .moveTo(tp.x - 14, tp.y)
              .lineTo(tp.x + 14, tp.y)
              .moveTo(tp.x, tp.y - 14)
              .lineTo(tp.x, tp.y + 14)
              .stroke({ color: 0xfacc15, width: 1 });
          }

          // 4. Sync & interpolate device sprites
          const seen = new Set<string>();
          for (const dev of devicesRef.current) {
            const id = dev.ref.id;
            seen.add(id);
            const target = deviceWorldPosition(dev);
            let node = nodes.get(id);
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
              nodes.set(id, node);
            }

            // Smooth interpolation at 60 FPS
            node.curX += (target.x - node.curX) * 0.28;
            node.curY += (target.y - node.curY) * 0.28;
            node.curZ += (target.z - node.curZ) * 0.28;

            const sp = worldToScreen(node.curX, node.curY, cam, w, h);
            const isSelected = selectedRef.current === id;
            const color = statusColor(dev.online, dev.telemetry?.status);
            const lifted = Boolean(dev.telemetry?.lifted);
            const isASRS = dev.ref.class === 'asrs';

            node.container.position.set(sp.x, sp.y);
            node.body.clear();

            if (isSelected) {
              node.body.circle(0, 0, isASRS ? 26 : 22).stroke({ color: 0xfacc15, width: 2 });
            }

            if (isASRS) {
              // AS/RS Crane gantry bridge + lifter Z height indicator
              node.body
                .roundRect(-24, -12, 48, 24, 5)
                .fill({ color, alpha: 0.25 })
                .stroke({ color, width: 2 });
              if (lifted) {
                node.body.roundRect(-9, -7, 18, 14, 2).fill({ color: 0xf59e0b });
              }
              // Z elevation mini-bar on the right side of the crane
              const zPct = Math.min(1, Math.max(0, node.curZ / 6000));
              node.body
                .rect(28, -14, 5, 28)
                .fill({ color: 0x1e293b })
                .rect(28, 14 - 28 * zPct, 5, 28 * zPct)
                .fill({ color: 0x38bdf8 });
              node.label.position.set(-24, -28);
              node.subLabel.text = `Y:${Math.round(node.curY)} Z:${Math.round(node.curZ)}`;
              node.subLabel.position.set(-24, 15);
            } else {
              // 4-Way Shuttle square body + corner wheels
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

          for (const [id, node] of nodes) {
            if (!seen.has(id)) {
              deviceLayer.removeChild(node.container);
              node.container.destroy({ children: true });
              nodes.delete(id);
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

  const resetView = () => {
    camRef.current = defaultCamera();
  };

  return (
    <div className="stage-wrap">
      <div className="stage-canvas" ref={hostRef} />
      <div className="stage-hud">
        <span>Kéo để dịch bản đồ · Cuộn chuột để phóng to/nhỏ · Click sàn chọn tọa độ MOVE</span>
        <button className="btn btn-ghost" onClick={resetView} type="button">
          Reset góc nhìn
        </button>
      </div>
    </div>
  );
}
