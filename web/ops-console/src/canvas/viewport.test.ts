import { describe, expect, it } from 'vitest';
import {
  ASRS_VISUAL_OFFSET_X_MM,
  defaultCamera,
  deviceWorldPosition,
  screenToWorld,
  snapMM,
  worldToScreen,
  zoomAt,
} from './viewport';

describe('viewport coordinate transforms', () => {
  it('round-trips worldToScreen and screenToWorld', () => {
    const cam = defaultCamera();
    const s = worldToScreen(3500, 1200, cam, 1000, 600);
    const w = screenToWorld(s.x, s.y, cam, 1000, 600);
    expect(w.x).toBeCloseTo(3500, 5);
    expect(w.y).toBeCloseTo(1200, 5);
  });

  it('keeps cursor world coordinate fixed when zooming', () => {
    const cam = defaultCamera();
    const pivotX = 320;
    const pivotY = 180;
    const before = screenToWorld(pivotX, pivotY, cam, 1000, 600);
    const zoomed = zoomAt(cam, 1.4, pivotX, pivotY, 1000, 600);
    const after = screenToWorld(pivotX, pivotY, zoomed, 1000, 600);
    expect(after.x).toBeCloseTo(before.x, 4);
    expect(after.y).toBeCloseTo(before.y, 4);
    expect(zoomed.scale).toBeGreaterThan(cam.scale);
  });

  it('offsets AS/RS aisle when no WarehouseMap is loaded yet', () => {
    const pos = deviceWorldPosition({
      ref: { site: 'S', zone: 'Z', class: 'asrs', id: 'GANTRY_001' },
      online: true,
      lastSeen: '',
      telemetry: {
        deviceId: 'GANTRY_001',
        status: 'IDLE',
        xMm: 0,
        yMm: 2500,
        zMm: 1200,
        lifted: false,
        battery: 100,
        stopped: true,
        ts: '',
      },
    });
    expect(pos.x).toBe(ASRS_VISUAL_OFFSET_X_MM);
    expect(pos.y).toBe(2500);
    expect(pos.z).toBe(1200);
    expect(snapMM(1249)).toBe(1200);
    expect(snapMM(1251)).toBe(1300);
  });
});
