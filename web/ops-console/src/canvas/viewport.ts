import type { Device } from '../types/canonical';
import type { AffineFrame } from '../types/spatial';
import { applyAffine, selectFrame } from './affine';

export interface Camera {
  /** World X (mm) currently mapped to screen center */
  centerX: number;
  /** World Y (mm) currently mapped to screen center */
  centerY: number;
  /** Pixels per millimeter */
  scale: number;
}

export interface Point2D {
  x: number;
  y: number;
}

export const MIN_SCALE = 0.012;
export const MAX_SCALE = 0.25;

/** Temporary visual X offset (mm) separating the AS/RS crane aisle from the shuttle floor prior to Phase 3 Affine Spatial Engine. */
export const ASRS_VISUAL_OFFSET_X_MM = -3200;

export function defaultCamera(): Camera {
  return { centerX: 1200, centerY: 3000, scale: 0.055 };
}

/** Converts factory world coordinates (mm, +Y up) to canvas screen pixels (+Y down). */
export function worldToScreen(
  worldX: number,
  worldY: number,
  cam: Camera,
  width: number,
  height: number,
): Point2D {
  return {
    x: width / 2 + (worldX - cam.centerX) * cam.scale,
    y: height / 2 - (worldY - cam.centerY) * cam.scale,
  };
}

/** Converts canvas screen pixels back to factory world coordinates (mm). */
export function screenToWorld(
  screenX: number,
  screenY: number,
  cam: Camera,
  width: number,
  height: number,
): Point2D {
  return {
    x: cam.centerX + (screenX - width / 2) / cam.scale,
    y: cam.centerY - (screenY - height / 2) / cam.scale,
  };
}

/** Zooms camera around a fixed screen pivot so the point under the cursor stays stationary. */
export function zoomAt(
  cam: Camera,
  factor: number,
  pivotScreenX: number,
  pivotScreenY: number,
  width: number,
  height: number,
): Camera {
  const before = screenToWorld(pivotScreenX, pivotScreenY, cam, width, height);
  const nextScale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, cam.scale * factor));
  const next: Camera = { ...cam, scale: nextScale };
  const after = screenToWorld(pivotScreenX, pivotScreenY, next, width, height);
  return {
    centerX: next.centerX + (before.x - after.x),
    centerY: next.centerY + (before.y - after.y),
    scale: nextScale,
  };
}

/** Returns the Factory World coordinates (mm) for a device using map Affine frames when available. */
export function deviceWorldPosition(
  device: Device,
  frames?: AffineFrame[],
): { x: number; y: number; z: number } {
  const local = {
    x: device.telemetry?.xMm ?? 0,
    y: device.telemetry?.yMm ?? 0,
    z: device.telemetry?.zMm ?? 0,
  };
  const frame = selectFrame(frames, device.ref.class, device.ref.id);
  if (frame) {
    return applyAffine(frame, local);
  }
  if (device.ref.class === 'asrs') {
    return { x: local.x + ASRS_VISUAL_OFFSET_X_MM, y: local.y, z: local.z };
  }
  return local;
}

export function snapMM(v: number, step = 100): number {
  return Math.round(v / step) * step;
}
