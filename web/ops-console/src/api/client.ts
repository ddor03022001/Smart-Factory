import type { CommandRequest, Device, PlatformEvent } from '../types/canonical';

export class APIError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  const text = await res.text();
  const data = text ? (JSON.parse(text) as Record<string, unknown>) : undefined;
  if (!res.ok) {
    const msg = typeof data?.error === 'string' ? data.error : `HTTP ${res.status}`;
    throw new APIError(res.status, msg);
  }
  return data as T;
}

export function fetchDevices(): Promise<Device[]> {
  return request<Device[]>('/api/v1/devices');
}

export function fetchEvents(): Promise<PlatformEvent[]> {
  return request<PlatformEvent[]>('/api/v1/events');
}

export function sendCommand(
  deviceId: string,
  cmd: CommandRequest,
): Promise<{ commandId: string }> {
  return request<{ commandId: string }>(
    `/api/v1/devices/${encodeURIComponent(deviceId)}/commands`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(cmd),
    },
  );
}

export function triggerZoneEStop(
  zone: string,
  reason = 'manual_ui',
): Promise<{ zone: string; status: string }> {
  return request<{ zone: string; status: string }>(
    `/api/v1/zones/${encodeURIComponent(zone)}/estop`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ reason }),
    },
  );
}
