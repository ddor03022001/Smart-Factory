import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  fetchActiveWarehouseMap,
  fetchWarehouseLocations,
  generateWarehouseMap,
  publishWarehouseMap,
} from './spatial';

afterEach(() => {
  vi.restoreAllMocks();
});

function mockFetch(status: number, body: unknown) {
  return vi.spyOn(globalThis, 'fetch').mockResolvedValue({
    ok: status >= 200 && status < 300,
    status,
    text: async () => (body === undefined ? '' : JSON.stringify(body)),
  } as Response);
}

describe('3-tier spatial api client', () => {
  it('returns null when no active warehouse map exists (404)', async () => {
    mockFetch(404, { error: 'not found' });
    expect(await fetchActiveWarehouseMap('WH_MAIN_01')).toBeNull();
  });

  it('generates, publishes, and lists locations via 3-tier REST endpoints', async () => {
    const genSpy = mockFetch(201, { id: 'wmap_1', warehouseId: 'WH_MAIN_01', version: 1, status: 'PUBLISHED' });
    const m = await generateWarehouseMap('WH_MAIN_01', { publish: true });
    expect(m.id).toBe('wmap_1');
    expect(genSpy).toHaveBeenCalledWith(
      '/api/v1/warehouses/WH_MAIN_01/maps/generate',
      expect.objectContaining({ method: 'POST' }),
    );

    const pubSpy = mockFetch(200, {
      map: { id: 'wmap_1', warehouseId: 'WH_MAIN_01', version: 1, status: 'PUBLISHED' },
      notice: 'Only publish when the warehouse is stopped',
    });
    const pub = await publishWarehouseMap('WH_MAIN_01', 'wmap_1');
    expect(pub.map.status).toBe('PUBLISHED');
    expect(pubSpy).toHaveBeenCalledWith('/api/v1/warehouses/WH_MAIN_01/maps/wmap_1/publish', {
      method: 'POST',
    });

    const locSpy = mockFetch(200, { warehouseId: 'WH_MAIN_01', version: 1, floors: [], locations: [] });
    await fetchWarehouseLocations('WH_MAIN_01', { floorId: 'F1', onlyEnabled: true });
    expect(locSpy).toHaveBeenCalledWith(
      '/api/v1/warehouses/WH_MAIN_01/locations?floorId=F1&onlyEnabled=true',
      undefined,
    );
  });
});
