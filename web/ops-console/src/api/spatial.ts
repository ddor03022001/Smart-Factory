import { APIError } from './client';
import type {
  GenerateWarehouseMapRequest,
  PublishWarehouseResponse,
  SiteMap,
  WarehouseLocationsResponse,
  WarehouseMap,
  WarehouseMapSummary,
} from '../types/spatial';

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

export async function fetchActiveSiteMap(siteId: string): Promise<SiteMap | null> {
  try {
    return await spatialReq<SiteMap>(`/api/v1/sites/${encodeURIComponent(siteId)}/maps/active`);
  } catch (err) {
    if (err instanceof APIError && err.status === 404) return null;
    throw err;
  }
}

export async function fetchActiveWarehouseMap(warehouseId: string): Promise<WarehouseMap | null> {
  try {
    return await spatialReq<WarehouseMap>(
      `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/map/active`,
    );
  } catch (err) {
    if (err instanceof APIError && err.status === 404) return null;
    throw err;
  }
}

export function listWarehouseMaps(warehouseId: string): Promise<WarehouseMapSummary[]> {
  return spatialReq<WarehouseMapSummary[]>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/maps`,
  );
}

export function fetchWarehouseMapById(warehouseId: string, id: string): Promise<WarehouseMap> {
  return spatialReq<WarehouseMap>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/maps/${encodeURIComponent(id)}`,
  );
}

export function createWarehouseDraft(
  warehouseId: string,
  map: Partial<WarehouseMap>,
): Promise<WarehouseMap> {
  return spatialReq<WarehouseMap>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/maps`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(map),
    },
  );
}

export function updateWarehouseDraft(
  warehouseId: string,
  id: string,
  map: WarehouseMap,
): Promise<WarehouseMap> {
  return spatialReq<WarehouseMap>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/maps/${encodeURIComponent(id)}`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(map),
    },
  );
}

export function publishWarehouseMap(
  warehouseId: string,
  id: string,
): Promise<PublishWarehouseResponse> {
  return spatialReq<PublishWarehouseResponse>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/maps/${encodeURIComponent(id)}/publish`,
    { method: 'POST' },
  );
}

export function generateWarehouseMap(
  warehouseId: string,
  req: GenerateWarehouseMapRequest,
): Promise<WarehouseMap> {
  return spatialReq<WarehouseMap>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/maps/generate`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(req),
    },
  );
}

export function fetchWarehouseLocations(
  warehouseId: string,
  opts?: { floorId?: string; onlyEnabled?: boolean },
): Promise<WarehouseLocationsResponse> {
  const params = new URLSearchParams();
  if (opts?.floorId) params.set('floorId', opts.floorId);
  if (opts?.onlyEnabled) params.set('onlyEnabled', 'true');
  const q = params.toString() ? `?${params.toString()}` : '';
  return spatialReq<WarehouseLocationsResponse>(
    `/api/v1/warehouses/${encodeURIComponent(warehouseId)}/locations${q}`,
  );
}
