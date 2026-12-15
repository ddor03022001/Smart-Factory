import { describe, expect, it } from 'vitest';
import { applyAffine, selectFrame } from './affine';
import type { AffineFrame } from '../types/spatial';

describe('affine frame transforms', () => {
  const frames: AffineFrame[] = [
    { id: 'asrs', deviceClass: 'asrs', txMm: -3000, tyMm: 500, tzMm: 100, rotDeg: 0, scaleX: 1, scaleY: 1 },
    { id: 'SHUTTLE_002', deviceClass: 'shuttle', txMm: 1000, tyMm: 2000, tzMm: 0, rotDeg: 90, scaleX: 1, scaleY: 1 },
  ];

  it('prefers deviceId match over deviceClass match', () => {
    expect(selectFrame(frames, 'shuttle', 'SHUTTLE_002')?.id).toBe('SHUTTLE_002');
    expect(selectFrame(frames, 'asrs', 'GANTRY_001')?.id).toBe('asrs');
    expect(selectFrame(frames, 'amr', 'AMR_1')).toBeNull();
  });

  it('applies translation, 90deg rotation, and Z offset accurately', () => {
    const p1 = applyAffine(frames[0], { x: 0, y: 1200, z: 400 });
    expect(p1).toEqual({ x: -3000, y: 1700, z: 500 });

    const p2 = applyAffine(frames[1], { x: 100, y: 0, z: 0 });
    expect(p2.x).toBeCloseTo(1000, 5);
    expect(p2.y).toBeCloseTo(2100, 5);
  });
});
