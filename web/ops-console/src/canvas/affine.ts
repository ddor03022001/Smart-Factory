import type {
  DeviceLayer,
  Floor,
  LayerFrame,
  Matrix2D,
  Point2D,
  Point3D,
  WarehouseMap,
} from '../types/spatial';

export const IDENTITY_MATRIX: Matrix2D = { a: 1, b: 0, tx: 0, c: 0, d: 1, ty: 0 };

/** Builds a rigid 2D translation + CCW rotation matrix (mm, degrees). */
export function rigidMatrix(tx: number, ty: number, rotDeg: number): Matrix2D {
  const rad = (rotDeg * Math.PI) / 180;
  const cos = Math.cos(rad);
  const sin = Math.sin(rad);
  return { a: cos, b: -sin, tx, c: sin, d: cos, ty };
}

/** Evaluates a lossless 6-DOF 2D affine matrix directly. */
export function applyMatrix2D(m: Matrix2D, pt: Point2D): Point2D {
  return {
    x: m.a * pt.x + m.b * pt.y + m.tx,
    y: m.c * pt.x + m.d * pt.y + m.ty,
  };
}

/** Applies a LayerFrame to map device-local 3D coordinates (mm) into Floor Frame (mm). */
export function localToFloor(frame: LayerFrame, local: Point3D): Point3D {
  const p2 = applyMatrix2D(frame.matrix, { x: local.x, y: local.y });
  return { x: p2.x, y: p2.y, z: local.z + (frame.tzMm ?? 0) };
}

/** Maps a Floor Frame 3D point (mm) into Warehouse Frame (mm). */
export function floorToWarehouse(floor: Floor, pt: Point3D): Point3D {
  const m = rigidMatrix(floor.originOffset?.x ?? 0, floor.originOffset?.y ?? 0, floor.rotDeg ?? 0);
  const p2 = applyMatrix2D(m, { x: pt.x, y: pt.y });
  return { x: p2.x, y: p2.y, z: pt.z + floor.zMm };
}

/**
 * Selects the best matching LayerFrame across enabled Tier-3 DeviceLayers for (deviceClass, deviceId, floorId).
 * Priority matches Go WarehouseMap.FrameFor: (deviceId, floorId) -> (deviceClass, floorId).
 */
export function selectLayerFrame(
  layers: DeviceLayer[] | undefined,
  deviceClass: string,
  deviceId: string,
  floorId: string,
): LayerFrame | null {
  if (!layers || layers.length === 0) return null;
  if (deviceId) {
    for (const ly of layers) {
      if (!ly.enabled) continue;
      const fr = ly.frames.find((f) => f.deviceId === deviceId && f.floorId === floorId);
      if (fr) return fr;
    }
  }
  if (deviceClass) {
    for (const ly of layers) {
      if (!ly.enabled || ly.deviceClass !== deviceClass) continue;
      const fr = ly.frames.find((f) => !f.deviceId && f.floorId === floorId);
      if (fr) return fr;
    }
  }
  return null;
}

/** Transforms device-local 3D mm coordinates into Warehouse Frame (mm) using map layers & floor frame. */
export function localToWarehouse(
  map: WarehouseMap | null | undefined,
  deviceClass: string,
  deviceId: string,
  floorId: string,
  local: Point3D,
): Point3D | null {
  if (!map) return null;
  const floor = map.floors.find((f) => f.id === floorId);
  if (!floor) return null;
  const frame = selectLayerFrame(map.layers, deviceClass, deviceId, floorId);
  if (!frame) return null;
  return floorToWarehouse(floor, localToFloor(frame, local));
}
