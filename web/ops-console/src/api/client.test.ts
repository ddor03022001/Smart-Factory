import { describe, expect, it, vi, afterEach } from 'vitest';
import { APIError, fetchDevices, fetchEvents, sendCommand, triggerZoneEStop } from './client';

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

describe('api client', () => {
  it('fetches devices and events', async () => {
    const spy = mockFetch(200, [{ ref: { site: 'S', zone: 'Z', class: 'asrs', id: 'G1' }, online: true, lastSeen: '' }]);
    const devs = await fetchDevices();
    expect(devs).toHaveLength(1);
    expect(spy).toHaveBeenCalledWith('/api/v1/devices', undefined);

    mockFetch(200, []);
    expect(await fetchEvents()).toEqual([]);
  });

  it('posts device command with JSON body', async () => {
    const spy = mockFetch(202, { commandId: 'abc123' });
    const res = await sendCommand('GANTRY_001', {
      type: 'INBOUND',
      params: { row: 2, rack: 1, level: 3 },
    });
    expect(res.commandId).toBe('abc123');
    expect(spy).toHaveBeenCalledWith(
      '/api/v1/devices/GANTRY_001/commands',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ type: 'INBOUND', params: { row: 2, rack: 1, level: 3 } }),
      }),
    );
  });

  it('triggers zone estop and surfaces APIError on failure', async () => {
    const spy = mockFetch(202, { zone: 'ZONE_A', status: 'triggered' });
    const res = await triggerZoneEStop('ZONE_A', 'operator');
    expect(res.status).toBe('triggered');
    expect(spy).toHaveBeenCalledWith(
      '/api/v1/zones/ZONE_A/estop',
      expect.objectContaining({ method: 'POST' }),
    );

    mockFetch(400, { error: 'PLC_BUSY' });
    await expect(sendCommand('GANTRY_001', { type: 'STOP' })).rejects.toThrow(APIError);
  });
});
