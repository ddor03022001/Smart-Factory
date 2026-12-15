import type { AffineFrame, Point3D } from '../types/spatial';

export const IDENTITY_FRAME: AffineFrame = {
  id: 'world',
  deviceClass: '',
  txMm: 0,
  tyMm: 0,
  tzMm: 0,
  rotDeg: 0,
  scaleX: 1,
  scaleY: 1,
};

/** Selects exact deviceId frame first, then deviceClass frame, else identity. */
export function selectFrame(
  frames: AffineFrame[] | undefined,
  deviceClass: string,
  deviceId: string,
): AffineFrame | null {
  if (!frames || frames.length === 0) return null;
  const byId = frames.find((f) => f.id === deviceId);
  if (byId) return byId;
  const byClass = frames.find((f) => f.deviceClass === deviceClass || f.id === deviceClass);
  return byClass ?? null;
}

/** Transforms device-local 3D mm coordinates into Factory World Frame (matches Go spatial.Frame.LocalToWorld). */
export function applyAffine(frame: AffineFrame, local: Point3D): Point3D {
  const sx = frame.scaleX || 1;
  const sy = frame.scaleY || 1;
  const rad = (frame.rotDeg * Math.PI) / 180;
  const cos = Math.cos(rad);
  const sin = Math.sin(rad);
  const lx = local.x * sx;
  const ly = local.y * sy;
  return {
    x: cos * lx - sin * ly + frame.txMm,
    y: sin * lx + cos * ly + frame.tyMm,
    z: local.z + frame.tzMm,
  };
}
