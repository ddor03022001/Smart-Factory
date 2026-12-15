import { describe, expect, it } from 'vitest';
import { localToFloor, localToWarehouse, rigidMatrix, selectLayerFrame } from './affine';
import type { DeviceLayer, WarehouseMap } from '../types/spatial';

describe('6-DOF layer affine transforms', () => {
  const layers: DeviceLayer[] = [
    {
      id: 'layer-asrs',
      deviceClass: 'asrs',
      controlMode: 'VENDOR_MANAGED',
      enabled: true,
      bindings: [],
      frames: [
        {
          deviceId: 'GANTRY_001',
          floorId: 'F1',
          calibrationMode: 'MANUAL_RIGID',
          matrix: rigidMatrix(1500, 500, 0),
          tzMm: 100,
        },
      ],
    },
    {
      id: 'layer-shuttle',
      deviceClass: 'shuttle',
      controlMode: 'DIRECT',
      enabled: true,
      bindings: [],
      frames: [
        {
          floorId: 'F1',
          calibrationMode: 'MANUAL_RIGID',
          matrix: rigidMatrix(1000, 2000, 90),
        },
      ],
    },
  ];

  it('prefers deviceId match over deviceClass match and skips disabled layers', () => {
    expect(selectLayerFrame(layers, 'asrs', 'GANTRY_001', 'F1')?.deviceId).toBe('GANTRY_001');
    expect(selectLayerFrame(layers, 'shuttle', 'SHUTTLE_001', 'F1')?.floorId).toBe('F1');
    expect(selectLayerFrame(layers, 'amr', 'AMR_1', 'F1')).toBeNull();

    const disabled = layers.map((l) => ({ ...l, enabled: false }));
    expect(selectLayerFrame(disabled, 'asrs', 'GANTRY_001', 'F1')).toBeNull();
  });

  it('applies 6-DOF matrix, 90deg rotation, Z offset, and floor elevation accurately', () => {
    const f1 = layers[0].frames[0];
    expect(localToFloor(f1, { x: 0, y: 1200, z: 400 })).toEqual({ x: 1500, y: 1700, z: 500 });

    const f2 = layers[1].frames[0];
    const p2 = localToFloor(f2, { x: 100, y: 0, z: 0 });
    expect(p2.x).toBeCloseTo(1000, 5);
    expect(p2.y).toBeCloseTo(2100, 5);

    const map: WarehouseMap = {
      id: 'w1',
      warehouseId: 'WH_01',
      name: 'WH',
      version: 1,
      status: 'PUBLISHED',
      floors: [{ id: 'F1', name: 'F1', floor: 1, zMm: 200, widthMm: 10000, heightMm: 10000 }],
      locations: [],
      elevators: [],
      zones: [],
      layers,
      createdAt: '',
      updatedAt: '',
    };
    const whPt = localToWarehouse(map, 'asrs', 'GANTRY_001', 'F1', { x: 0, y: 1200, z: 400 });
    expect(whPt).toEqual({ x: 1500, y: 1700, z: 700 });
  });
});
