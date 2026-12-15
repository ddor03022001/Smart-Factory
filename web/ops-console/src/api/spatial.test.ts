import { afterEach, describe, expect, it, vi } from 'vitest';
import { fetchActiveMap, generateMap, publishMap, rollbackMap } from './spatial';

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

describe('spatial api client', () => {
  it('returns null when no active map exists (404)', async () => {
    mockFetch(404, { error: 'not found' });
    expect(await fetchActiveMap('SITE01')).toBeNull();
  });

  it('generates, publishes, and rolls back maps via REST endpoints', async () => {
    const genSpy = mockFetch(201, { id: 'map_1', version: 1, status: 'PUBLISHED' });
    const m = await generateMap({ publish: true });
    expect(m.id).toBe('map_1');
    expect(genSpy).toHaveBeenCalledWith('/api/v1/maps/generate', expect.objectContaining({ method: 'POST' }));

    const pubSpy = mockFetch(200, { id: 'map_1', version: 1, status: 'PUBLISHED' });
    await publishMap('map_1');
    expect(pubSpy).toHaveBeenCalledWith('/api/v1/maps/map_1/publish', { method: 'POST' });

    const rbSpy = mockFetch(200, { id: 'map_1', version: 1, status: 'PUBLISHED' });
    await rollbackMap('map_1');
    expect(rbSpy).toHaveBeenCalledWith('/api/v1/maps/map_1/rollback', { method: 'POST' });
  });
});
