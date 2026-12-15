import { APIError } from './client';
import type { FactoryMap, GenerateMapRequest, MapSummary } from '../types/spatial';

async function spatialReq<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  const text = await res.text();
  const data = text ? (JSON.parse(text) as Record<string, unknown>) : undefined;
  if (!res.ok) {
    const msg = typeof data?.error === 'string' ? data.error : `HTTP ${res.status}`;
    throw new APIError(res.status, msg);
  }
  return data as T;
}

export async function fetchActiveMap(site?: string): Promise<FactoryMap | null> {
  const q = site ? `?site=${encodeURIComponent(site)}` : '';
  try {
    return await spatialReq<FactoryMap>(`/api/v1/maps/active${q}`);
  } catch (err) {
    if (err instanceof APIError && err.status === 404) return null;
    throw err;
  }
}

export function listMaps(site?: string): Promise<MapSummary[]> {
  const q = site ? `?site=${encodeURIComponent(site)}` : '';
  return spatialReq<MapSummary[]>(`/api/v1/maps${q}`);
}

export function fetchMapById(id: string): Promise<FactoryMap> {
  return spatialReq<FactoryMap>(`/api/v1/maps/${encodeURIComponent(id)}`);
}

export function createDraftMap(map: Partial<FactoryMap>): Promise<FactoryMap> {
  return spatialReq<FactoryMap>('/api/v1/maps', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(map),
  });
}

export function updateDraftMap(id: string, map: FactoryMap): Promise<FactoryMap> {
  return spatialReq<FactoryMap>(`/api/v1/maps/${encodeURIComponent(id)}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(map),
  });
}

export function publishMap(id: string): Promise<FactoryMap> {
  return spatialReq<FactoryMap>(`/api/v1/maps/${encodeURIComponent(id)}/publish`, { method: 'POST' });
}

export function rollbackMap(id: string): Promise<FactoryMap> {
  return spatialReq<FactoryMap>(`/api/v1/maps/${encodeURIComponent(id)}/rollback`, { method: 'POST' });
}

export function generateMap(req: GenerateMapRequest): Promise<FactoryMap> {
  return spatialReq<FactoryMap>('/api/v1/maps/generate', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(req),
  });
}

export function importMapJSON(rawJson: string): Promise<FactoryMap> {
  return spatialReq<FactoryMap>('/api/v1/maps/import', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: rawJson,
  });
}
